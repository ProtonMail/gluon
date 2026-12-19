package state

import (
	"cmp"
	"context"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/bradenaw/juniper/xslices"
)

type snapshot struct {
	mboxID db.MailboxIDPair

	state    *State
	messages *snapMsgList

	// highestModSeq is the highest mod-sequence of the mailbox the client has been told about.
	highestModSeq imap.ModSeq

	// uidNext is the UID the next message of the mailbox will get as far as the snapshot knows. It is read together
	// with the messages and raised when a message is appended, so UIDs above it have not been announced to the client.
	uidNext imap.UID
}

func newSnapshot(ctx context.Context, state *State, client db.ReadOnly, mbox *db.Mailbox) (*snapshot, error) {
	snapshotMessages, err := client.GetMailboxMessageForNewSnapshot(ctx, mbox.ID)
	if err != nil {
		return nil, err
	}

	highestModSeq, err := client.GetMailboxHighestModSeq(ctx, mbox.ID)
	if err != nil {
		return nil, err
	}

	uidNext, err := client.GetMailboxUID(ctx, mbox.ID)
	if err != nil {
		return nil, err
	}

	snap := &snapshot{
		mboxID:        db.NewMailboxIDPair(mbox),
		state:         state,
		messages:      newMsgList(len(snapshotMessages)),
		highestModSeq: highestModSeq,
		uidNext:       uidNext,
	}

	for _, snapshotMessage := range snapshotMessages {
		if err := snap.messages.insert(
			db.MessageIDPair{InternalID: snapshotMessage.InternalID, RemoteID: snapshotMessage.RemoteID},
			snapshotMessage.UID,
			snapshotMessage.GetFlagSet(),
			snapshotMessage.ModSeq,
		); err != nil {
			return nil, err
		}
	}

	return snap, nil
}

func newEmptySnapshot(state *State, mbox *db.Mailbox) *snapshot {
	return &snapshot{
		mboxID:   db.NewMailboxIDPair(mbox),
		state:    state,
		messages: newMsgList(0),
	}
}

func (snap *snapshot) len() int {
	return snap.messages.len()
}

func (snap *snapshot) hasMessage(messageID imap.InternalMessageID) bool {
	return snap.messages.has(messageID)
}

func (snap *snapshot) getMessageSeq(messageID imap.InternalMessageID) (imap.SeqID, error) {
	msg, ok := snap.messages.get(messageID)
	if !ok {
		return 0, ErrNoSuchMessage
	}

	return msg.Seq, nil
}

func (snap *snapshot) getMessageUID(messageID imap.InternalMessageID) (imap.UID, error) {
	msg, ok := snap.messages.get(messageID)
	if !ok {
		return 0, ErrNoSuchMessage
	}

	return msg.UID, nil
}

func (snap *snapshot) getMessageFlags(messageID imap.InternalMessageID) (imap.FlagSet, error) {
	msg, ok := snap.messages.get(messageID)
	if !ok {
		return nil, ErrNoSuchMessage
	}

	return msg.flags, nil
}

func (snap *snapshot) getMessageModSeq(messageID imap.InternalMessageID) (imap.ModSeq, error) {
	msg, ok := snap.messages.get(messageID)
	if !ok {
		return 0, ErrNoSuchMessage
	}

	return msg.modSeq, nil
}

// raiseMessageModSeq raises the mod-sequence of the message to the given value. It reports whether the value changed.
func (snap *snapshot) raiseMessageModSeq(messageID imap.InternalMessageID, modSeq imap.ModSeq) (bool, error) {
	msg, ok := snap.messages.get(messageID)
	if !ok {
		return false, ErrNoSuchMessage
	}

	if modSeq <= msg.modSeq {
		return false, nil
	}

	msg.modSeq = modSeq

	snap.raiseHighestModSeq(modSeq)

	return true, nil
}

// raiseHighestModSeq raises the highest mod-sequence of the mailbox to the given value, it never decreases.
func (snap *snapshot) raiseHighestModSeq(modSeq imap.ModSeq) {
	snap.highestModSeq = max(snap.highestModSeq, modSeq)
}

func (snap *snapshot) setMessageFlags(messageID imap.InternalMessageID, flags imap.FlagSet) error {
	msg, ok := snap.messages.get(messageID)
	if !ok {
		return ErrNoSuchMessage
	}

	if recent := msg.flags.ContainsUnchecked(imap.FlagRecentLowerCase); recent {
		flags = flags.Add(imap.FlagRecent)
	}

	msg.toExpunge = flags.ContainsUnchecked(imap.FlagDeletedLowerCase)

	msg.flags = flags

	return nil
}

// nolint: unused
func (snap *snapshot) getAllMessages() []snapMsgWithSeq {
	allMessages := snap.messages.all()
	result := make([]snapMsgWithSeq, len(allMessages))

	for i, v := range allMessages {
		result[i] = snapMsgWithSeq{
			Seq:     imap.SeqID(uint32(i + 1)),
			snapMsg: v,
		}
	}

	return result
}

// nolint: unused
func (snap *snapshot) getAllMessageIDs() []db.MessageIDPair {
	return xslices.Map(snap.messages.all(), func(msg *snapMsg) db.MessageIDPair {
		return msg.ID
	})
}

func (snap *snapshot) getAllMessagesIDsMarkedDelete() []db.MessageIDPair {
	var msgs []db.MessageIDPair

	for _, v := range snap.messages.all() {
		if v.toExpunge {
			msgs = append(msgs, v.ID)
		}
	}

	return msgs
}

func (snap *snapshot) getMessagesInRange(ctx context.Context, seq []command.SeqRange) ([]snapMsgWithSeq, error) {
	switch {
	case contexts.IsUID(ctx):
		return snap.getMessagesInUIDRange(seq)

	default:
		return snap.getMessagesInSeqRange(seq)
	}
}

type SeqInterval struct {
	begin imap.SeqID
	end   imap.SeqID
}

func (s SeqInterval) contains(seq imap.SeqID) bool {
	return seq >= s.begin && seq <= s.end
}

type UIDInterval struct {
	begin imap.UID
	end   imap.UID
}

func (u UIDInterval) contains(uid imap.UID) bool {
	return uid >= u.begin && uid <= u.end
}

// normalizeSeqIntervals returns the given intervals sorted by begin with all overlapping and adjacent intervals merged.
// The input slice is not modified.
func normalizeSeqIntervals(intervals []SeqInterval) []SeqInterval {
	if len(intervals) == 0 {
		return nil
	}

	sorted := slices.Clone(intervals)
	slices.SortFunc(sorted, func(a, b SeqInterval) int { return cmp.Compare(a.begin, b.begin) })

	res := sorted[:1]

	for _, v := range sorted[1:] {
		last := &res[len(res)-1]

		if last.end == math.MaxUint32 || v.begin <= last.end+1 {
			last.end = max(last.end, v.end)
		} else {
			res = append(res, v)
		}
	}

	return res
}

// seqIntervalsContain reports whether seq lies within one of the given intervals, which must be normalized.
func seqIntervalsContain(intervals []SeqInterval, seq imap.SeqID) bool {
	i := sort.Search(len(intervals), func(i int) bool { return intervals[i].end >= seq })

	return i < len(intervals) && intervals[i].contains(seq)
}

// normalizeUIDIntervals returns the given intervals sorted by begin with all overlapping and adjacent intervals merged.
// The input slice is not modified.
func normalizeUIDIntervals(intervals []UIDInterval) []UIDInterval {
	if len(intervals) == 0 {
		return nil
	}

	sorted := slices.Clone(intervals)
	slices.SortFunc(sorted, func(a, b UIDInterval) int { return cmp.Compare(a.begin, b.begin) })

	res := sorted[:1]

	for _, v := range sorted[1:] {
		last := &res[len(res)-1]

		if last.end == math.MaxUint32 || v.begin <= last.end+1 {
			last.end = max(last.end, v.end)
		} else {
			res = append(res, v)
		}
	}

	return res
}

// uidIntervalsContain reports whether uid lies within one of the given intervals, which must be normalized.
func uidIntervalsContain(intervals []UIDInterval, uid imap.UID) bool {
	i := sort.Search(len(intervals), func(i int) bool { return intervals[i].end >= uid })

	return i < len(intervals) && intervals[i].contains(uid)
}

func (snap *snapshot) resolveSeqInterval(seq []command.SeqRange) ([]SeqInterval, error) {
	return snap.messages.resolveSeqInterval(seq)
}

func (snap *snapshot) resolveUIDInterval(seq []command.SeqRange) ([]UIDInterval, error) {
	return snap.messages.resolveUIDInterval(seq)
}

func (snap *snapshot) getMessagesInSeqRange(seq []command.SeqRange) ([]snapMsgWithSeq, error) {
	return snap.messages.getMessagesInSeqRange(seq)
}

func (snap *snapshot) getMessagesInUIDRange(seq []command.SeqRange) ([]snapMsgWithSeq, error) {
	return snap.messages.getMessagesInUIDRange(seq)
}

func (snap *snapshot) firstMessageWithFlag(flag string) (snapMsgWithSeq, bool) {
	flagLower := strings.ToLower(flag)

	for i, msg := range snap.messages.msg {
		if msg.flags.ContainsUnchecked(flagLower) {
			return snapMsgWithSeq{Seq: imap.SeqID(uint32(i + 1)), snapMsg: msg}, true
		}
	}

	return snapMsgWithSeq{}, false
}

func (snap *snapshot) firstMessageWithoutFlag(flag string) (snapMsgWithSeq, bool) {
	flagLower := strings.ToLower(flag)

	for i, msg := range snap.messages.msg {
		if !msg.flags.ContainsUnchecked(flagLower) {
			return snapMsgWithSeq{Seq: imap.SeqID(uint32(i + 1)), snapMsg: msg}, true
		}
	}

	return snapMsgWithSeq{}, false
}

func (snap *snapshot) getMessagesWithFlag(flag string) []snapMsgWithSeq {
	flagLower := strings.ToLower(flag)

	return snap.messages.where(func(msg snapMsgWithSeq) bool {
		return msg.flags.ContainsUnchecked(flagLower)
	})
}

func (snap *snapshot) getMessagesWithFlagCount(flag string) int {
	flagLower := strings.ToLower(flag)

	return snap.messages.whereCount(func(msg snapMsgWithSeq) bool {
		return msg.flags.ContainsUnchecked(flagLower)
	})
}

func (snap *snapshot) getMessagesWithoutFlag(flag string) []snapMsgWithSeq {
	flagLower := strings.ToLower(flag)

	return snap.messages.where(func(msg snapMsgWithSeq) bool {
		return !msg.flags.ContainsUnchecked(flagLower)
	})
}

func (snap *snapshot) getMessagesWithoutFlagCount(flag string) int {
	flagLower := strings.ToLower(flag)

	return snap.messages.whereCount(func(msg snapMsgWithSeq) bool {
		return !msg.flags.ContainsUnchecked(flagLower)
	})
}

func (snap *snapshot) appendMessage(messageID db.MessageIDPair, uid imap.UID, flags imap.FlagSet, modSeq imap.ModSeq) error {
	snap.raiseHighestModSeq(modSeq)
	snap.uidNext = max(snap.uidNext, uid+1)

	return snap.messages.insert(
		messageID,
		uid,
		flags,
		modSeq,
	)
}

func (snap *snapshot) appendMessageFromOtherState(messageID db.MessageIDPair, uid imap.UID, flags imap.FlagSet, modSeq imap.ModSeq) error {
	snap.raiseHighestModSeq(modSeq)
	snap.uidNext = max(snap.uidNext, uid+1)

	snap.messages.insertOutOfOrder(
		messageID,
		uid,
		flags,
		modSeq,
	)

	return nil
}

func (snap *snapshot) expungeMessage(messageID imap.InternalMessageID) error {
	if ok := snap.messages.remove(messageID); !ok {
		return ErrNoSuchMessage
	}

	return nil
}

func (snap *snapshot) updateMailboxRemoteID(internalID imap.InternalMailboxID, remoteID imap.MailboxID) error {
	if snap.mboxID.InternalID != internalID {
		return ErrNoSuchMailbox
	}

	snap.mboxID.RemoteID = remoteID

	return nil
}

func (snap *snapshot) updateMessageRemoteID(internalID imap.InternalMessageID, remoteID imap.MessageID) error {
	if ok := snap.messages.update(internalID, remoteID); !ok {
		return ErrNoSuchMessage
	}

	return nil
}
