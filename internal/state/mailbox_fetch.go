package state

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/ProtonMail/gluon/async"
	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/pkg/utils"
	"github.com/ProtonMail/gluon/rfc822"
	"github.com/bradenaw/juniper/parallel"
	"github.com/bradenaw/juniper/xslices"
)

var totalActiveFetchRequest int32

type fetchContext struct {
	literal       []byte
	parsedSection *rfc822.Section
}

func (fc *fetchContext) parse() *rfc822.Section {
	if fc.parsedSection == nil {
		fc.parsedSection = rfc822.ParseNoAlloc(fc.literal)
	}

	return fc.parsedSection
}

func (m *Mailbox) Fetch(ctx context.Context, cmd *command.Fetch, ch chan response.Response) error {
	// The expunged messages of the UID set are reported before any FETCH response (RFC 7162 section 3.2.6).
	if cmd.Vanished && cmd.ChangedSince != nil {
		vanished, err := m.vanishedUIDs(ctx, cmd.SeqSet, *cmd.ChangedSince)
		if err != nil {
			return err
		}

		if len(vanished) > 0 {
			ch <- response.Vanished(vanished).WithEarlier()
		}
	}

	snapMessages, err := m.snap.getMessagesInRange(ctx, cmd.SeqSet)
	if err != nil {
		return err
	}

	operations := make([]func(snapMsgWithSeq, *db.Message, *fetchContext) (response.Item, error), 0, len(cmd.Attributes))

	// The limit for the mod-sequences is determined once for the whole command.
	fetchModSeq := m.newFetchModSeq()

	var (
		// needsDBMessage is set by every attribute that cannot be served from the in-memory snapshot (i.e. anything but
		// flags and UID).
		needsDBMessage bool
		needsLiteral   bool
		wantUID        bool
		wantModSeq     bool
		setSeen        bool
		isBodyFetch    bool
	)

	for _, attribute := range cmd.Attributes {
		switch attribute := attribute.(type) {
		case *command.FetchAttributeAll:
			needsDBMessage = true

			// Macro equivalent to: (FLAGS INTERNALDATE RFC822.SIZE ENVELOPE).
			operations = append(operations, fetchFlags, fetchInternalDate, fetchRFC822Size, fetchEnvelope)
		case *command.FetchAttributeFast:
			needsDBMessage = true

			// Macro equivalent to: (FLAGS INTERNALDATE RFC822.SIZE).
			operations = append(operations, fetchFlags, fetchInternalDate, fetchRFC822Size)
		case *command.FetchAttributeFull:
			needsDBMessage = true

			// Macro equivalent to: (FLAGS INTERNALDATE RFC822.SIZE ENVELOPE BODY).
			operations = append(operations, fetchFlags, fetchInternalDate, fetchRFC822Size, fetchEnvelope, fetchBody)
		case *command.FetchAttributeUID:
			wantUID = true

			operations = append(operations, fetchUID)
		case *command.FetchAttributeModSeq:
			wantModSeq = true

			operations = append(operations, fetchModSeq)
		case *command.FetchAttributeRFC822:
			setSeen = true
			needsLiteral = true
			isBodyFetch = true

			operations = append(operations, fetchRFC822)
		case *command.FetchAttributeRFC822Text:
			setSeen = true
			needsLiteral = true
			isBodyFetch = true

			operations = append(operations, fetchRFC822Text)
		case *command.FetchAttributeRFC822Header:
			needsLiteral = true

			operations = append(operations, fetchRFC822Header)
		case *command.FetchAttributeRFC822Size:
			needsDBMessage = true

			operations = append(operations, fetchRFC822Size)
		case *command.FetchAttributeFlags:
			operations = append(operations, fetchFlags)
		case *command.FetchAttributeEnvelope:
			needsDBMessage = true

			operations = append(operations, fetchEnvelope)
		case *command.FetchAttributeInternalDate:
			needsDBMessage = true

			operations = append(operations, fetchInternalDate)
		case *command.FetchAttributeBody:
			needsDBMessage = true

			operations = append(operations, fetchBody)
		case *command.FetchAttributeBodyStructure:
			needsDBMessage = true

			operations = append(operations, fetchBodyStructure)
		case *command.FetchAttributeBodySection:
			needsLiteral = true
			isBodyFetch = true

			if !attribute.Peek {
				setSeen = true
			}

			op := func(_ snapMsgWithSeq, _ *db.Message, fc *fetchContext) (response.Item, error) {
				return fetchAttributeBodySection(attribute, fc)
			}

			operations = append(operations, op)
		}
	}

	// With CHANGEDSINCE, only the messages that changed since the given mod-sequence are returned and the response has
	// to include their mod-sequence even if the client did not ask for it (RFC 7162 section 3.1.4.1).
	if cmd.ChangedSince != nil {
		changedSince := *cmd.ChangedSince

		snapMessages = utils.Filter(snapMessages, func(msg snapMsgWithSeq) bool {
			return msg.modSeq > changedSince
		})

		if !wantModSeq {
			operations = append(operations, fetchModSeq)
			wantModSeq = true
		}
	}

	// Clients that enabled QRESYNC get the mod-sequence in the responses to UID FETCH (RFC 7162 section 3.2.4).
	if contexts.IsUID(ctx) && m.state.QResyncEnabled() && !wantModSeq {
		operations = append(operations, fetchModSeq)
	}

	// Clients that enabled CONDSTORE expect the UID in each FETCH response (RFC 7162 section 3.2.4).
	condStore := m.state.CondStoreEnabled()

	const minCountForParallelism = 4

	var parallelism int

	activeFetchRequests := atomic.AddInt32(&totalActiveFetchRequest, 1)
	defer atomic.AddInt32(&totalActiveFetchRequest, -1)

	// Only run in parallel if the per-message work is not trivial (i.e. it needs the database or the literal) and we
	// have to fetch more than minCountForParallelism messages or if we have more than one message and we need to
	// access the literal. Items served from the snapshot only (e.g. FLAGS, UID) are cheaper than the goroutine fan-out.
	if !contexts.IsParallelismDisabledCtx(ctx) && (needsDBMessage || needsLiteral) &&
		(len(snapMessages) > minCountForParallelism || (len(snapMessages) > 1 && needsLiteral)) {
		// If multiple fetch request are happening in parallel, reduce the number of goroutines in proportion to that
		// to avoid overloading the user's machine.
		parallelism = max(
			// make sure that if division hits 0, we run single threaded rather than use MAXGOPROCS
			runtime.NumCPU()/int(activeFetchRequests), 1)
	} else {
		parallelism = 1
	}

	if err := parallel.DoContext(ctx, parallelism, len(snapMessages), func(ctx context.Context, i int) error {
		defer async.HandlePanic(m.state.panicHandler)

		msg := snapMessages[i]

		// Only read the message from the database if one of the requested items needs it.
		var message *db.Message

		if needsDBMessage {
			var err error

			message, err = stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (*db.Message, error) {
				return client.GetMessageNoEdges(ctx, msg.ID.InternalID)
			})
			if err != nil {
				return err
			}
		}

		var fc fetchContext
		if needsLiteral {
			l, err := m.state.getLiteral(ctx, msg.ID)
			if err != nil {
				return err
			}
			fc.literal = l
		}

		items := make([]response.Item, 0, len(operations))

		for _, op := range operations {
			item, err := op(msg, message, &fc)
			if err != nil {
				return err
			}

			items = append(items, item)
		}

		if (contexts.IsUID(ctx) || condStore) && !wantUID {
			items = append(items, response.ItemUID(msg.UID))
		}

		if setSeen && !m.ReadOnly() {
			if !msg.flags.ContainsUnchecked(imap.FlagSeenLowerCase) {
				msg.flags.AddToSelf(imap.FlagSeen)

				items = append(items, response.ItemFlags(msg.flags))

			}
		} else {
			// remove message from the list to avoid being processed for seen flag changes later.
			snapMessages[i].snapMsg = nil
		}

		if isBodyFetch {
			m.log.WithField("UID", msg.UID).WithField("messageID", msg.ID.String()).Debug("Fetch Body")
		}

		ch <- response.Fetch(msg.Seq).WithItems(items...)

		return nil
	}); err != nil {
		return err
	}

	msgsToBeMarkedSeen := utils.Filter(snapMessages, func(s snapMsgWithSeq) bool {
		return s.snapMsg != nil
	})

	if len(msgsToBeMarkedSeen) != 0 {
		if err := stateDBWrite(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, error) {
			return m.state.actionAddMessageFlags(ctx, tx, msgsToBeMarkedSeen, imap.NewFlagSet(imap.FlagSeen))
		}); err != nil {
			return err
		}
	}

	return nil
}

func fetchEnvelope(_ snapMsgWithSeq, message *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemEnvelope(message.Envelope), nil
}

func fetchFlags(msg snapMsgWithSeq, message *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemFlags(msg.flags), nil
}

func fetchInternalDate(_ snapMsgWithSeq, message *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemInternalDate(message.Date), nil
}

func fetchRFC822(_ snapMsgWithSeq, _ *db.Message, fc *fetchContext) (response.Item, error) {
	return response.ItemRFC822Literal(fc.literal), nil
}

func fetchRFC822Header(_ snapMsgWithSeq, _ *db.Message, fc *fetchContext) (response.Item, error) {
	return response.ItemRFC822Header(fc.parse().Header()), nil
}

func fetchRFC822Size(_ snapMsgWithSeq, message *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemRFC822Size(message.Size), nil
}

func fetchRFC822Text(_ snapMsgWithSeq, _ *db.Message, fc *fetchContext) (response.Item, error) {
	return response.ItemRFC822Text(fc.parse().Body()), nil
}

func fetchBody(_ snapMsgWithSeq, message *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemBody(message.Body), nil
}

func fetchBodyStructure(_ snapMsgWithSeq, message *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemBodyStructure(message.BodyStructure), nil
}

// newFetchModSeq creates the operation that reports the mod-sequence of the message. The mod-sequence is capped at the
// limit while an expunge is held back, as a client that records a higher one would skip the expunge.
func (m *Mailbox) newFetchModSeq() func(snapMsgWithSeq, *db.Message, *fetchContext) (response.Item, error) {
	limit, capped := m.state.heldBackModSeqLimit()

	return func(msg snapMsgWithSeq, _ *db.Message, _ *fetchContext) (response.Item, error) {
		if capped {
			return response.ItemModSeq(min(msg.modSeq, limit)), nil
		}

		return response.ItemModSeq(msg.modSeq), nil
	}
}

func fetchUID(msg snapMsgWithSeq, _ *db.Message, _ *fetchContext) (response.Item, error) {
	return response.ItemUID(msg.UID), nil
}

func fetchAttributeBodySection(attribute *command.FetchAttributeBodySection, fc *fetchContext) (response.Item, error) {
	b, section, err := fetchBodyLiteral(attribute.Section, fc)
	if err != nil {
		return nil, err
	}

	item := response.ItemBodyLiteral(section, b)

	if attribute.Partial != nil {
		item.WithPartial(int(attribute.Partial.Offset), int(attribute.Partial.Count))
	}

	return item, nil
}

func fetchBodyLiteral(section command.BodySection, fc *fetchContext) ([]byte, string, error) {
	if section == nil {
		return fc.literal, "", nil
	}

	b, err := fetchBodySection(section, fc)
	if err != nil {
		return nil, "", err
	}

	renderedSection, err := renderSection(section)
	if err != nil {
		return nil, "", err
	}

	return b, renderedSection, nil
}

func fetchBodySection(section command.BodySection, fc *fetchContext) ([]byte, error) {
	root := fc.parse()

	switch v := section.(type) {
	case *command.BodySectionPart:
		if len(v.Part) > 0 {
			p, err := root.Part(v.Part...)
			if err != nil {
				return nil, err
			}

			root = p
			section = v.Section
		}
	default:
	}

	if root == nil {
		return nil, fmt.Errorf("invalid section part")
	}

	// HEADER and TEXT keywords should handle embedded message/rfc822 parts!
	handleEmbeddedParts := func(root *rfc822.Section) (*rfc822.Section, error) {
		contentType, _, err := root.ContentType()
		if err != nil {
			return nil, err
		}

		if rfc822.MIMEType(contentType) == rfc822.MessageRFC822 {
			root = rfc822.ParseNoAlloc(root.Body())
		}

		return root, nil
	}

	if section == nil {
		return root.Body(), nil
	}

	switch section := section.(type) {
	case *command.BodySectionMIME:
		return root.Header(), nil
	case *command.BodySectionHeader:
		r, err := handleEmbeddedParts(root)
		if err != nil {
			return nil, err
		}

		return r.Header(), nil
	case *command.BodySectionText:
		r, err := handleEmbeddedParts(root)
		if err != nil {
			return nil, err
		}

		return r.Body(), nil
	case *command.BodySectionHeaderFields:
		r, err := handleEmbeddedParts(root)
		if err != nil {
			return nil, err
		}

		header, err := r.ParseHeader()
		if err != nil {
			return nil, err
		}

		if section.Negate {
			return header.FieldsNot(section.Fields), nil
		}

		return header.Fields(section.Fields), nil
	default:
		return nil, fmt.Errorf("unknown section")
	}
}

func renderSection(section command.BodySection) (string, error) {
	var res []string

	switch v := section.(type) {
	case *command.BodySectionPart:
		res = append(res, renderParts(v.Part))
		section = v.Section
	default:
	}

	if section != nil {
		switch section := section.(type) {
		case *command.BodySectionMIME:
			res = append(res, "MIME")
		case *command.BodySectionHeader:
			res = append(res, "HEADER")
		case *command.BodySectionText:
			res = append(res, "TEXT")
		case *command.BodySectionHeaderFields:
			if section.Negate {
				res = append(res, fmt.Sprintf("HEADER.FIELDS.NOT (%v)", strings.Join(section.Fields, " ")))
			} else {
				res = append(res, fmt.Sprintf("HEADER.FIELDS (%v)", strings.Join(section.Fields, " ")))
			}
		default:
			return "", fmt.Errorf("bad body section keyword")
		}
	}

	return strings.ToUpper(strings.Join(res, ".")), nil
}

func renderParts(sectionParts []int) string {
	return strings.Join(xslices.Map(sectionParts, func(part int) string { return strconv.Itoa(part) }), ".")
}
