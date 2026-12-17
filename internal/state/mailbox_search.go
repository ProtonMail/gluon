package state

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/gluon/async"
	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/pkg/utils"
	"github.com/ProtonMail/gluon/rfc5322"
	"github.com/ProtonMail/gluon/rfc822"
	"github.com/bradenaw/juniper/parallel"
	"golang.org/x/text/encoding"
)

var totalActiveSearchRequests int32

func (m *Mailbox) Search(ctx context.Context, keys []command.SearchKey, decoder *encoding.Decoder) ([]uint32, error) {
	var mapFn func(snapMsgWithSeq) uint32

	if contexts.IsUID(ctx) {
		mapFn = func(s snapMsgWithSeq) uint32 {
			return uint32(s.UID)
		}
	} else {
		mapFn = func(s snapMsgWithSeq) uint32 {
			return uint32(s.Seq)
		}
	}

	op, err := buildSearchOpListWithKeys(ctx, m, keys, decoder)
	if err != nil {
		return nil, err
	}

	msgCount := m.snap.len()

	result := make([]uint32, msgCount)

	activeSearchRequests := atomic.AddInt32(&totalActiveSearchRequests, 1)
	defer atomic.AddInt32(&totalActiveSearchRequests, -1)

	var parallelism int

	if contexts.IsParallelismDisabledCtx(ctx) {
		parallelism = 1
	} else {
		parallelism = runtime.NumCPU() / int(activeSearchRequests)
	}

	if err := parallel.DoContext(ctx, parallelism, msgCount, func(ctx context.Context, i int) error {
		defer async.HandlePanic(m.state.panicHandler)

		msg, ok := m.snap.messages.getWithSeqID(imap.SeqID(uint32(i + 1)))
		if !ok {
			return nil
		}

		matches, err := applySearch(ctx, m, msg, op)
		if err != nil {
			return err
		}

		if matches {
			result[i] = mapFn(msg)
		}

		return nil
	}); err != nil {
		return nil, err
	}

	return utils.Filter(result, func(v uint32) bool {
		return v != 0
	}), nil
}

func buildSearchData(ctx context.Context, m *Mailbox, op *buildSearchOpResult, message snapMsgWithSeq) (searchData, error) {
	data := searchData{ctx: ctx, message: message}

	if op.needsMessage {
		if err := stateDBRead(ctx, m.state, func(ctx context.Context, client db.ReadOnly) error {
			date, size, err := client.GetMessageDateAndSize(ctx, message.ID.InternalID)

			data.dbMessage.size = size
			data.dbMessage.date = date

			return err
		}); err != nil {
			return searchData{}, err
		}
	}

	if op.needsLiteral {
		l, err := m.state.getLiteral(ctx, message.ID)
		if err != nil {
			return searchData{}, err
		}

		data.literal = l
	}

	if op.needsHeader {
		headerBytes, _ := rfc822.Split(data.literal)

		h, err := rfc822.NewHeader(headerBytes)
		if err != nil {
			return searchData{}, err
		}

		data.header = h
	}

	return data, nil
}

func applySearch(ctx context.Context, m *Mailbox, msg snapMsgWithSeq, searchOp *buildSearchOpResult) (bool, error) {
	data, err := buildSearchData(ctx, m, searchOp, msg)
	if err != nil {
		return false, err
	}

	ok, err := searchOp.op(&data)
	if err != nil {
		return false, err
	}

	return ok, nil
}

type searchData struct {
	ctx       context.Context
	message   snapMsgWithSeq
	literal   []byte
	dbMessage struct {
		date time.Time
		size int
	}
	header *rfc822.Header
}

type searchOp = func(*searchData) (bool, error)

type buildSearchOpResult struct {
	op           searchOp
	needsLiteral bool
	needsMessage bool
	needsHeader  bool
}

func (b *buildSearchOpResult) merge(other *buildSearchOpResult) {
	b.needsLiteral = b.needsLiteral || other.needsLiteral
	b.needsMessage = b.needsMessage || other.needsMessage
	b.needsHeader = b.needsHeader || other.needsHeader
}

type searchOpResultOption interface {
	apply(*buildSearchOpResult)
}

type withHeaderSearchOpResultOption struct{}

func (withHeaderSearchOpResultOption) apply(s *buildSearchOpResult) {
	s.needsHeader = true
	s.needsLiteral = true
}

func needsHeader() searchOpResultOption {
	return &withHeaderSearchOpResultOption{}
}

type withLiteralSearchOpResultOption struct{}

func (withLiteralSearchOpResultOption) apply(s *buildSearchOpResult) {
	s.needsLiteral = true
}

func needsLiteral() searchOpResultOption {
	return &withLiteralSearchOpResultOption{}
}

type withDBMessageSearchOpResultOption struct{}

func (withDBMessageSearchOpResultOption) apply(s *buildSearchOpResult) {
	s.needsMessage = true
}

func needsDBMessage() searchOpResultOption {
	return &withDBMessageSearchOpResultOption{}
}

func newBuildSearchOpResult(op searchOp, needs ...searchOpResultOption) *buildSearchOpResult {
	r := &buildSearchOpResult{op: op}

	for _, v := range needs {
		v.apply(r)
	}

	return r
}

func buildSearchOp(ctx context.Context, m *Mailbox, key command.SearchKey, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	switch key := key.(type) {
	case *command.SearchKeyAll:
		return buildSearchOpAll()

	case *command.SearchKeyAnswered:
		return buildSearchOpAnswered()

	case *command.SearchKeyBCC:
		return buildSearchOpBcc(key, decoder)

	case *command.SearchKeyBefore:
		return buildSearchOpBefore(key)

	case *command.SearchKeyBody:
		return buildSearchOpBody(key, decoder)

	case *command.SearchKeyCC:
		return buildSearchOpCc(key, decoder)

	case *command.SearchKeyDeleted:
		return buildSearchOpDeleted()

	case *command.SearchKeyDraft:
		return buildSearchOpDraft()

	case *command.SearchKeyFlagged:
		return buildSearchOpFlagged()

	case *command.SearchKeyFrom:
		return buildSearchOpFrom(key, decoder)

	case *command.SearchKeyHeader:
		return buildSearchOpHeader(key, decoder)

	case *command.SearchKeyKeyword:
		return buildSearchOpKeyword(key)

	case *command.SearchKeyLarger:
		return buildSearchOpLarger(key)

	case *command.SearchKeyNew:
		return buildSearchOpNew()

	case *command.SearchKeyNot:
		return buildSearchOpNot(ctx, m, key, decoder)

	case *command.SearchKeyOld:
		return buildSearchOpOld()

	case *command.SearchKeyOn:
		return buildSearchOpOn(key)

	case *command.SearchKeyOr:
		return buildSearchOpOr(ctx, m, key, decoder)

	case *command.SearchKeyRecent:
		return buildSearchOpRecent()

	case *command.SearchKeySeen:
		return buildSearchOpSeen()

	case *command.SearchKeySentBefore:
		return buildSearchOpSentBefore(key)

	case *command.SearchKeySentOn:
		return buildSearchOpSentOn(key)

	case *command.SearchKeySentSince:
		return buildSearchOpSentSince(key)

	case *command.SearchKeySince:
		return buildSearchOpSince(key)

	case *command.SearchKeySmaller:
		return buildSearchOpSmaller(key)

	case *command.SearchKeySubject:
		return buildSearchOpSubject(key, decoder)

	case *command.SearchKeyText:
		return buildSearchOpText(key, decoder)

	case *command.SearchKeyTo:
		return buildSearchOpTo(key, decoder)

	case *command.SearchKeyUID:
		return buildSearchOpUID(m, key)

	case *command.SearchKeyUnanswered:
		return buildSearchOpUnanswered()

	case *command.SearchKeyUndeleted:
		return buildSearchOpUndeleted()

	case *command.SearchKeyUndraft:
		return buildSearchOpUndraft()

	case *command.SearchKeyUnflagged:
		return buildSearchOpUnflagged()

	case *command.SearchKeyUnkeyword:
		return buildSearchOpUnkeyword(key)

	case *command.SearchKeyUnseen:
		return buildSearchOpUnseen()

	case *command.SearchKeySeqSet:
		return buildSearchOpSeqSet(m, key)

	case *command.SearchKeyGmailLabels:
		return buildSearchOpGmailLabels(ctx, m, key)

	case *command.SearchKeyList:
		return buildSearchOpList(ctx, m, key.Keys, decoder)

	default:
		return nil, fmt.Errorf("bad search keyword")
	}
}

func buildSearchOpAll() (*buildSearchOpResult, error) {
	op := func(data *searchData) (bool, error) {
		return true, nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpAnswered() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagAnsweredLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpBcc(key *command.SearchKeyBCC, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyStr := strings.ToLower(string(decodedKey))

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("Bcc")

		return strings.Contains(strings.ToLower(value), decodedKeyStr), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpBefore(key *command.SearchKeyBefore) (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.dbMessage.date.Before(key.Value), nil
	}

	return newBuildSearchOpResult(op, needsDBMessage()), nil
}

func buildSearchOpBody(key *command.SearchKeyBody, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	keyBytes, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	keyBytesLower := bytes.ToLower(keyBytes)

	op := func(s *searchData) (bool, error) {
		section := rfc822.ParseNoAlloc(s.literal)

		return bytes.Contains(bytes.ToLower(section.Body()), keyBytesLower), nil
	}

	return newBuildSearchOpResult(op, needsLiteral()), nil
}

func buildSearchOpCc(key *command.SearchKeyCC, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyStr := strings.ToLower(string(decodedKey))

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("Cc")

		return strings.Contains(strings.ToLower(value), decodedKeyStr), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpDeleted() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagDeletedLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpDraft() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagDraftLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpFlagged() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagFlaggedLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpFrom(key *command.SearchKeyFrom, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyStr := strings.ToLower(string(decodedKey))

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("From")

		return strings.Contains(strings.ToLower(value), decodedKeyStr), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpHeader(key *command.SearchKeyHeader, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyStr := strings.ToLower(string(decodedKey))

	op := func(s *searchData) (bool, error) {
		value := s.header.Get(key.Field)

		return strings.Contains(strings.ToLower(value), decodedKeyStr), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpKeyword(key *command.SearchKeyKeyword) (*buildSearchOpResult, error) {
	flagLowerCase := strings.ToLower(key.Value)

	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(flagLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpLarger(key *command.SearchKeyLarger) (*buildSearchOpResult, error) {
	size := key.Value

	op := func(s *searchData) (bool, error) {
		return s.dbMessage.size > size, nil
	}

	return newBuildSearchOpResult(op, needsDBMessage()), nil
}

func buildSearchOpNew() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagRecentLowerCase) && !s.message.flags.ContainsUnchecked(imap.FlagSeenLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpNot(ctx context.Context, m *Mailbox, key *command.SearchKeyNot, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	toNegateOpResult, err := buildSearchOp(ctx, m, key.Key, decoder)
	if err != nil {
		return nil, err
	}

	op := func(s *searchData) (bool, error) {
		result, err := toNegateOpResult.op(s)
		if err != nil {
			return false, err
		}

		return !result, nil
	}

	result := newBuildSearchOpResult(op)
	result.merge(toNegateOpResult)

	return result, nil
}

func buildSearchOpOld() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(imap.FlagRecentLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpOn(key *command.SearchKeyOn) (*buildSearchOpResult, error) {
	onDate := key.Value

	op := func(s *searchData) (bool, error) {
		return onDate.Truncate(24 * time.Hour).Equal(s.dbMessage.date.Truncate(24 * time.Hour)), nil
	}

	return newBuildSearchOpResult(op, needsDBMessage()), nil
}

func buildSearchOpOr(ctx context.Context, m *Mailbox, key *command.SearchKeyOr, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	leftOp, err := buildSearchOp(ctx, m, key.Key1, decoder)
	if err != nil {
		return nil, err
	}

	rightOp, err := buildSearchOp(ctx, m, key.Key2, decoder)
	if err != nil {
		return nil, err
	}

	op := func(s *searchData) (bool, error) {
		leftResult, err := leftOp.op(s)
		if err != nil {
			return false, err
		}

		rightResult, err := rightOp.op(s)
		if err != nil {
			return false, err
		}

		return leftResult || rightResult, nil
	}

	result := newBuildSearchOpResult(op)
	result.merge(leftOp)
	result.merge(rightOp)

	return result, nil
}

func buildSearchOpRecent() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagRecentLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpSeen() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return s.message.flags.ContainsUnchecked(imap.FlagSeenLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpSentBefore(key *command.SearchKeySentBefore) (*buildSearchOpResult, error) {
	beforeDate := key.Value

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("Date")

		date, err := rfc5322.ParseDateTime(value)
		if err != nil {
			return false, err
		}

		date = convertToDateWithoutTZ(date)

		return date.Before(beforeDate), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpSentOn(key *command.SearchKeySentOn) (*buildSearchOpResult, error) {
	onDate := key.Value

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("Date")

		date, err := rfc5322.ParseDateTime(value)
		if err != nil {
			return false, err
		}

		// GODT-1598: Is this correct?
		date = convertToDateWithoutTZ(date)

		return date.Equal(onDate), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpSentSince(key *command.SearchKeySentSince) (*buildSearchOpResult, error) {
	sinceDate := key.Value

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("Date")

		date, err := rfc5322.ParseDateTime(value)
		if err != nil {
			return false, err
		}

		date = convertToDateWithoutTZ(date)

		return date.Equal(sinceDate) || date.After(sinceDate), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpSince(key *command.SearchKeySince) (*buildSearchOpResult, error) {
	sinceDate := key.Value

	op := func(s *searchData) (bool, error) {
		date := convertToDateWithoutTZ(s.dbMessage.date)

		return date.Equal(sinceDate) || date.After(sinceDate), nil
	}

	return newBuildSearchOpResult(op, needsDBMessage()), nil
}

func buildSearchOpSmaller(key *command.SearchKeySmaller) (*buildSearchOpResult, error) {
	size := key.Value

	op := func(s *searchData) (bool, error) {
		return s.dbMessage.size < size, nil
	}

	return newBuildSearchOpResult(op, needsDBMessage()), nil
}

func buildSearchOpSubject(key *command.SearchKeySubject, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyStr := strings.ToLower(string(decodedKey))

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("Subject")

		return strings.Contains(strings.ToLower(value), decodedKeyStr), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpText(key *command.SearchKeyText, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyLower := bytes.ToLower(decodedKey)

	op := func(s *searchData) (bool, error) {
		return bytes.Contains(bytes.ToLower(s.literal), decodedKeyLower), nil
	}

	return newBuildSearchOpResult(op, needsLiteral()), nil
}

func buildSearchOpTo(key *command.SearchKeyTo, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	decodedKey, err := decoder.Bytes([]byte(key.Value))
	if err != nil {
		return nil, err
	}

	decodedKeyStr := strings.ToLower(string(decodedKey))

	op := func(s *searchData) (bool, error) {
		value := s.header.Get("To")

		return strings.Contains(strings.ToLower(value), decodedKeyStr), nil
	}

	return newBuildSearchOpResult(op, needsHeader()), nil
}

func buildSearchOpUID(m *Mailbox, key *command.SearchKeyUID) (*buildSearchOpResult, error) {
	intervals, err := m.snap.resolveUIDInterval(key.SeqSet)
	if err != nil {
		return nil, err
	}

	op := func(s *searchData) (bool, error) {
		for _, v := range intervals {
			if v.contains(s.message.UID) {
				return true, nil
			}
		}

		return false, nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpUnanswered() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(imap.FlagAnsweredLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpUndeleted() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(imap.FlagDeletedLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpUndraft() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(imap.FlagDraftLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpUnflagged() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(imap.FlagFlaggedLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpUnkeyword(key *command.SearchKeyUnkeyword) (*buildSearchOpResult, error) {
	flagLowerCase := strings.ToLower(key.Value)

	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(flagLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpUnseen() (*buildSearchOpResult, error) {
	op := func(s *searchData) (bool, error) {
		return !s.message.flags.ContainsUnchecked(imap.FlagSeenLowerCase), nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpSeqSet(m *Mailbox, key *command.SearchKeySeqSet) (*buildSearchOpResult, error) {
	intervals, err := m.snap.resolveSeqInterval(key.SeqSet)
	if err != nil {
		return nil, err
	}

	op := func(s *searchData) (bool, error) {
		for _, v := range intervals {
			if v.contains(s.message.Seq) {
				return true, nil
			}
		}

		return false, nil
	}

	return newBuildSearchOpResult(op), nil
}

func buildSearchOpList(ctx context.Context, m *Mailbox, keys []command.SearchKey, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	return buildSearchOpListWithKeys(ctx, m, keys, decoder)
}

func buildSearchOpListWithKeys(ctx context.Context, m *Mailbox, opKeys []command.SearchKey, decoder *encoding.Decoder) (*buildSearchOpResult, error) {
	ops := make([]searchOp, 0, len(opKeys))

	opResult := newBuildSearchOpResult(nil)

	for _, opKey := range opKeys {
		result, err := buildSearchOp(ctx, m, opKey, decoder)
		if err != nil {
			return nil, err
		}

		opResult.merge(result)
		ops = append(ops, result.op)
	}

	opResult.op = func(s *searchData) (bool, error) {
		result := true

		for _, v := range ops {
			ok, err := v(s)
			if err != nil {
				return false, err
			}

			result = result && ok

			if !result {
				break
			}
		}

		return result, nil
	}

	return opResult, nil
}

func buildSearchOpGmailLabels(ctx context.Context, m *Mailbox, key *command.SearchKeyGmailLabels) (*buildSearchOpResult, error) {
	noMatch := func(s *searchData) (bool, error) { return false, nil }

	// Get the mailbox ID for this label from the connector (reads in-memory label cache).
	remoteMailboxID, ok, err := m.state.user.GetRemote().GetGmailLabelMailboxID(ctx, key.Value)
	if err != nil {
		return nil, err
	}

	if !ok {
		return newBuildSearchOpResult(noMatch), nil
	}

	// Query local DB for all messages in the label mailbox (one query).
	var memberSet map[imap.InternalMessageID]struct{}

	if err := stateDBRead(ctx, m.state, func(ctx context.Context, client db.ReadOnly) error {
		internalMboxID, err := client.GetMailboxIDFromRemoteID(ctx, remoteMailboxID)
		if db.IsErrNotFound(err) {
			// The label has not been synced yet, so no local message carries it.
			return nil
		} else if err != nil {
			return err
		}

		pairs, err := client.GetMailboxMessageIDPairs(ctx, internalMboxID)
		if err != nil {
			return err
		}

		memberSet = make(map[imap.InternalMessageID]struct{}, len(pairs))
		for _, p := range pairs {
			memberSet[p.InternalID] = struct{}{}
		}

		return nil
	}); err != nil {
		// Not the same as "no match", which would make NOT X-GM-LABELS match every message.
		return nil, err
	}

	// O(1) set lookup per message — no API calls.
	op := func(s *searchData) (bool, error) {
		_, exists := memberSet[s.message.ID.InternalID]
		return exists, nil
	}

	return newBuildSearchOpResult(op), nil
}

func convertToDateWithoutTZ(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
