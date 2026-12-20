package sqlite3

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/db_impl/sqlite3/utils"
	v1 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v1"
	v4 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func newModSeqTestClient(t *testing.T, dir string) *Client {
	t.Helper()

	client, _, err := NewClient(dir, "foo", false, false)
	require.NoError(t, err)

	require.NoError(t, client.Init(context.Background(), &imap.IncrementalUIDValidityGenerator{}))

	return client
}

func writeTx(t *testing.T, client *Client, op func(ctx context.Context, tx db.Transaction)) {
	t.Helper()

	require.NoError(t, client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
		op(ctx, tx)

		return nil
	}))
}

func readTx(t *testing.T, client *Client, op func(ctx context.Context, rd db.ReadOnly)) {
	t.Helper()

	require.NoError(t, client.Read(context.Background(), func(ctx context.Context, rd db.ReadOnly) error {
		op(ctx, rd)

		return nil
	}))
}

func counterValue(t *testing.T, ctx context.Context, rd db.ReadOnly) imap.ModSeq {
	t.Helper()

	var qw utils.QueryWrapper

	switch v := rd.(type) {
	case *writeOps:
		qw = v.qw
	case *readOps:
		qw = v.qw
	default:
		require.FailNow(t, "unexpected ops type")
	}

	value, err := utils.MapQueryRow[imap.ModSeq](ctx, qw,
		fmt.Sprintf("SELECT `%v` FROM %v", v4.ModSeqCounterFieldValue, v4.ModSeqCounterTableName))
	require.NoError(t, err)

	return value
}

func committedCounterValue(t *testing.T, client *Client) imap.ModSeq {
	t.Helper()

	var value imap.ModSeq

	readTx(t, client, func(ctx context.Context, rd db.ReadOnly) {
		value = counterValue(t, ctx, rd)
	})

	return value
}

func createTestMailbox(t *testing.T, ctx context.Context, tx db.Transaction, name string) imap.InternalMailboxID {
	t.Helper()

	mbox, err := tx.CreateMailbox(ctx, imap.MailboxID(name), name, imap.NewFlagSet(), imap.NewFlagSet(), imap.NewFlagSet(), 1)
	require.NoError(t, err)

	return mbox.ID
}

func createTestMessages(t *testing.T, ctx context.Context, tx db.Transaction, count int, flags ...string) []db.MessageIDPair {
	t.Helper()

	var pairs []db.MessageIDPair

	for i := 0; i < count; i++ {
		req := &db.CreateMessageReq{
			Message: imap.Message{
				ID:    imap.MessageID(uuid.NewString()),
				Flags: imap.NewFlagSet(flags...),
				Date:  time.Now(),
			},
			InternalID:  imap.NewInternalMessageID(),
			LiteralSize: 1,
			Body:        "body",
			Structure:   "structure",
			Envelope:    "envelope",
		}

		require.NoError(t, tx.CreateMessages(ctx, req))

		pairs = append(pairs, db.MessageIDPair{InternalID: req.InternalID, RemoteID: req.Message.ID})
	}

	return pairs
}

func internalIDs(pairs []db.MessageIDPair) []imap.InternalMessageID {
	ids, _ := db.SplitMessageIDPairSlice(pairs)

	return ids
}

func requireModSeqs(
	t *testing.T,
	ctx context.Context,
	rd db.ReadOnly,
	mboxID imap.InternalMailboxID,
	ids []imap.InternalMessageID,
	expected imap.ModSeq,
) {
	t.Helper()

	modSeqs, err := rd.GetMailboxMessagesModSeq(ctx, mboxID, ids)
	require.NoError(t, err)
	require.Len(t, modSeqs, len(ids))

	for _, id := range ids {
		require.Equal(t, expected, modSeqs[id], "message %v in mailbox %v", id, mboxID)
	}
}

func requireHighestModSeq(t *testing.T, ctx context.Context, rd db.ReadOnly, mboxID imap.InternalMailboxID, expected imap.ModSeq) {
	t.Helper()

	highest, err := rd.GetMailboxHighestModSeq(ctx, mboxID)
	require.NoError(t, err)
	require.Equal(t, expected, highest)
}

func TestModSeq_CounterIsMonotonicAcrossReopen(t *testing.T) {
	dir := t.TempDir()

	var mboxID imap.InternalMailboxID

	var last imap.ModSeq

	client := newModSeqTestClient(t, dir)

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxID = createTestMailbox(t, ctx, tx, "mbox")

		for i := 0; i < 3; i++ {
			pairs := createTestMessages(t, ctx, tx, 1)

			result, err := tx.AddMessagesToMailbox(ctx, mboxID, pairs)
			require.NoError(t, err)
			require.Len(t, result, 1)
			require.Greater(t, result[0].ModSeq, last)

			last = result[0].ModSeq
		}
	})

	require.Equal(t, last, committedCounterValue(t, client))
	require.NoError(t, client.Close())

	client = newModSeqTestClient(t, dir)

	defer func() { require.NoError(t, client.Close()) }()

	require.Equal(t, last, committedCounterValue(t, client))

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		result, err := tx.AddMessagesToMailbox(ctx, mboxID, createTestMessages(t, ctx, tx, 1))
		require.NoError(t, err)
		require.Equal(t, last+1, result[0].ModSeq)
	})
}

func TestModSeq_NewMailboxStartsAtCounter(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		first := createTestMailbox(t, ctx, tx, "first")
		requireHighestModSeq(t, ctx, tx, first, 1)

		_, err := tx.AddMessagesToMailbox(ctx, first, createTestMessages(t, ctx, tx, 2))
		require.NoError(t, err)

		counter := counterValue(t, ctx, tx)
		require.Greater(t, counter, imap.ModSeq(1))

		second := createTestMailbox(t, ctx, tx, "second")
		requireHighestModSeq(t, ctx, tx, second, counter)
	})

	// The mailbox table of a new mailbox has the mod-sequence column.
	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxID, err := tx.GetMailboxIDFromRemoteID(ctx, "second")
		require.NoError(t, err)

		pairs := createTestMessages(t, ctx, tx, 1)
		_, _, modSeq, err := tx.CreateMessageAndAddToMailbox(ctx, mboxID, &db.CreateMessageReq{
			Message:     imap.Message{ID: "remote", Flags: imap.NewFlagSet(`\Seen`), Date: time.Now()},
			InternalID:  imap.NewInternalMessageID(),
			LiteralSize: 1,
			Body:        "body",
			Structure:   "structure",
			Envelope:    "envelope",
		})
		require.NoError(t, err)
		require.NotZero(t, modSeq)
		require.Len(t, pairs, 1)

		requireHighestModSeq(t, ctx, tx, mboxID, modSeq)
	})
}

func TestModSeq_AddMessagesToMailbox(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mbox1 := createTestMailbox(t, ctx, tx, "mbox1")
		mbox2 := createTestMailbox(t, ctx, tx, "mbox2")

		pairs := createTestMessages(t, ctx, tx, 3)

		result, err := tx.AddMessagesToMailbox(ctx, mbox1, pairs)
		require.NoError(t, err)
		require.Len(t, result, 3)

		modSeq := result[0].ModSeq
		require.Greater(t, modSeq, imap.ModSeq(1))

		for _, r := range result {
			require.Equal(t, modSeq, r.ModSeq)
		}

		requireModSeqs(t, ctx, tx, mbox1, internalIDs(pairs), modSeq)
		requireHighestModSeq(t, ctx, tx, mbox1, modSeq)

		// The other mailbox is untouched.
		requireHighestModSeq(t, ctx, tx, mbox2, 1)

		snapshot, err := tx.GetMailboxMessageForNewSnapshot(ctx, mbox1)
		require.NoError(t, err)
		require.Len(t, snapshot, 3)

		for _, m := range snapshot {
			require.Equal(t, modSeq, m.ModSeq)
		}

		// Adding nothing allocates nothing.
		counter := counterValue(t, ctx, tx)
		_, err = tx.AddMessagesToMailbox(ctx, mbox1, nil)
		require.NoError(t, err)
		require.Equal(t, counter, counterValue(t, ctx, tx))
	})
}

func TestModSeq_RemoveMessagesFromMailbox(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mbox1 := createTestMailbox(t, ctx, tx, "mbox1")
		mbox2 := createTestMailbox(t, ctx, tx, "mbox2")

		pairs := createTestMessages(t, ctx, tx, 4)
		ids := internalIDs(pairs)

		added, err := tx.AddMessagesToMailbox(ctx, mbox1, pairs)
		require.NoError(t, err)

		_, err = tx.AddMessagesToMailbox(ctx, mbox2, pairs[:1])
		require.NoError(t, err)

		highest2, err := tx.GetMailboxHighestModSeq(ctx, mbox2)
		require.NoError(t, err)

		// Remove two messages, one of them is requested twice and one does not exist in the mailbox.
		absent := imap.NewInternalMessageID()
		counter := counterValue(t, ctx, tx)

		modSeq, err := tx.RemoveMessagesFromMailbox(ctx, mbox1, []imap.InternalMessageID{ids[0], ids[1], ids[1], absent})
		require.NoError(t, err)
		require.Equal(t, counter+1, modSeq)

		requireHighestModSeq(t, ctx, tx, mbox1, modSeq)

		// The other mailbox (which also contains the first message) is untouched.
		requireHighestModSeq(t, ctx, tx, mbox2, highest2)
		requireModSeqs(t, ctx, tx, mbox2, ids[:1], highest2)

		count, err := tx.GetMailboxMessageCount(ctx, mbox1)
		require.NoError(t, err)
		require.Equal(t, 2, count)

		uids, complete, err := tx.GetMailboxExpungedUIDsSince(ctx, mbox1, 0)
		require.NoError(t, err)
		require.True(t, complete)
		require.Equal(t, []imap.UID{added[0].UID, added[1].UID}, uids)

		uids, _, err = tx.GetMailboxExpungedUIDsSince(ctx, mbox1, modSeq)
		require.NoError(t, err)
		require.Empty(t, uids)

		// Removing again, or removing ids that are not present, is a no-op.
		counter = counterValue(t, ctx, tx)

		modSeq, err = tx.RemoveMessagesFromMailbox(ctx, mbox1, []imap.InternalMessageID{ids[0], absent})
		require.NoError(t, err)
		require.Zero(t, modSeq)

		modSeq, err = tx.RemoveMessagesFromMailbox(ctx, mbox1, nil)
		require.NoError(t, err)
		require.Zero(t, modSeq)

		require.Equal(t, counter, counterValue(t, ctx, tx))
	})
}

func TestModSeq_FlagOperationsBumpAllMailboxesOfChangedMessages(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxes := []imap.InternalMailboxID{
			createTestMailbox(t, ctx, tx, "mbox1"),
			createTestMailbox(t, ctx, tx, "mbox2"),
			createTestMailbox(t, ctx, tx, "mbox3"),
		}
		other := createTestMailbox(t, ctx, tx, "other")

		// The first two messages are in all three mailboxes, the third one only in the first mailbox.
		pairs := createTestMessages(t, ctx, tx, 3)
		ids := internalIDs(pairs)

		for _, mboxID := range mboxes {
			p := pairs[:2]
			if mboxID == mboxes[0] {
				p = pairs
			}

			_, err := tx.AddMessagesToMailbox(ctx, mboxID, p)
			require.NoError(t, err)
		}

		_, err := tx.AddMessagesToMailbox(ctx, other, createTestMessages(t, ctx, tx, 1))
		require.NoError(t, err)

		type state struct {
			highest imap.ModSeq
			modSeqs map[imap.InternalMessageID]imap.ModSeq
		}

		snapshot := func(mboxID imap.InternalMailboxID) state {
			highest, err := tx.GetMailboxHighestModSeq(ctx, mboxID)
			require.NoError(t, err)

			modSeqs, err := tx.GetMailboxMessagesModSeq(ctx, mboxID, ids)
			require.NoError(t, err)

			return state{highest: highest, modSeqs: modSeqs}
		}

		before := make(map[imap.InternalMailboxID]state)
		for _, mboxID := range append(mboxes, other) {
			before[mboxID] = snapshot(mboxID)
		}

		verify := func(modSeq imap.ModSeq, changedIDs db.MailboxMessageIDs, expectedChanged []imap.InternalMessageID) {
			require.Greater(t, modSeq, before[mboxes[0]].highest)
			require.NotContains(t, changedIDs, other)

			for _, mboxID := range mboxes {
				after := snapshot(mboxID)

				// Exactly the changed messages the mailbox contains are reported for it.
				var expectedInMailbox []imap.InternalMessageID

				for _, id := range expectedChanged {
					if _, ok := after.modSeqs[id]; ok {
						expectedInMailbox = append(expectedInMailbox, id)
					}
				}

				require.ElementsMatch(t, expectedInMailbox, changedIDs[mboxID], "mailbox %v", mboxID)

				for _, id := range ids {
					_, inMailbox := after.modSeqs[id]
					if !inMailbox {
						continue
					}

					if slicesContains(expectedChanged, id) {
						require.Equal(t, modSeq, after.modSeqs[id])
					} else {
						require.Equal(t, before[mboxID].modSeqs[id], after.modSeqs[id])
					}
				}

				touched := false

				for _, id := range expectedChanged {
					if _, ok := after.modSeqs[id]; ok {
						touched = true
					}
				}

				if touched {
					require.Equal(t, modSeq, after.highest)
				} else {
					require.Equal(t, before[mboxID].highest, after.highest)
				}

				before[mboxID] = after
			}

			// Mailboxes without any of the messages are never touched.
			require.Equal(t, before[other], snapshot(other))
		}

		// Add a flag to the first and the third message.
		modSeq, changed, err := tx.AddFlagToMessages(ctx, []imap.InternalMessageID{ids[0], ids[2]}, `\Seen`)
		require.NoError(t, err)
		verify(modSeq, changed, []imap.InternalMessageID{ids[0], ids[2]})

		// Only the second message does not have the flag yet.
		modSeq, changed, err = tx.AddFlagToMessages(ctx, ids, `\Seen`)
		require.NoError(t, err)
		verify(modSeq, changed, []imap.InternalMessageID{ids[1]})

		// Remove the flag from the first two messages and from the third one twice.
		modSeq, changed, err = tx.RemoveFlagFromMessages(ctx, []imap.InternalMessageID{ids[0], ids[1], ids[2], ids[2]}, `\Seen`)
		require.NoError(t, err)
		verify(modSeq, changed, ids)

		// Replace the flags: the first message already has the exact set, the second one has a flag too much.
		_, _, err = tx.AddFlagToMessages(ctx, ids[:1], `\Flagged`)
		require.NoError(t, err)
		_, _, err = tx.AddFlagToMessages(ctx, ids[1:2], `\Answered`)
		require.NoError(t, err)

		for _, mboxID := range append(mboxes, other) {
			before[mboxID] = snapshot(mboxID)
		}

		modSeq, changed, err = tx.SetFlagsOnMessages(ctx, ids, imap.NewFlagSet(`\Flagged`))
		require.NoError(t, err)
		verify(modSeq, changed, ids[1:])

		flags, err := tx.GetMessagesFlags(ctx, ids)
		require.NoError(t, err)

		for _, f := range flags {
			require.True(t, f.FlagSet.Equals(imap.NewFlagSet(`\Flagged`)), "flags of %v: %v", f.ID, f.FlagSet)
		}

		// Setting the flags to the empty set removes all of them.
		modSeq, changed, err = tx.SetFlagsOnMessages(ctx, ids, imap.NewFlagSet())
		require.NoError(t, err)
		verify(modSeq, changed, ids)

		flags, err = tx.GetMessagesFlags(ctx, ids)
		require.NoError(t, err)

		for _, f := range flags {
			require.Zero(t, f.FlagSet.Len(), "flags of %v: %v", f.ID, f.FlagSet)
		}
	})
}

func slicesContains(ids []imap.InternalMessageID, id imap.InternalMessageID) bool {
	for _, i := range ids {
		if i == id {
			return true
		}
	}

	return false
}

func TestModSeq_UnchangedFlagsDoNotBump(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxID := createTestMailbox(t, ctx, tx, "mbox")

		pairs := createTestMessages(t, ctx, tx, 2, `\Seen`, `\Flagged`)
		ids := internalIDs(pairs)

		_, err := tx.AddMessagesToMailbox(ctx, mboxID, pairs)
		require.NoError(t, err)

		counter := counterValue(t, ctx, tx)
		highest, err := tx.GetMailboxHighestModSeq(ctx, mboxID)
		require.NoError(t, err)

		check := func(modSeq imap.ModSeq, changed db.MailboxMessageIDs, err error) {
			require.NoError(t, err)
			require.Zero(t, modSeq)
			require.Empty(t, changed)
			require.Equal(t, counter, counterValue(t, ctx, tx))
			requireHighestModSeq(t, ctx, tx, mboxID, highest)
			requireModSeqs(t, ctx, tx, mboxID, ids, highest)
		}

		modSeq, changed, err := tx.AddFlagToMessages(ctx, ids, `\Seen`)
		check(modSeq, changed, err)

		modSeq, changed, err = tx.RemoveFlagFromMessages(ctx, ids, `\Answered`)
		check(modSeq, changed, err)

		modSeq, changed, err = tx.SetFlagsOnMessages(ctx, ids, imap.NewFlagSet(`\Seen`, `\Flagged`))
		check(modSeq, changed, err)

		modSeq, changed, err = tx.SetMailboxMessagesDeletedFlag(ctx, mboxID, ids, false)
		check(modSeq, changed, err)

		modSeq, changed, err = tx.AddFlagToMessages(ctx, nil, `\Seen`)
		check(modSeq, changed, err)

		modSeq, changed, err = tx.SetFlagsOnMessages(ctx, nil, imap.NewFlagSet())
		check(modSeq, changed, err)
	})
}

func TestModSeq_FlagChangeOnlyReportsMailboxesContainingMessage(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mbox1 := createTestMailbox(t, ctx, tx, "mbox1")
		mbox2 := createTestMailbox(t, ctx, tx, "mbox2")

		pairs := createTestMessages(t, ctx, tx, 2)
		ids := internalIDs(pairs)

		for _, mboxID := range []imap.InternalMailboxID{mbox1, mbox2} {
			_, err := tx.AddMessagesToMailbox(ctx, mboxID, pairs)
			require.NoError(t, err)
		}

		// The first message is removed from the second mailbox but stays in the first one.
		_, err := tx.RemoveMessagesFromMailbox(ctx, mbox2, ids[:1])
		require.NoError(t, err)

		highest2, err := tx.GetMailboxHighestModSeq(ctx, mbox2)
		require.NoError(t, err)

		modSeq, changed, err := tx.AddFlagToMessages(ctx, ids, `\Seen`)
		require.NoError(t, err)
		require.Greater(t, modSeq, highest2)
		require.Len(t, changed, 2)
		require.ElementsMatch(t, ids, changed[mbox1])
		require.Equal(t, ids[1:], changed[mbox2])

		requireHighestModSeq(t, ctx, tx, mbox1, modSeq)
		requireHighestModSeq(t, ctx, tx, mbox2, modSeq)

		// A change that only concerns the first message does not touch the second mailbox anymore.
		modSeq2, changed, err := tx.RemoveFlagFromMessages(ctx, ids[:1], `\Seen`)
		require.NoError(t, err)
		require.Greater(t, modSeq2, modSeq)
		require.Equal(t, db.MailboxMessageIDs{mbox1: ids[:1]}, changed)

		requireHighestModSeq(t, ctx, tx, mbox1, modSeq2)
		requireHighestModSeq(t, ctx, tx, mbox2, modSeq)
	})
}

func TestModSeq_DeletedFlagOnlyBumpsOwnMailbox(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mbox1 := createTestMailbox(t, ctx, tx, "mbox1")
		mbox2 := createTestMailbox(t, ctx, tx, "mbox2")

		pairs := createTestMessages(t, ctx, tx, 3)
		ids := internalIDs(pairs)

		for _, mboxID := range []imap.InternalMailboxID{mbox1, mbox2} {
			_, err := tx.AddMessagesToMailbox(ctx, mboxID, pairs)
			require.NoError(t, err)
		}

		highest1, err := tx.GetMailboxHighestModSeq(ctx, mbox1)
		require.NoError(t, err)
		highest2, err := tx.GetMailboxHighestModSeq(ctx, mbox2)
		require.NoError(t, err)

		// Set the flag on two messages.
		modSeq, changed, err := tx.SetMailboxMessagesDeletedFlag(ctx, mbox1, ids[:2], true)
		require.NoError(t, err)
		require.Greater(t, modSeq, highest2)
		require.Len(t, changed, 1)
		require.ElementsMatch(t, ids[:2], changed[mbox1])

		requireHighestModSeq(t, ctx, tx, mbox1, modSeq)
		requireHighestModSeq(t, ctx, tx, mbox2, highest2)
		requireModSeqs(t, ctx, tx, mbox1, ids[:2], modSeq)
		requireModSeqs(t, ctx, tx, mbox1, ids[2:], highest1)
		requireModSeqs(t, ctx, tx, mbox2, ids, highest2)

		// Setting it on one message that has it and one that does not only changes the latter.
		modSeq2, changed, err := tx.SetMailboxMessagesDeletedFlag(ctx, mbox1, ids[1:], true)
		require.NoError(t, err)
		require.Greater(t, modSeq2, modSeq)
		require.Equal(t, db.MailboxMessageIDs{mbox1: {ids[2]}}, changed)

		requireModSeqs(t, ctx, tx, mbox1, ids[:2], modSeq)
		requireModSeqs(t, ctx, tx, mbox1, ids[2:], modSeq2)
		requireHighestModSeq(t, ctx, tx, mbox1, modSeq2)

		// Unsetting it again.
		modSeq3, changed, err := tx.SetMailboxMessagesDeletedFlag(ctx, mbox1, ids[:1], false)
		require.NoError(t, err)
		require.Greater(t, modSeq3, modSeq2)
		require.Equal(t, db.MailboxMessageIDs{mbox1: ids[:1]}, changed)
		requireModSeqs(t, ctx, tx, mbox1, ids[:1], modSeq3)

		// The recent flag never changes the mod-sequence.
		require.NoError(t, tx.ClearRecentFlagsInMailbox(ctx, mbox1))
		require.NoError(t, tx.ClearRecentFlagInMailboxOnMessage(ctx, mbox2, ids[0]))
		requireHighestModSeq(t, ctx, tx, mbox1, modSeq3)
		requireHighestModSeq(t, ctx, tx, mbox2, highest2)
		requireModSeqs(t, ctx, tx, mbox2, ids, highest2)
	})
}

func TestModSeq_ExpungedUIDsAndPruning(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mbox1 := createTestMailbox(t, ctx, tx, "mbox1")
		mbox2 := createTestMailbox(t, ctx, tx, "mbox2")

		pairs := createTestMessages(t, ctx, tx, 6)
		ids := internalIDs(pairs)

		added, err := tx.AddMessagesToMailbox(ctx, mbox1, pairs)
		require.NoError(t, err)

		_, err = tx.AddMessagesToMailbox(ctx, mbox2, pairs[:2])
		require.NoError(t, err)

		// Expunge in four steps, the last one holds two messages.
		var modSeqs []imap.ModSeq

		for _, step := range [][]imap.InternalMessageID{ids[0:1], ids[1:2], ids[2:3], ids[3:5]} {
			modSeq, err := tx.RemoveMessagesFromMailbox(ctx, mbox1, step)
			require.NoError(t, err)

			modSeqs = append(modSeqs, modSeq)
		}

		// One expunge in the other mailbox.
		_, err = tx.RemoveMessagesFromMailbox(ctx, mbox2, ids[:1])
		require.NoError(t, err)

		uids := func(since imap.ModSeq) ([]imap.UID, bool) {
			result, complete, err := tx.GetMailboxExpungedUIDsSince(ctx, mbox1, since)
			require.NoError(t, err)

			return result, complete
		}

		result, complete := uids(0)
		require.True(t, complete)
		require.Equal(t, []imap.UID{added[0].UID, added[1].UID, added[2].UID, added[3].UID, added[4].UID}, result)

		result, complete = uids(modSeqs[1])
		require.True(t, complete)
		require.Equal(t, []imap.UID{added[2].UID, added[3].UID, added[4].UID}, result)

		// Keeping at least as many records as there are is a no-op.
		require.NoError(t, tx.PruneMailboxExpunged(ctx, 5))

		result, complete = uids(0)
		require.True(t, complete)
		require.Len(t, result, 5)

		// Keep the newest three: the last two messages and one of the previous step... which is the oldest of the rest.
		require.NoError(t, tx.PruneMailboxExpunged(ctx, 3))

		result, complete = uids(modSeqs[1])
		require.True(t, complete)
		require.Equal(t, []imap.UID{added[2].UID, added[3].UID, added[4].UID}, result)

		result, complete = uids(modSeqs[0])
		require.False(t, complete)
		require.Equal(t, []imap.UID{added[2].UID, added[3].UID, added[4].UID}, result)

		result, complete = uids(0)
		require.False(t, complete)
		require.Len(t, result, 3)

		// The mailbox with a single record is not affected as it is below the limit.
		result2, complete, err := tx.GetMailboxExpungedUIDsSince(ctx, mbox2, 0)
		require.NoError(t, err)
		require.True(t, complete)
		require.Equal(t, []imap.UID{1}, result2)

		// Pruning never lowers the floor.
		require.NoError(t, tx.PruneMailboxExpunged(ctx, 100))
		_, complete = uids(modSeqs[0])
		require.False(t, complete)

		// Prune everything.
		require.NoError(t, tx.PruneMailboxExpunged(ctx, 0))

		result, complete = uids(modSeqs[3])
		require.True(t, complete)
		require.Empty(t, result)

		_, complete = uids(modSeqs[3] - 1)
		require.False(t, complete)

		// The highest mod-sequence is kept.
		requireHighestModSeq(t, ctx, tx, mbox1, modSeqs[3])
	})
}

func TestModSeq_DeleteMailboxRemovesModSeqRows(t *testing.T) {
	for name, deleteFn := range map[string]func(context.Context, db.Transaction, imap.MailboxID) error{
		"DeleteMailboxWithRemoteID": func(ctx context.Context, tx db.Transaction, id imap.MailboxID) error {
			return tx.DeleteMailboxWithRemoteID(ctx, id)
		},
		"DeleteMailboxWithRemoteIDSilent": func(ctx context.Context, tx db.Transaction, id imap.MailboxID) error {
			return tx.DeleteMailboxWithRemoteIDSilent(ctx, id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			client := newModSeqTestClient(t, t.TempDir())

			defer func() { require.NoError(t, client.Close()) }()

			var mboxID imap.InternalMailboxID

			writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
				mboxID = createTestMailbox(t, ctx, tx, "mbox")
				keep := createTestMailbox(t, ctx, tx, "keep")

				pairs := createTestMessages(t, ctx, tx, 2)

				for _, id := range []imap.InternalMailboxID{mboxID, keep} {
					_, err := tx.AddMessagesToMailbox(ctx, id, pairs)
					require.NoError(t, err)
				}

				_, err := tx.RemoveMessagesFromMailbox(ctx, mboxID, internalIDs(pairs[:1]))
				require.NoError(t, err)

				_, err = tx.RemoveMessagesFromMailbox(ctx, keep, internalIDs(pairs[:1]))
				require.NoError(t, err)

				require.NoError(t, deleteFn(ctx, tx, "mbox"))
			})

			count := func(table string) int {
				var n int

				require.NoError(t, client.db.QueryRow(
					fmt.Sprintf("SELECT COUNT(*) FROM `%v` WHERE `mailbox_id` = ?", table), mboxID,
				).Scan(&n))

				return n
			}

			require.Zero(t, count(v4.MailboxModSeqTableName))
			require.Zero(t, count(v4.MailboxExpungedTableName))
			require.Zero(t, count(v1.MessageToMailboxTableName))

			var remaining int

			require.NoError(t, client.db.QueryRow(
				fmt.Sprintf("SELECT COUNT(*) FROM `%v`", v4.MailboxExpungedTableName),
			).Scan(&remaining))
			require.Equal(t, 1, remaining)
		})
	}
}
