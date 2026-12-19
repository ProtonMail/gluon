package tests

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/db"
	"github.com/stretchr/testify/require"
)

// The FETCH responses to a conditional STORE that was rejected report what the session knows, not the state of the
// database, and the client does not skip the changes that are still held back when it resynchronizes later.
func TestCondStoreRejectionReportsSnapshotState(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		c[1].doEnableQResync()
		old := c[1].doSelectState("mbox")

		c[2].doCommand("SELECT mbox")
		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		c[1].C(fmt.Sprintf(`A001 STORE 1 (UNCHANGEDSINCE %v) +FLAGS (\Seen)`, old.modSeq))
		untagged, tagged := c[1].readUntilTag("A001")

		require.Contains(t, tagged, "[MODIFIED 1]")
		require.Empty(t, filterLines(untagged, "VANISHED"), "the expunge is held back")

		// The flags and the mod-sequence belong together, and neither is ahead of what the client was told.
		rejection := filterLines(untagged, "* 1 FETCH")
		require.Len(t, rejection, 1)
		require.NotContains(t, rejection[0], `\Flagged`)
		require.LessOrEqual(t, findModSeq(t, modSeqRegexp, rejection), old.modSeq)

		recorded := maxModSeqIn(t, append(untagged, tagged)...)

		c[1].C("A002 LOGOUT")
		c[1].Sx(`\* BYE.*`)
		c[1].OK("A002")

		// Nothing is lost when resynchronizing from the highest mod-sequence the client recorded.
		c[3].doEnableQResync()

		resync := c[3].doCommand("SELECT mbox " + qresyncState{uidValidity: old.uidValidity, modSeq: recorded}.params("1:3"))
		require.NotEmpty(t, filterLines(resync, "VANISHED (EARLIER) 3"), "%q", resync)
		require.NotEmpty(t, filterLines(resync, `\Flagged`), "%q", resync)
	})
}

// A message the conditional STORE passed but did not modify is reported with its mod-sequence (RFC 7162 section 3.1.3).
func TestCondStoreUnchangedSinceUnmodifiedMessageIsReported(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		newQResyncMailbox(s, 1)

		c.doSelectCondStore("mbox")
		c.doCommand(`STORE 1 +FLAGS (\Flagged)`)

		highest := c.doStatusHighestModSeq("mbox")

		untagged := c.doCommand(fmt.Sprintf(`STORE 1 (UNCHANGEDSINCE %v) +FLAGS (\Flagged)`, highest))
		require.Equal(t, []string{fmt.Sprintf(`* 1 FETCH (UID 1 FLAGS (\Flagged \Recent) MODSEQ (%v))`, highest)}, untagged)

		// Without the flags if the client does not want them.
		untagged = c.doCommand(fmt.Sprintf(`UID STORE 1 (UNCHANGEDSINCE %v) +FLAGS.SILENT (\Flagged)`, highest))
		require.Equal(t, []string{fmt.Sprintf(`* 1 FETCH (UID 1 MODSEQ (%v))`, highest)}, untagged)

		// A message that did change is reported once.
		untagged = c.doCommand(fmt.Sprintf(`STORE 1 (UNCHANGEDSINCE %v) +FLAGS (\Seen)`, highest))
		require.Len(t, untagged, 1)
		require.Contains(t, untagged[0], `\Seen`)
		require.Greater(t, findModSeq(t, modSeqRegexp, untagged), highest)
	})
}

// A mod-sequence without flags is not combined with the flags of an older response for the same message.
func TestCondStoreSilentStoreDoesNotReportStaleFlags(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 1)

		c[1].doSelectCondStore("mbox")
		c[2].doSelectCondStore("mbox")

		flagged := findModSeq(t, modSeqRegexp, c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`))

		c[1].C(`A001 STORE 1 +FLAGS.SILENT (\Seen)`)
		untagged, tagged := c[1].readUntilTag("A001")
		require.Contains(t, tagged, "OK")

		var latest uint64

		for _, line := range untagged {
			modSeq := findModSeq(t, modSeqRegexp, []string{line})

			if modSeq != flagged {
				require.NotContains(t, line, "FLAGS", "stale flags are reported with the mod-sequence %v", modSeq)
			} else {
				require.Contains(t, line, `\Flagged`)
			}

			latest = max(latest, modSeq)
		}

		require.Greater(t, latest, flagged)

		fetched := c[1].doCommand("FETCH 1 (FLAGS MODSEQ)")
		require.Equal(t, latest, findModSeq(t, modSeqRegexp, fetched))
		require.Contains(t, fetched[0], `\Seen`)
		require.Contains(t, fetched[0], `\Flagged`)
	})
}

// Enabling CONDSTORE reports a HIGHESTMODSEQ that does not hide expunges that were held back. If the command may send
// them, they are sent before.
func TestCondStoreEnableDoesNotSkipHeldBackExpunge(t *testing.T) {
	setup := func(c map[int]*testConnection, s *testSession) qresyncState {
		newQResyncMailbox(s, 3)

		c[1].C("A000 SELECT mbox").OK("A000")
		c[2].doCommand("SELECT mbox")

		// Learn the UID validity and the HIGHESTMODSEQ before the changes.
		c[3].doEnableQResync()
		old := c[3].doSelectState("mbox")
		c[3].doCommand("UNSELECT")

		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		// Without CONDSTORE, the flag change is sent, the expunge is held back.
		untagged := c[1].doCommand("FETCH 1 (UID)")
		require.Empty(t, filterLines(untagged, "EXPUNGE"))

		return old
	}

	logoutAndResync := func(c map[int]*testConnection, old qresyncState, untagged []string) []string {
		recorded := maxModSeqIn(t, untagged...)
		require.Greater(t, recorded, old.modSeq)

		c[1].C("A099 LOGOUT")
		c[1].Sx(`\* BYE.*`)
		c[1].OK("A099")

		return c[3].doCommand("SELECT mbox " + qresyncState{uidValidity: old.uidValidity, modSeq: recorded}.params("1:3"))
	}

	t.Run("ENABLE sends the expunge", func(t *testing.T) {
		runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
			old := setup(c, s)

			untagged := c[1].doCommand("ENABLE QRESYNC")
			require.NotEmpty(t, filterLines(untagged, "VANISHED 3"), "%q", untagged)

			require.Empty(t, filterLines(logoutAndResync(c, old, untagged), "VANISHED"))
		})
	})

	t.Run("a command that cannot send the expunge reports less", func(t *testing.T) {
		runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
			old := setup(c, s)

			// SEARCH enables CONDSTORE with the MODSEQ key, and it must not send expunges.
			untagged := c[1].doCommand("SEARCH MODSEQ 999999")
			require.Empty(t, filterLines(untagged, "EXPUNGE"))
			require.Equal(t, uint64(5), findModSeq(t, highestModSeqRegexp, untagged))

			// The expunge is still reported when the client resynchronizes from what it recorded.
			resync := logoutAndResync(c, old, untagged)
			require.NotEmpty(t, filterLines(resync, "VANISHED (EARLIER) 3"), "%q", resync)
		})
	})
}

// UIDs of messages that were added after the snapshot was loaded are not reported as vanished.
func TestQResyncVanishedFallbackIgnoresPendingAppend(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		c[1].doEnableQResync()
		old := c[1].doSelectState("mbox")

		c[2].doCommand("SELECT mbox")
		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")

		// Session 1 learns about the expunge.
		require.Eventually(t, func() bool {
			return len(filterLines(c[1].doCommand("NOOP"), "VANISHED")) > 0
		}, 5*time.Second, 50*time.Millisecond)

		// The record of the expunge is gone, so all UIDs that are not in the mailbox are reported.
		require.NoError(t, s.withUserDB("user", func(client db.Client, ctx context.Context) {
			require.NoError(t, client.Write(ctx, func(ctx context.Context, tx db.Transaction) error {
				return tx.PruneMailboxExpunged(ctx, 0)
			}))
		}))

		// A new message arrives, session 1 has not been told yet.
		c[2].doAppend("mbox", newCondStoreTestLiteral("new@pm.me")).expect("OK")

		c[1].C(fmt.Sprintf("A001 UID FETCH 1:* (FLAGS) (CHANGEDSINCE %v VANISHED)", old.modSeq))
		untagged, tagged := c[1].readUntilTag("A001")
		require.Contains(t, tagged, "OK")

		require.Equal(t, []string{"* VANISHED (EARLIER) 3"}, filterLines(untagged, "VANISHED"))
		require.Contains(t, untagged, "* 3 EXISTS")
	})
}

// A message that is still part of the session's snapshot but was already removed from the mailbox is rejected by a
// conditional STORE instead of being treated as unchanged.
func TestCondStoreUnchangedSinceRejectsRemovedMessage(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		start := c[1].doSelectCondStore("mbox")

		c[2].doCommand("SELECT mbox")
		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")

		// The expunge cannot be sent in the responses to STORE yet.
		c[1].C(fmt.Sprintf(`A001 STORE 3 (UNCHANGEDSINCE %v) +FLAGS (\Seen)`, start+100))

		untagged, tagged := c[1].readUntilTag("A001")
		require.Contains(t, tagged, "[MODIFIED 3]")
		require.Empty(t, filterLines(untagged, `\Seen`), "%q", untagged)

		// The expunge is reported by the next command.
		require.NotEmpty(t, filterLines(c[1].doCommand("NOOP"), "* 3 EXPUNGE"))
	})
}

// A command that enables CONDSTORE implicitly cannot send expunges. The mod-sequences it reports for the messages, of a
// change that was delivered before CONDSTORE was enabled, must stay below the expunge that is held back, like the
// highest mod-sequence. A client that records a higher one skips the expunge when it resynchronizes.
func TestCondStoreImplicitEnableDoesNotReportModSeqAboveHeldExpunge(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		c[1].C("A000 SELECT mbox").OK("A000")
		c[2].doCommand("SELECT mbox")

		c[3].doEnableQResync()
		old := c[3].doSelectState("mbox")
		c[3].doCommand("UNSELECT")

		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		// Without CONDSTORE the flag change is sent, the expunge is held back.
		untagged := c[1].doCommand("FETCH 1 (UID)")
		require.Empty(t, filterLines(untagged, "EXPUNGE"))

		// FETCH with MODSEQ enables CONDSTORE and cannot send the expunge.
		untagged = c[1].doCommand("FETCH 1 (FLAGS MODSEQ)")
		require.Empty(t, filterLines(untagged, "EXPUNGE"))

		require.NotEmpty(t, filterLines(untagged, "MODSEQ"), "%q", untagged)

		recorded := maxModSeqIn(t, untagged...)

		c[1].C("A099 LOGOUT")
		c[1].Sx(`\* BYE.*`)
		c[1].OK("A099")

		resync := c[3].doCommand("SELECT mbox " + qresyncState{uidValidity: old.uidValidity, modSeq: recorded}.params("1:3"))
		require.NotEmpty(t, filterLines(resync, "VANISHED (EARLIER) 3"), "client recorded %v and misses the expunge: %q", recorded, resync)
	})
}

// The same for the mod-sequence that SEARCH reports for the matching messages.
func TestCondStoreSearchDoesNotReportModSeqAboveHeldExpunge(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 3)

		c[1].C("A000 SELECT mbox").OK("A000")
		c[2].doCommand("SELECT mbox")

		c[3].doEnableQResync()
		old := c[3].doSelectState("mbox")
		c[3].doCommand("UNSELECT")

		c[2].doCommand(`STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		// Without CONDSTORE the flag change is sent, the expunge is held back.
		untagged := c[1].doCommand("FETCH 1 (UID)")
		require.Empty(t, filterLines(untagged, "EXPUNGE"))

		// SEARCH with MODSEQ enables CONDSTORE and cannot send the expunge.
		untagged = c[1].doCommand("SEARCH MODSEQ 1")
		require.Empty(t, filterLines(untagged, "EXPUNGE"))
		require.NotEmpty(t, filterLines(untagged, "MODSEQ"), "%q", untagged)

		recorded := max(maxModSeqIn(t, untagged...), findModSeq(t, searchModSeqRegexp, untagged))

		c[1].C("A099 LOGOUT")
		c[1].Sx(`\* BYE.*`)
		c[1].OK("A099")

		resync := c[3].doCommand("SELECT mbox " + qresyncState{uidValidity: old.uidValidity, modSeq: recorded}.params("1:3"))
		require.NotEmpty(t, filterLines(resync, "VANISHED (EARLIER) 3"), "client recorded %v and misses the expunge: %q", recorded, resync)
	})
}
