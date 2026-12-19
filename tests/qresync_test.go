package tests

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/unleash"
	"github.com/stretchr/testify/require"
)

var uidValidityRegexp = regexp.MustCompile(`UIDVALIDITY (\d+)`)

// qresyncState is what a QRESYNC client remembers about a mailbox.
type qresyncState struct {
	uidValidity uint64
	modSeq      uint64
}

func (q qresyncState) params(knownUIDs string) string {
	if knownUIDs != "" {
		knownUIDs = " " + knownUIDs
	}

	return fmt.Sprintf("(QRESYNC (%v %v%v))", q.uidValidity, q.modSeq, knownUIDs)
}

// doSelectState selects the mailbox and returns what a client has to remember about it.
func (s *testConnection) doSelectState(mailbox string) qresyncState {
	s.tb.Helper()

	untagged := s.doCommand("SELECT " + mailbox)

	return qresyncState{
		uidValidity: findModSeq(s.tb, uidValidityRegexp, untagged),
		modSeq:      findModSeq(s.tb, highestModSeqRegexp, untagged),
	}
}

func (s *testConnection) doEnableQResync() {
	s.tb.Helper()

	require.Equal(s.tb, []string{"* ENABLED QRESYNC"}, s.doCommand("ENABLE QRESYNC"))
}

// filterLines returns the lines that contain the substring.
func filterLines(lines []string, substr string) []string {
	var res []string

	for _, line := range lines {
		if strings.Contains(line, substr) {
			res = append(res, line)
		}
	}

	return res
}

func newQResyncMailbox(s *testSession, count int) (imap.MailboxID, []imap.MessageID) {
	mboxID := s.mailboxCreated("user", []string{"mbox"})

	ids := make([]imap.MessageID, 0, count)

	for i := range count {
		ids = append(ids, s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")), time.Now()))
	}

	return mboxID, ids
}

func TestQResyncKillSwitch(t *testing.T) {
	flags := map[string]bool{unleash.CapabilityKillSwitchMap["QRESYNC"]: true}
	options := defaultServerOptions(t, withFeatureFlagProvider(unleash.NewMockFeatureFlagValueProvider(flags)))

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		c.C("A001 CAPABILITY")
		c.S(`* CAPABILITY AUTH=PLAIN CONDSTORE ENABLE ID IDLE IMAP4rev1 MOVE STARTTLS UIDPLUS UNSELECT`)
		c.OK("A001")

		// QRESYNC is ignored like any unknown capability, CONDSTORE still works.
		c.C("A002 ENABLE QRESYNC")
		c.S("* ENABLED")
		c.OK("A002")

		c.C("A003 SELECT INBOX (QRESYNC (1 1))").BAD("A003")
		c.C("A004 ENABLE QRESYNC CONDSTORE")
		c.S("* ENABLED CONDSTORE")
		c.OK("A004")
	})

	// Turning CONDSTORE off turns QRESYNC off as well.
	flags = map[string]bool{unleash.CapabilityKillSwitchMap["CONDSTORE"]: true}
	options = defaultServerOptions(t, withFeatureFlagProvider(unleash.NewMockFeatureFlagValueProvider(flags)))

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		c.C("A001 CAPABILITY")
		c.S(`* CAPABILITY AUTH=PLAIN ID IDLE IMAP4rev1 MOVE STARTTLS UIDPLUS UNSELECT`)
		c.OK("A001")

		c.C("A002 ENABLE QRESYNC").BAD("A002")
	})
}

func TestEnableQResync(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.C("A001 ENABLE QRESYNC")
		c.S("* ENABLED QRESYNC")
		c.OK("A001")

		c.C("A002 ENABLE qresync")
		c.S("* ENABLED")
		c.OK("A002")

		// CONDSTORE was implied by QRESYNC.
		c.C("A003 ENABLE CONDSTORE")
		c.S("* ENABLED")
		c.OK("A003")

		c.C("A004 SELECT INBOX")

		untagged, tagged := c.readUntilTag("A004")
		require.Contains(t, tagged, "OK")
		require.Regexp(t, `HIGHESTMODSEQ \d+`, strings.Join(untagged, "\n"))
	})

	// Both orders have the same result, CONDSTORE is implied by QRESYNC.
	for _, command := range []string{"ENABLE QRESYNC CONDSTORE", "ENABLE CONDSTORE QRESYNC"} {
		runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
			c.C("A001 " + command)
			c.S("* ENABLED QRESYNC CONDSTORE")
			c.OK("A001")

			c.C("A002 ENABLE QRESYNC CONDSTORE")
			c.S("* ENABLED")
			c.OK("A002")
		})
	}

	// Enabling reports the mod-sequence of a selected mailbox, as for CONDSTORE.
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.C("A001 SELECT INBOX").OK("A001")

		c.C("A002 ENABLE QRESYNC")

		untagged, tagged := c.readUntilTag("A002")
		require.Contains(t, tagged, "OK")
		require.Len(t, untagged, 2)
		require.Regexp(t, `^\* OK \[HIGHESTMODSEQ \d+\]`, untagged[0])
		require.Equal(t, "* ENABLED QRESYNC", untagged[1])
	})
}

func TestQResyncRequiresEnable(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		c.C("A001 SELECT INBOX (QRESYNC (1 1))").BAD("A001")
		c.C("A002 EXAMINE INBOX (QRESYNC (1 1))").BAD("A002")

		c.C("A003 SELECT INBOX").OK("A003")

		c.C("A004 UID FETCH 1:* (FLAGS) (CHANGEDSINCE 1 VANISHED)").BAD("A004")

		c.C("A005 ENABLE QRESYNC")
		c.Sx(`^\* OK \[HIGHESTMODSEQ \d+\]`, `^\* ENABLED QRESYNC\r\n$`)
		c.OK("A005")

		// VANISHED only works with UID FETCH and CHANGEDSINCE.
		c.C("A006 UID FETCH 1:* (FLAGS) (VANISHED)").BAD("A006")
		c.C("A007 FETCH 1:* (FLAGS) (CHANGEDSINCE 1 VANISHED)").BAD("A007")
		c.C("A008 UID FETCH 1:* (FLAGS) (CHANGEDSINCE 1 VANISHED)").OK("A008")
	})
}

func TestQResyncSelect(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		_, ids := newQResyncMailbox(s, 6)
		s.mailboxCreated("user", []string{"other"})

		c[1].doEnableQResync()
		c[2].doEnableQResync()

		old := c[1].doSelectState("mbox")

		c[2].doCommand("SELECT mbox")

		// Flag change.
		c[2].doCommand(`UID STORE 2 +FLAGS (\Flagged)`)

		// Expunge.
		c[2].doCommand(`UID STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("UID EXPUNGE 3")

		// Move.
		c[2].doCommand("UID MOVE 4 other")

		// Remote change.
		s.messageSeen("user", ids[4], true)

		check := func(knownUIDs string, vanished string, fetched ...string) {
			t.Helper()

			untagged := c[1].doCommand("SELECT mbox " + old.params(knownUIDs))

			require.Contains(t, untagged, "* OK [CLOSED] Previous mailbox closed")

			if vanished == "" {
				require.Empty(t, filterLines(untagged, "VANISHED"))
			} else {
				require.Equal(t, []string{"* VANISHED (EARLIER) " + vanished}, filterLines(untagged, "VANISHED"))
			}

			fetches := filterLines(untagged, "FETCH")
			require.Len(t, fetches, len(fetched))

			for i, re := range fetched {
				require.Regexp(t, re, fetches[i])
			}

			// The VANISHED response precedes the FETCH responses.
			if vanished != "" && len(fetched) > 0 {
				require.Less(t, indexOfLine(untagged, "VANISHED"), indexOfLine(untagged, "FETCH"))
			}
		}

		flagged := `^\* 2 FETCH \(UID 2 FLAGS \([^)]*\\Flagged[^)]*\) MODSEQ \(\d+\)\)$`
		seen := `^\* 3 FETCH \(UID 5 FLAGS \([^)]*\\Seen[^)]*\) MODSEQ \(\d+\)\)$`

		check("", "3:4", flagged, seen)
		check("1:6", "3:4", flagged, seen)
		check("1:*", "3:4", flagged, seen)
		check("1,3,5", "3", seen)
		check("4:6", "4", seen)
		check("1:2,6", "", flagged)
		check("6", "")

		// The client is up to date now.
		current := c[1].doSelectState("mbox")
		old = current

		check("", "")

		// A different UID validity is ignored.
		old = qresyncState{uidValidity: current.uidValidity + 1, modSeq: 1}

		untagged := c[1].doCommand("SELECT mbox " + old.params(""))
		require.Empty(t, filterLines(untagged, "VANISHED"))
		require.Empty(t, filterLines(untagged, "FETCH"))
		require.Regexp(t, `HIGHESTMODSEQ \d+`, strings.Join(untagged, "\n"))

		// EXAMINE works the same way.
		old = qresyncState{uidValidity: current.uidValidity, modSeq: 1}

		untagged = c[1].doCommand("EXAMINE mbox " + old.params("3:4"))
		require.Equal(t, []string{"* VANISHED (EARLIER) 3:4"}, filterLines(untagged, "VANISHED"))
	})
}

func indexOfLine(lines []string, substr string) int {
	for i, line := range lines {
		if strings.Contains(line, substr) {
			return i
		}
	}

	return -1
}

func TestQResyncSelectClosesPrevious(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		c.C("A001 EXAMINE INBOX").OK("A001")

		untagged := c.doCommand("SELECT INBOX")
		require.Contains(t, untagged, "* OK [CLOSED] Previous mailbox closed")
		require.Equal(t, "* OK [CLOSED] Previous mailbox closed", untagged[0])
	})
}

func TestQResyncSelectAfterPruning(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		newQResyncMailbox(s, 5)

		c.doEnableQResync()

		old := c.doSelectState("mbox")

		c.doCommand(`STORE 2:3 +FLAGS (\Deleted)`)
		c.doCommand("EXPUNGE")

		require.NoError(t, s.withUserDB("user", func(client db.Client, ctx context.Context) {
			require.NoError(t, client.Write(ctx, func(ctx context.Context, tx db.Transaction) error {
				return tx.PruneMailboxExpunged(ctx, 0)
			}))
		}))

		// The expunged messages are not remembered anymore. Every UID the client knows that is gone is reported.
		untagged := c.doCommand("SELECT mbox " + old.params("1:7"))
		require.Equal(t, []string{"* VANISHED (EARLIER) 2:3"}, filterLines(untagged, "VANISHED"))
		require.Empty(t, filterLines(untagged, "FETCH"))

		untagged = c.doCommand("SELECT mbox " + old.params("2,4"))
		require.Equal(t, []string{"* VANISHED (EARLIER) 2"}, filterLines(untagged, "VANISHED"))

		// Without known UIDs, everything below UIDNEXT is checked.
		untagged = c.doCommand("SELECT mbox " + old.params(""))
		require.Equal(t, []string{"* VANISHED (EARLIER) 2:3"}, filterLines(untagged, "VANISHED"))
	})
}

func TestQResyncRemoteChanges(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		mboxID, ids := newQResyncMailbox(s, 4)
		otherID := s.mailboxCreated("user", []string{"other"})

		// Message 2 is also in the other mailbox.
		s.messageAdded("user", ids[1], otherID)

		c.doEnableQResync()

		old := c.doSelectState("mbox")
		c.doCommand("CLOSE")

		s.messageRemoved("user", ids[1], mboxID)
		s.messageDeleted("user", ids[2])

		untagged := c.doCommand("SELECT mbox " + old.params(""))
		require.Equal(t, []string{"* VANISHED (EARLIER) 2:3"}, filterLines(untagged, "VANISHED"))
		require.Empty(t, filterLines(untagged, "FETCH"))
	})
}

func TestQResyncUIDFetchVanished(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		_, ids := newQResyncMailbox(s, 6)

		c[1].doEnableQResync()
		c[2].doEnableQResync()

		old := c[1].doSelectState("mbox")

		c[2].doCommand("SELECT mbox")
		c[2].doCommand(`UID STORE 2 +FLAGS (\Flagged)`)
		c[2].doCommand(`UID STORE 3 +FLAGS (\Deleted)`)
		c[2].doCommand("UID EXPUNGE 3")

		s.messageSeen("user", ids[4], true)

		// Pending changes of the other session are part of the snapshot of the first one only after a NOOP.
		c[1].doNoopUntilUpdate()

		command := fmt.Sprintf("UID FETCH 1:* (FLAGS) (CHANGEDSINCE %v VANISHED)", old.modSeq)

		untagged := c[1].doCommand(command)
		require.Len(t, untagged, 3)
		require.Equal(t, "* VANISHED (EARLIER) 3", untagged[0])
		require.Regexp(t, `^\* 2 FETCH \(FLAGS \([^)]*\\Flagged[^)]*\) MODSEQ \(\d+\) UID 2\)$`, untagged[1])
		require.Regexp(t, `^\* 4 FETCH \(FLAGS \([^)]*\\Seen[^)]*\) MODSEQ \(\d+\) UID 5\)$`, untagged[2])

		// Horde's form.
		untagged = c[1].doCommand(fmt.Sprintf("UID FETCH 1:* UID (VANISHED CHANGEDSINCE %v)", old.modSeq))
		require.Len(t, untagged, 3)
		require.Equal(t, "* VANISHED (EARLIER) 3", untagged[0])
		require.Regexp(t, `^\* 2 FETCH \(UID 2 MODSEQ \(\d+\)\)$`, untagged[1])

		// Only the UIDs of the set are reported.
		untagged = c[1].doCommand(fmt.Sprintf("UID FETCH 4:* (FLAGS) (CHANGEDSINCE %v VANISHED)", old.modSeq))
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 4 FETCH`, untagged[0])

		// The mod-sequence is part of every UID FETCH response once QRESYNC is enabled.
		untagged = c[1].doCommand("UID FETCH 1 (FLAGS)")
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \([^)]*\) MODSEQ \(\d+\) UID 1\)$`, untagged[0])
	})
}

func TestQResyncExpunge(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		newQResyncMailbox(s, 5)

		c.doEnableQResync()

		start := c.doSelectState("mbox")

		c.doCommand(`STORE 2:3 +FLAGS (\Deleted)`)

		c.C("A001 EXPUNGE")

		untagged, tagged := c.readUntilTag("A001")
		require.Equal(t, []string{"* VANISHED 2:3"}, untagged)
		require.Regexp(t, `^A001 OK \[HIGHESTMODSEQ \d+\]`, tagged)
		require.Greater(t, findModSeq(t, highestModSeqRegexp, []string{tagged}), start.modSeq)

		// Nothing is expunged, so there is nothing new to report.
		c.C("A002 EXPUNGE")

		untagged, tagged = c.readUntilTag("A002")
		require.Empty(t, untagged)
		require.NotContains(t, tagged, "HIGHESTMODSEQ")

		c.doCommand(`UID STORE 5 +FLAGS (\Deleted)`)

		c.C("A003 UID EXPUNGE 5")

		untagged, tagged = c.readUntilTag("A003")
		require.Equal(t, []string{"* VANISHED 5"}, untagged)
		require.Regexp(t, `^A003 OK \[HIGHESTMODSEQ \d+\]`, tagged)

		// The sequence numbers are updated even though the client is not told about them.
		untagged = c.doCommand("FETCH 1:* (UID)")
		require.Equal(t, []string{"* 1 FETCH (UID 1)", "* 2 FETCH (UID 4)"}, untagged)
	})
}

func TestQResyncMove(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		newQResyncMailbox(s, 4)
		s.mailboxCreated("user", []string{"other"})

		c.doEnableQResync()
		c.doSelectState("mbox")

		c.C("A001 UID MOVE 2:3 other")

		untagged, tagged := c.readUntilTag("A001")
		require.Len(t, untagged, 2)
		require.Regexp(t, `^\* OK \[COPYUID \d+ 2:3 1:2\]`, untagged[0])
		require.Equal(t, "* VANISHED 2:3", untagged[1])
		require.Regexp(t, `^A001 OK \[HIGHESTMODSEQ \d+\]`, tagged)

		c.C("A002 MOVE 1 other")

		untagged, tagged = c.readUntilTag("A002")
		require.Len(t, untagged, 2)
		require.Equal(t, "* VANISHED 1", untagged[1])
		require.Regexp(t, `^A002 OK \[HIGHESTMODSEQ \d+\]`, tagged)
	})
}

func TestQResyncUnsolicitedVanished(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 5)

		c[1].doEnableQResync()
		c[1].doSelectState("mbox")
		c[2].doCommand("SELECT mbox")

		// The session that did not enable QRESYNC keeps receiving EXPUNGE.
		c[1].doCommand(`UID STORE 2 +FLAGS (\Deleted)`)
		c[1].doCommand("EXPUNGE")

		untagged := c[2].doNoopUntilUpdate()
		require.Contains(t, untagged, "* 2 EXPUNGE")
		require.Empty(t, filterLines(untagged, "VANISHED"))

		c[2].doCommand(`UID STORE 3:4 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")

		untagged = c[1].doNoopUntilUpdate()
		require.Equal(t, []string{"* VANISHED 3:4"}, filterLines(untagged, "VANISHED"))
		require.Empty(t, filterLines(untagged, "EXPUNGE"))
	})
}

func TestQResyncUnsolicitedVanishedDuringIdle(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t, withIdleBulkTime(0)), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		newQResyncMailbox(s, 4)

		c[1].doEnableQResync()
		c[1].doSelectState("mbox")
		c[2].doCommand("SELECT mbox")

		c[1].C("A001 IDLE")
		c[1].S("+ Ready")

		c[2].doCommand(`UID STORE 2 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")

		c[1].Sx(`^\* 2 FETCH \(FLAGS \(\\Deleted \\Recent\) UID 2 MODSEQ \(\d+\)\)\r\n$`)
		c[1].Sx(`^\* VANISHED 2\r\n$`)

		c[1].C("DONE")
		c[1].OK("A001")
	})
}
