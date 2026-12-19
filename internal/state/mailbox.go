package state

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ProtonMail/gluon/connector"
	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/ids"
	"github.com/ProtonMail/gluon/internal/response"
	"github.com/ProtonMail/gluon/rfc822"
	"github.com/bradenaw/juniper/xslices"
	"github.com/sirupsen/logrus"
)

type Mailbox struct {
	id          db.MailboxIDPair
	name        string
	subscribed  bool
	uidValidity imap.UID

	state *State
	snap  *snapshot

	selected bool
	readOnly bool
	log      *logrus.Entry

	// closedPrevious is set if selecting this mailbox closed another selected mailbox.
	closedPrevious bool
}

type AppendOnlyMailbox interface {
	Append(ctx context.Context, literal []byte, flags imap.FlagSet, date time.Time) (imap.UID, error)
	Flush(ctx context.Context, permitExpunge bool) ([]response.Response, error)
	UIDValidity() imap.UID
	IsDrafts(ctx context.Context) (bool, error)
}

func newMailbox(mbox *db.Mailbox, state *State, snap *snapshot) *Mailbox {
	id := db.NewMailboxIDPair(mbox)

	return &Mailbox{
		id:          id,
		name:        mbox.Name,
		uidValidity: mbox.UIDValidity,

		state: state,

		selected: snap != nil,
		readOnly: state.ro,
		snap:     snap,
		log: logrus.
			WithField("pkg", "gluon/state/mailbox").
			WithField("mboxID", id.String()),
	}
}

func (m *Mailbox) withClosedPrevious(closedPrevious bool) *Mailbox {
	m.closedPrevious = closedPrevious

	return m
}

// ClosedPrevious reports whether selecting this mailbox implicitly closed a previously selected mailbox.
func (m *Mailbox) ClosedPrevious() bool {
	return m.closedPrevious
}

// HighestModSeq returns the highest mod-sequence of the mailbox. For the selected mailbox this is the value the client
// has been told about, for any other mailbox it is read from the database.
func (m *Mailbox) HighestModSeq(ctx context.Context) (imap.ModSeq, error) {
	if m.snap != nil && m.snap == m.state.snap {
		return m.snap.highestModSeq, nil
	}

	return stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (imap.ModSeq, error) {
		return client.GetMailboxHighestModSeq(ctx, m.id.InternalID)
	})
}

func (m *Mailbox) Name() string {
	return m.name
}

func (m *Mailbox) Selected() bool {
	return m.selected
}

func (m *Mailbox) ReadOnly() bool {
	return m.readOnly
}

func (m *Mailbox) ExpungeIssued() bool {
	var issued bool

	for _, res := range m.state.res {
		switch res.(type) {
		case *expunge:
			issued = true
		}
	}

	return issued
}

func (m *Mailbox) Count() int {
	return m.snap.len()
}

func (m *Mailbox) Flags(ctx context.Context) (imap.FlagSet, error) {
	return stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (imap.FlagSet, error) {
		return client.GetMailboxFlags(ctx, m.id.InternalID)
	})
}

func (m *Mailbox) PermanentFlags(ctx context.Context) (imap.FlagSet, error) {
	return stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (imap.FlagSet, error) {
		return client.GetMailboxPermanentFlags(ctx, m.id.InternalID)
	})
}

func (m *Mailbox) Attributes(ctx context.Context) (imap.FlagSet, error) {
	return stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (imap.FlagSet, error) {
		return client.GetMailboxAttributes(ctx, m.id.InternalID)
	})
}

func (m *Mailbox) UIDNext(ctx context.Context) (imap.UID, error) {
	return stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (imap.UID, error) {
		return client.GetMailboxUID(ctx, m.id.InternalID)
	})
}

func (m *Mailbox) UIDValidity() imap.UID {
	return m.uidValidity
}

func (m *Mailbox) Subscribed() bool {
	return m.subscribed
}

func (m *Mailbox) GetMessagesWithFlag(flag string) []imap.SeqID {
	return xslices.Map(m.snap.getMessagesWithFlag(flag), func(msg snapMsgWithSeq) imap.SeqID {
		return msg.Seq
	})
}

func (m *Mailbox) GetFirstMessageWithFlag(flag string) (snapMsgWithSeq, bool) {
	msg, ok := m.snap.firstMessageWithFlag(flag)

	return msg, ok
}

func (m *Mailbox) GetFirstMessageWithoutFlag(flag string) (snapMsgWithSeq, bool) {
	msg, ok := m.snap.firstMessageWithoutFlag(flag)

	return msg, ok
}

func (m *Mailbox) GetMessagesWithFlagCount(flag string) int {
	return m.snap.getMessagesWithFlagCount(flag)
}

func (m *Mailbox) GetMessagesWithoutFlag(flag string) []imap.SeqID {
	return xslices.Map(m.snap.getMessagesWithoutFlag(flag), func(msg snapMsgWithSeq) imap.SeqID {
		return msg.Seq
	})
}

func (m *Mailbox) GetMessagesWithoutFlagCount(flag string) int {
	return m.snap.getMessagesWithoutFlagCount(flag)
}

func (m *Mailbox) AppendRegular(ctx context.Context, literal []byte, flags imap.FlagSet, date time.Time) (imap.UID, error) {
	if err := stateDBRead(ctx, m.state, func(ctx context.Context, client db.ReadOnly) error {
		if messageCount, uid, err := client.GetMailboxMessageCountAndUID(ctx, m.snap.mboxID.InternalID); err != nil {
			return err
		} else {
			if err := m.state.imapLimits.CheckMailBoxMessageCount(messageCount, 1); err != nil {
				return err
			}

			if err := m.state.imapLimits.CheckUIDCount(uid, 1); err != nil {
				return err
			}
		}

		return nil
	}); err != nil {
		return 0, err
	}

	var appendIntoDrafts bool

	attr, err := m.Attributes(ctx)
	if err != nil {
		return 0, err
	}

	// Force create message when appending to drafts so that IMAP clients can create new draft messages.
	if !attr.Contains(imap.AttrDrafts) {
		internalIDString, err := rfc822.GetHeaderValue(literal, ids.InternalIDKey)
		if err != nil {
			return 0, err
		}

		if len(internalIDString) > 0 {
			msgID, err := imap.InternalMessageIDFromString(internalIDString)
			if err != nil {
				return 0, err
			}

			if messageDeleted, err := stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (bool, error) {
				return client.GetMessageDeletedFlag(ctx, msgID)
			}); err != nil {
				if !errors.Is(err, db.ErrNotFound) {
					return 0, err
				}

				m.log.WithError(err).Warn("The message has an unknown internal ID")
			} else if !messageDeleted {
				m.log.Debugf("Appending duplicate message with Internal ID:%v", msgID.ShortID())
				// Only shuffle around messages that haven't been marked for deletion.
				if res, err := stateDBWriteResult(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, []db.UIDWithFlags, error) {
					remoteID, err := tx.GetMessageRemoteID(ctx, msgID)
					if err != nil {
						return nil, nil, err
					}

					return m.state.actionAddMessagesToMailbox(
						ctx,
						tx,
						[]db.MessageIDPair{{InternalID: msgID, RemoteID: remoteID}},
						m.id,
						m.snap == m.state.snap,
					)
				}); err != nil {
					return 0, err
				} else {
					return res[0].UID, nil
				}
			}
		}
	} else {
		appendIntoDrafts = true
		newLiteral, err := rfc822.EraseHeaderValue(literal, ids.InternalIDKey)
		if err != nil {
			m.log.WithError(err).Error("Failed to erase Gluon internal id from draft")
		} else {
			literal = newLiteral
		}
	}

	return stateDBWriteResult(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, imap.UID, error) {
		return m.state.actionCreateMessage(ctx, tx, m.snap.mboxID, literal, flags, date, m.snap == m.state.snap, appendIntoDrafts)
	})
}

var ErrKnownRecoveredMessage = errors.New("known recovered message, possible duplication")

func (m *Mailbox) Append(ctx context.Context, literal []byte, flags imap.FlagSet, date time.Time) (imap.UID, error) {
	uid, err := m.AppendRegular(ctx, literal, flags, date)
	if err != nil {
		// Can't store messages that exceed size limits
		if errors.Is(err, connector.ErrMessageSizeExceedsLimits) {
			return uid, err
		}

		// Failed to append to mailbox attempt to insert into recovery mailbox.
		knownMessage, recoverErr := stateDBWriteResult(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, bool, error) {
			return m.state.actionCreateRecoveredMessage(ctx, tx, literal, flags, date)
		})
		if recoverErr != nil && !knownMessage {
			m.log.WithError(recoverErr).Error("Failed to insert message into recovery mailbox")
		}

		if knownMessage {
			err = fmt.Errorf("%v: %w", err, ErrKnownRecoveredMessage)
		}
	}

	return uid, err
}

func (m *Mailbox) IsDrafts(ctx context.Context) (bool, error) {
	attrs, err := m.Attributes(ctx)
	if err != nil {
		return false, err
	}

	return attrs.Contains(imap.AttrDrafts), nil
}

// Copy copies the messages represented by the given sequence set into the mailbox with the given name.
// If the context is a UID context, the sequence set refers to message UIDs.
// If no items are copied the response object will be nil.
func (m *Mailbox) Copy(ctx context.Context, seq []command.SeqRange, name string) (response.Item, error) {
	if strings.EqualFold(name, ids.GluonRecoveryMailboxName) {
		return nil, ErrOperationNotAllowed
	}

	mbox, err := stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (*db.Mailbox, error) {
		return client.GetMailboxByName(ctx, name)
	})
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, ErrNoSuchMailbox
		}

		return nil, err
	}

	messages, err := m.snap.getMessagesInRange(ctx, seq)
	if err != nil {
		return nil, err
	}

	msgIDs := make([]db.MessageIDPair, len(messages))
	msgUIDs := make([]imap.UID, len(messages))

	for i := range messages {
		snapMsg := messages[i]
		msgUIDs[i] = snapMsg.UID
		msgIDs[i] = snapMsg.ID
	}

	isRecoveryMailbox := m.state.user.GetRecoveryMailboxID().InternalID == m.snap.mboxID.InternalID

	// Fetch recoveredLiterals before a write transaction opens.
	var recoveredLiterals map[imap.InternalMessageID][]byte

	if isRecoveryMailbox {
		recoveredLiterals, err = m.state.loadRecoveredMessageLiterals(msgIDs)
		if err != nil {
			return nil, err
		}
	}

	destUIDs, err := stateDBWriteResult(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, []db.UIDWithFlags, error) {
		if isRecoveryMailbox {
			return m.state.actionCopyMessagesOutOfRecoveryMailbox(ctx, tx, msgIDs, db.NewMailboxIDPair(mbox), recoveredLiterals)
		} else {
			return m.state.actionAddMessagesToMailbox(ctx, tx, msgIDs, db.NewMailboxIDPair(mbox), m.snap == m.state.snap)
		}
	})
	if err != nil {
		return nil, err
	}

	var res response.Item

	if len(destUIDs) > 0 {
		res = response.ItemCopyUID(mbox.UIDValidity, msgUIDs, xslices.Map(destUIDs, func(uid db.UIDWithFlags) imap.UID {
			return uid.UID
		}))
	}

	return res, nil
}

// Move moves the messages represented by the given sequence set into the mailbox with the given name.
// If the context is a UID context, the sequence set refers to message UIDs.
// If no items are moved the response object will be nil.
func (m *Mailbox) Move(ctx context.Context, seq []command.SeqRange, name string) (response.Item, error) {
	if strings.EqualFold(name, ids.GluonRecoveryMailboxName) {
		return nil, ErrOperationNotAllowed
	}

	mbox, err := stateDBReadResult(ctx, m.state, func(ctx context.Context, client db.ReadOnly) (*db.Mailbox, error) {
		return client.GetMailboxByName(ctx, name)
	})
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil, ErrNoSuchMailbox
		}

		return nil, err
	}

	messages, err := m.snap.getMessagesInRange(ctx, seq)
	if err != nil {
		return nil, err
	}

	msgIDs := make([]db.MessageIDPair, len(messages))
	msgUIDs := make([]imap.UID, len(messages))

	for i := range messages {
		snapMsg := messages[i]
		msgUIDs[i] = snapMsg.UID
		msgIDs[i] = snapMsg.ID
	}

	isRecoveryMailbox := m.state.user.GetRecoveryMailboxID().InternalID == m.snap.mboxID.InternalID

	// Fetch recoveredLiterals before a write transaction opens.
	var recoveredLiterals map[imap.InternalMessageID][]byte

	if isRecoveryMailbox {
		recoveredLiterals, err = m.state.loadRecoveredMessageLiterals(msgIDs)
		if err != nil {
			return nil, err
		}
	}

	destUIDs, err := stateDBWriteResult(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, []db.UIDWithFlags, error) {
		if isRecoveryMailbox {
			return m.state.actionMoveMessagesOutOfRecoveryMailbox(ctx, tx, msgIDs, db.NewMailboxIDPair(mbox), recoveredLiterals)
		} else {
			return m.state.actionMoveMessages(ctx, tx, msgIDs, m.snap.mboxID, db.NewMailboxIDPair(mbox))
		}
	})
	if err != nil {
		return nil, err
	}

	var res response.Item

	if len(destUIDs) > 0 {
		res = response.ItemCopyUID(mbox.UIDValidity, msgUIDs, xslices.Map(destUIDs, func(uid db.UIDWithFlags) imap.UID {
			return uid.UID
		}))
	}

	return res, nil
}

// StoreRejection describes a message that a conditional STORE did not modify because it changed since the given
// mod-sequence.
type StoreRejection struct {
	ID  imap.InternalMessageID
	Seq imap.SeqID
	UID imap.UID
}

// StoreResult describes the outcome of a conditional STORE.
type StoreResult struct {
	// Rejected are the messages that changed since the given mod-sequence and were not modified.
	Rejected []StoreRejection

	// Unchanged are the messages that passed the check but did not change, as they already had the flags. The
	// responders do not report them, but RFC 7162 section 3.1.3 requires a FETCH response with the mod-sequence for
	// every message that passed the check.
	Unchanged []imap.InternalMessageID
}

// Store changes the flags of the messages represented by the given sequence set. If unchangedSince is not nil, only
// messages whose mod-sequence is not greater than the given value are modified, the others are returned as rejected
// (RFC 7162 section 3.1.3).
func (m *Mailbox) Store(
	ctx context.Context,
	seqSet []command.SeqRange,
	action command.StoreAction,
	flags imap.FlagSet,
	unchangedSince *imap.ModSeq,
) (StoreResult, error) {
	messages, err := m.snap.getMessagesInRange(ctx, seqSet)
	if err != nil {
		return StoreResult{}, err
	}

	var result StoreResult

	if err := stateDBWrite(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, error) {
		result = StoreResult{}

		toStore := messages

		var modSeqsBefore map[imap.InternalMessageID]imap.ModSeq

		if unchangedSince != nil {
			var err error

			toStore, result.Rejected, modSeqsBefore, err = m.filterUnchangedSince(ctx, tx, messages, *unchangedSince)
			if err != nil {
				return nil, err
			}

			if len(toStore) == 0 {
				return nil, nil
			}
		}

		var (
			updates []Update
			err     error
		)

		switch action {
		case command.StoreActionAddFlags:
			updates, err = m.state.actionAddMessageFlags(ctx, tx, toStore, flags)

		case command.StoreActionRemFlags:
			updates, err = m.state.actionRemoveMessageFlags(ctx, tx, toStore, flags)

		case command.StoreActionSetFlags:
			updates, err = m.state.actionSetMessageFlags(ctx, tx, toStore, flags)

		default:
			return nil, fmt.Errorf("unknown flag action")
		}

		if err != nil {
			return nil, err
		}

		if unchangedSince != nil {
			result.Unchanged, err = m.unchangedMessages(ctx, tx, toStore, modSeqsBefore)
			if err != nil {
				return nil, err
			}
		}

		return updates, nil
	}); err != nil {
		return StoreResult{}, err
	}

	return result, nil
}

// unchangedMessages returns the messages whose mod-sequence in the database is still the given one.
func (m *Mailbox) unchangedMessages(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	modSeqsBefore map[imap.InternalMessageID]imap.ModSeq,
) ([]imap.InternalMessageID, error) {
	modSeqs, err := tx.GetMailboxMessagesModSeq(ctx, m.snap.mboxID.InternalID, xslices.Map(messages, func(msg snapMsgWithSeq) imap.InternalMessageID {
		return msg.ID.InternalID
	}))
	if err != nil {
		return nil, err
	}

	var unchanged []imap.InternalMessageID

	for _, msg := range messages {
		if modSeqs[msg.ID.InternalID] == modSeqsBefore[msg.ID.InternalID] {
			unchanged = append(unchanged, msg.ID.InternalID)
		}
	}

	return unchanged, nil
}

// filterUnchangedSince splits the messages into those that did not change since the given mod-sequence and those that
// did. Mod-sequences start at 1, so all messages are rejected for an unchangedSince of 0. A message that is not in the
// mailbox in the database anymore, because its removal is not part of the snapshot yet, is rejected as well. It also
// returns the mod-sequences of the unchanged messages.
func (m *Mailbox) filterUnchangedSince(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	unchangedSince imap.ModSeq,
) ([]snapMsgWithSeq, []StoreRejection, map[imap.InternalMessageID]imap.ModSeq, error) {
	modSeqs, err := tx.GetMailboxMessagesModSeq(ctx, m.snap.mboxID.InternalID, xslices.Map(messages, func(msg snapMsgWithSeq) imap.InternalMessageID {
		return msg.ID.InternalID
	}))
	if err != nil {
		return nil, nil, nil, err
	}

	var (
		unchanged []snapMsgWithSeq
		rejected  []StoreRejection
	)

	for _, msg := range messages {
		modSeq, inMailbox := modSeqs[msg.ID.InternalID]

		if !inMailbox || unchangedSince == 0 || modSeq > unchangedSince {
			rejected = append(rejected, StoreRejection{
				ID:  msg.ID.InternalID,
				Seq: msg.Seq,
				UID: msg.UID,
			})
		} else {
			unchanged = append(unchanged, msg)
		}
	}

	return unchanged, rejected, modSeqs, nil
}

// RejectionResponses creates the untagged FETCH responses telling the client about the messages a conditional STORE did
// not modify. They report what the session knows about the messages, the flags and mod-sequence of its snapshot, so
// that the client never gets values that are ahead of the changes it was told about. Messages that have been expunged
// in the meantime are skipped. The FLAGS are left out for silent stores, as the client did not ask for them.
func (m *Mailbox) RejectionResponses(rejected []StoreRejection, silent bool) []response.Response {
	ids := make([]imap.InternalMessageID, 0, len(rejected))

	for _, rejection := range rejected {
		ids = append(ids, rejection.ID)
	}

	return m.snapshotFetchResponses(ids, silent)
}

// UnchangedResponses creates the untagged FETCH responses with the mod-sequence for the messages that passed the check
// of a conditional STORE without being modified (RFC 7162 section 3.1.3). The FLAGS are left out for silent stores.
func (m *Mailbox) UnchangedResponses(unchanged []imap.InternalMessageID, silent bool) []response.Response {
	return m.snapshotFetchResponses(unchanged, silent)
}

// snapshotFetchResponses creates FETCH responses with the UID, the flags (unless silent) and the mod-sequence the
// snapshot has for the messages.
func (m *Mailbox) snapshotFetchResponses(messageIDs []imap.InternalMessageID, silent bool) []response.Response {
	var responses []response.Response

	// As in FETCH, the mod-sequences are capped while an expunge is held back.
	limit, capped := m.state.heldBackModSeqLimit()

	for _, id := range messageIDs {
		msg, ok := m.snap.messages.get(id)
		if !ok {
			continue
		}

		items := []response.Item{response.ItemUID(msg.UID)}

		if !silent {
			items = append(items, response.ItemFlags(msg.flags))
		}

		modSeq := msg.modSeq
		if capped {
			modSeq = min(modSeq, limit)
		}

		items = append(items, response.ItemModSeq(max(modSeq, 1)))

		responses = append(responses, response.Fetch(msg.Seq).WithItems(items...))
	}

	return responses
}

func (m *Mailbox) Expunge(ctx context.Context, seq []command.SeqRange) error {
	var msgIDs []db.MessageIDPair

	if seq != nil {
		snapMsgs, err := m.snap.getMessagesInRange(ctx, seq)
		if err != nil {
			return err
		}

		msgIDs = make([]db.MessageIDPair, 0, len(snapMsgs))

		for _, v := range snapMsgs {
			if v.toExpunge {
				msgIDs = append(msgIDs, v.ID)
			}
		}
	} else {
		msgIDs = m.snap.getAllMessagesIDsMarkedDelete()
	}

	return stateDBWrite(ctx, m.state, func(ctx context.Context, tx db.Transaction) ([]Update, error) {
		return m.state.actionRemoveMessagesFromMailbox(ctx, tx, msgIDs, m.snap.mboxID)
	})
}

func (m *Mailbox) Flush(ctx context.Context, permitExpunge bool) ([]response.Response, error) {
	return m.state.flushResponses(ctx, permitExpunge)
}

func (m *Mailbox) Close(ctx context.Context) error {
	m.state.deleteConnMetadata()

	return m.state.close()
}
