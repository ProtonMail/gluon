package state

import (
	"context"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/imap/command"
	"github.com/ProtonMail/gluon/internal/response"
)

// QResync returns the responses that bring a client that remembers the given state of the selected mailbox up to date
// (RFC 7162 section 3.2.5): the UIDs that were expunged in the meantime followed by the messages that changed.
// Nothing is returned if the UID validity of the client does not match the one of the mailbox.
//
// The responses refer to the snapshot of the selected mailbox. Messages that are expunged after the snapshot was loaded
// are still part of it. They are not reported here, because the client learns about them from the regular responders,
// which also adjust the sequence numbers.
func (m *Mailbox) QResync(ctx context.Context, params *command.QResyncParams) ([]response.Response, error) {
	if params.UIDValidity != m.uidValidity {
		return nil, nil
	}

	var res []response.Response

	vanished, err := m.vanishedUIDs(ctx, params.KnownUIDs, params.ModSeq)
	if err != nil {
		return nil, err
	}

	if len(vanished) > 0 {
		res = append(res, response.Vanished(vanished).WithEarlier())
	}

	return append(res, m.changedSince(params.KnownUIDs, params.ModSeq)...), nil
}

// changedSince returns a FETCH response for every message of the snapshot that has a higher mod-sequence than the
// given one. If known is not nil, only messages within the set are considered.
func (m *Mailbox) changedSince(known []command.SeqRange, modSeq imap.ModSeq) []response.Response {
	msgs := m.snap.messages.msg
	if len(msgs) == 0 {
		return nil
	}

	var intervals []UIDInterval

	if known != nil {
		intervals = resolveUIDSet(known, msgs[len(msgs)-1].UID)
		if len(intervals) == 0 {
			return nil
		}
	}

	var res []response.Response

	for i, msg := range msgs {
		if msg.modSeq <= modSeq {
			continue
		}

		if intervals != nil && !uidIntervalsContain(intervals, msg.UID) {
			continue
		}

		res = append(res, response.Fetch(imap.SeqID(uint32(i+1))).WithItems(
			response.ItemUID(msg.UID),
			response.ItemFlags(msg.flags),
			response.ItemModSeq(msg.modSeq),
		))
	}

	return res
}

// vanishedUIDs returns the sorted UIDs within the given set that were expunged from the mailbox after the given
// mod-sequence and are not part of the snapshot. If set is nil, all UIDs of the mailbox are considered. An asterisk
// stands for the highest UID that the snapshot knows of. UIDs of messages that were added to the mailbox after the
// snapshot was loaded are not part of the snapshot yet, but they must not be reported as vanished either, the client
// learns about them with an EXISTS response.
//
// The expunged messages are only remembered for a limited time. If the mod-sequence is older than that, all UIDs of
// the set that are not in the snapshot are reported (RFC 7162 section 3.2.5.2).
func (m *Mailbox) vanishedUIDs(ctx context.Context, set []command.SeqRange, since imap.ModSeq) ([]imap.UID, error) {
	var (
		expunged []imap.UID
		complete bool
	)

	if err := stateDBRead(ctx, m.state, func(ctx context.Context, client db.ReadOnly) error {
		var err error

		expunged, complete, err = client.GetMailboxExpungedUIDsSince(ctx, m.id.InternalID, since)

		return err
	}); err != nil {
		return nil, err
	}

	uidNext := m.snap.uidNext

	if uidNext <= 1 {
		return nil, nil
	}

	maxUID := uidNext - 1

	intervals := []UIDInterval{{begin: 1, end: maxUID}}
	if set != nil {
		intervals = resolveUIDSet(set, maxUID)
	}

	if len(intervals) == 0 {
		return nil, nil
	}

	return findVanishedUIDs(m.snap.messages, intervals, expunged, complete), nil
}

// findVanishedUIDs returns the UIDs within the intervals, which have to be normalized, that are not part of the
// messages. If complete is true, these are the UIDs from expunged, the sorted UIDs of the expunged messages. Otherwise
// the expunged messages are not fully known and every UID of the intervals that is not part of the messages is
// reported.
//
// UIDs of the messages are never reported even if they are listed as expunged. The expunged UIDs are read after the
// messages were loaded, so a message can be expunged in between. The client has to learn about it from the regular
// EXPUNGE or VANISHED response, otherwise its sequence numbers would be wrong.
func findVanishedUIDs(list *snapMsgList, intervals []UIDInterval, expunged []imap.UID, complete bool) []imap.UID {
	var res []imap.UID

	if complete {
		for _, uid := range expunged {
			if !uidIntervalsContain(intervals, uid) {
				continue
			}

			if _, ok := list.binarySearchByUID(uid); ok {
				continue
			}

			res = append(res, uid)
		}

		return res
	}

	msgs := list.msg

	for _, interval := range intervals {
		idx, _ := list.binarySearchByUID(interval.begin)

		for uid := interval.begin; uid <= interval.end; {
			if idx < len(msgs) && msgs[idx].UID == uid {
				idx++
				uid++

				continue
			}

			// All UIDs up to the next message are gone.
			end := interval.end
			if idx < len(msgs) && msgs[idx].UID-1 < end {
				end = msgs[idx].UID - 1
			}

			for ; uid <= end; uid++ {
				res = append(res, uid)
			}
		}
	}

	return res
}

// resolveUIDSet resolves the set to sorted, non-overlapping intervals within 1 and maxUID. An asterisk stands for
// maxUID.
func resolveUIDSet(set []command.SeqRange, maxUID imap.UID) []UIDInterval {
	intervals := make([]UIDInterval, 0, len(set))

	resolve := func(num command.SeqNum) imap.UID {
		if num.IsAsterisk() {
			return maxUID
		}

		return imap.UID(uint32(num))
	}

	for _, seqRange := range set {
		begin, end := resolve(seqRange.Begin), resolve(seqRange.End)

		if begin > end {
			begin, end = end, begin
		}

		begin = max(begin, 1)
		end = min(end, maxUID)

		if begin > end {
			continue
		}

		intervals = append(intervals, UIDInterval{begin: begin, end: end})
	}

	return normalizeUIDIntervals(intervals)
}
