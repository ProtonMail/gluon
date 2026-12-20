package sqlite3

import (
	"context"
	"testing"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/stretchr/testify/require"
)

func requireMailboxStatus(t *testing.T, ctx context.Context, rd db.ReadOnly, mboxID imap.InternalMailboxID, messages, recent, unseen int, uidNext imap.UID) {
	t.Helper()

	status, err := rd.GetMailboxStatus(ctx, mboxID)
	require.NoError(t, err)

	highest, err := rd.GetMailboxHighestModSeq(ctx, mboxID)
	require.NoError(t, err)

	require.Equal(t, db.MailboxStatus{
		Messages:      messages,
		Recent:        recent,
		Unseen:        unseen,
		UIDNext:       uidNext,
		HighestModSeq: highest,
	}, status)
}

func TestMailboxStatus_EmptyMailbox(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxID := createTestMailbox(t, ctx, tx, "empty")

		requireMailboxStatus(t, ctx, tx, mboxID, 0, 0, 0, 1)
	})
}

func TestMailboxStatus_CountsRecentSeenAndDeleted(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxID := createTestMailbox(t, ctx, tx, "mbox")

		seen := createTestMessages(t, ctx, tx, 2, imap.FlagSeen)
		flagged := createTestMessages(t, ctx, tx, 3, imap.FlagFlagged)
		plain := createTestMessages(t, ctx, tx, 4)

		for _, pairs := range [][]db.MessageIDPair{seen, flagged, plain} {
			_, err := tx.AddMessagesToMailbox(ctx, mboxID, pairs)
			require.NoError(t, err)
		}

		// New messages in a mailbox are recent.
		requireMailboxStatus(t, ctx, tx, mboxID, 9, 9, 7, 10)

		require.NoError(t, tx.ClearRecentFlagsInMailbox(ctx, mboxID))
		requireMailboxStatus(t, ctx, tx, mboxID, 9, 0, 7, 10)

		// Deleted messages are still part of the mailbox and are not seen.
		_, _, err := tx.SetMailboxMessagesDeletedFlag(ctx, mboxID, internalIDs(append(seen[:1:1], plain[:2]...)), true)
		require.NoError(t, err)
		requireMailboxStatus(t, ctx, tx, mboxID, 9, 0, 7, 10)

		_, _, err = tx.AddFlagToMessages(ctx, internalIDs(plain), imap.FlagSeen)
		require.NoError(t, err)
		requireMailboxStatus(t, ctx, tx, mboxID, 9, 0, 3, 10)

		_, _, err = tx.RemoveFlagFromMessages(ctx, internalIDs(seen), imap.FlagSeen)
		require.NoError(t, err)
		requireMailboxStatus(t, ctx, tx, mboxID, 9, 0, 5, 10)

		// Removed messages do not count, but their UIDs are not reused.
		_, err = tx.RemoveMessagesFromMailbox(ctx, mboxID, internalIDs(plain))
		require.NoError(t, err)
		requireMailboxStatus(t, ctx, tx, mboxID, 5, 0, 5, 10)
	})
}

// The flag is matched case-insensitively like the snapshot does, and a message that has the flag more than once is only
// counted once.
func TestMailboxStatus_SeenFlagCase(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		mboxID := createTestMailbox(t, ctx, tx, "mbox")

		var all []db.MessageIDPair

		for _, flag := range []string{`\Seen`, `\seen`, `\SEEN`, `\sEeN`, `\Seenx`, `\See`, `Seen`, `\Unseen`} {
			pairs := createTestMessages(t, ctx, tx, 1, flag)
			all = append(all, pairs...)
		}

		_, err := tx.AddMessagesToMailbox(ctx, mboxID, all)
		require.NoError(t, err)

		requireMailboxStatus(t, ctx, tx, mboxID, 8, 8, 4, 9)

		// Several spellings of the flag on a single message.
		_, _, err = tx.AddFlagToMessages(ctx, internalIDs(all[:1]), `\SEEN`)
		require.NoError(t, err)
		_, _, err = tx.AddFlagToMessages(ctx, internalIDs(all[4:5]), `\seen`)
		require.NoError(t, err)

		requireMailboxStatus(t, ctx, tx, mboxID, 8, 8, 3, 9)
	})
}

func TestMailboxStatus_MessageInSeveralMailboxes(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	writeTx(t, client, func(ctx context.Context, tx db.Transaction) {
		first := createTestMailbox(t, ctx, tx, "first")
		second := createTestMailbox(t, ctx, tx, "second")
		third := createTestMailbox(t, ctx, tx, "third")

		shared := createTestMessages(t, ctx, tx, 2)
		onlyFirst := createTestMessages(t, ctx, tx, 1, imap.FlagSeen)
		onlySecond := createTestMessages(t, ctx, tx, 3)

		_, err := tx.AddMessagesToMailbox(ctx, first, append(append([]db.MessageIDPair{}, shared...), onlyFirst...))
		require.NoError(t, err)

		_, err = tx.AddMessagesToMailbox(ctx, second, append(append([]db.MessageIDPair{}, shared...), onlySecond...))
		require.NoError(t, err)

		requireMailboxStatus(t, ctx, tx, first, 3, 3, 2, 4)
		requireMailboxStatus(t, ctx, tx, second, 5, 5, 5, 6)
		requireMailboxStatus(t, ctx, tx, third, 0, 0, 0, 1)

		// Flags belong to the message, the recent and deleted state to the mailbox.
		_, _, err = tx.AddFlagToMessages(ctx, internalIDs(shared[:1]), imap.FlagSeen)
		require.NoError(t, err)

		require.NoError(t, tx.ClearRecentFlagsInMailbox(ctx, first))

		requireMailboxStatus(t, ctx, tx, first, 3, 0, 1, 4)
		requireMailboxStatus(t, ctx, tx, second, 5, 5, 4, 6)
	})
}
