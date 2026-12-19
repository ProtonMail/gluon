package tests

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/unleash"
	"github.com/stretchr/testify/require"
)

var (
	highestModSeqRegexp = regexp.MustCompile(`HIGHESTMODSEQ (\d+)`)
	modSeqRegexp        = regexp.MustCompile(`MODSEQ \((\d+)\)`)
	searchModSeqRegexp  = regexp.MustCompile(`\(MODSEQ (\d+)\)`)
)

// readUntilTag reads lines until the tagged response and returns the untagged lines and the tagged line.
func (s *testConnection) readUntilTag(tag string) ([]string, string) {
	var untagged []string

	for {
		line := strings.TrimSuffix(string(s.read()), "\r\n")

		if strings.HasPrefix(line, tag+" ") {
			return untagged, line
		}

		untagged = append(untagged, line)
	}
}

// findModSeq returns the first number the regexp captures in one of the lines.
func findModSeq(tb testing.TB, re *regexp.Regexp, lines []string) uint64 {
	tb.Helper()

	for _, line := range lines {
		if match := re.FindStringSubmatch(line); match != nil {
			value, err := strconv.ParseUint(match[1], 10, 64)
			require.NoError(tb, err)

			return value
		}
	}

	require.Failf(tb, "no mod-sequence found", "%v in %q", re, lines)

	return 0
}

// doSelectCondStore selects the mailbox with the CONDSTORE parameter and returns its HIGHESTMODSEQ.
func (s *testConnection) doSelectCondStore(mailbox string) uint64 {
	s.tb.Helper()

	var modSeq uint64

	withTag(func(tag string) {
		s.Cf("%v SELECT %v (CONDSTORE)", tag, mailbox)

		untagged, tagged := s.readUntilTag(tag)
		require.Contains(s.tb, tagged, "OK")

		modSeq = findModSeq(s.tb, highestModSeqRegexp, untagged)
	})

	return modSeq
}

// doStatusHighestModSeq returns the HIGHESTMODSEQ reported by STATUS for the mailbox.
func (s *testConnection) doStatusHighestModSeq(mailbox string) uint64 {
	s.tb.Helper()

	var modSeq uint64

	withTag(func(tag string) {
		s.Cf("%v STATUS %v (HIGHESTMODSEQ)", tag, mailbox)

		untagged, tagged := s.readUntilTag(tag)
		require.Contains(s.tb, tagged, "OK")

		modSeq = findModSeq(s.tb, highestModSeqRegexp, untagged)
	})

	return modSeq
}

// doCommand sends the command and returns the untagged responses, requiring a tagged OK.
func (s *testConnection) doCommand(command string) []string {
	s.tb.Helper()

	var untagged []string

	withTag(func(tag string) {
		s.Cf("%v %v", tag, command)

		var tagged string

		untagged, tagged = s.readUntilTag(tag)
		require.Contains(s.tb, tagged, tag+" OK", "command %q", command)
	})

	return untagged
}

// doNoopUntilUpdate repeats NOOP until the server reports something, which is how updates that were injected on the
// remote side become visible. It returns the untagged responses of the last NOOP.
func (s *testConnection) doNoopUntilUpdate() []string {
	s.tb.Helper()

	var untagged []string

	require.Eventually(s.tb, func() bool {
		untagged = s.doCommand("NOOP")

		return len(untagged) > 0
	}, 5*time.Second, 10*time.Millisecond)

	return untagged
}

func newCondStoreTestLiteral(to string) string {
	return buildRFC5322TestLiteral("To: " + to)
}

func TestCondStoreCapabilities(t *testing.T) {
	runOneToOneTest(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		// Neither CONDSTORE nor ENABLE can be used before authentication.
		c.C("A001 CAPABILITY")
		c.S(`* CAPABILITY AUTH=PLAIN ID IDLE IMAP4rev1 STARTTLS`)
		c.OK("A001")

		c.C("A002 ENABLE CONDSTORE")
		c.NO("A002")

		c.C("A003 LOGIN user pass").OK("A003")

		c.C("A004 CAPABILITY")
		c.S(`* CAPABILITY AUTH=PLAIN CONDSTORE ENABLE ID IDLE IMAP4rev1 MOVE STARTTLS UIDPLUS UNSELECT`)
		c.OK("A004")
	})
}

func TestCondStoreKillSwitch(t *testing.T) {
	flags := map[string]bool{unleash.CapabilityKillSwitchMap["CONDSTORE"]: true}
	options := defaultServerOptions(t, withFeatureFlagProvider(unleash.NewMockFeatureFlagValueProvider(flags)))

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		c.C("A001 CAPABILITY")
		c.S(`* CAPABILITY AUTH=PLAIN ID IDLE IMAP4rev1 MOVE STARTTLS UIDPLUS UNSELECT`)
		c.OK("A001")

		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		// All commands that enable CONDSTORE are rejected.
		c.C("A002 ENABLE CONDSTORE").BAD("A002")
		c.C("A003 SELECT INBOX (CONDSTORE)").BAD("A003")
		c.C("A004 STATUS INBOX (HIGHESTMODSEQ)").BAD("A004")

		// The mailbox can still be selected the regular way.
		c.C("A005 SELECT INBOX").OK("A005")

		c.C("A006 FETCH 1 (MODSEQ)").BAD("A006")
		c.C("A007 FETCH 1 (FLAGS) (CHANGEDSINCE 1)").BAD("A007")
		c.C("A008 SEARCH MODSEQ 1").BAD("A008")
		c.C("A009 STORE 1 (UNCHANGEDSINCE 1) +FLAGS (\\Seen)").BAD("A009")

		// No CLOSED response code is sent without CONDSTORE.
		c.C("A010 SELECT INBOX")

		untagged, tagged := c.readUntilTag("A010")
		require.Contains(t, tagged, "OK")
		require.NotContains(t, strings.Join(untagged, "\n"), "CLOSED")
	})
}

func TestEnable(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.C("A001 ENABLE CONDSTORE")
		c.S("* ENABLED CONDSTORE")
		c.OK("A001")

		// Only what a command enables is listed.
		c.C("A002 ENABLE CONDSTORE")
		c.S("* ENABLED")
		c.OK("A002")
	})

	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		// Unknown capabilities are ignored, duplicates are listed once, names are case-insensitive.
		c.C("A001 ENABLE Foo condstore CONDSTORE Bar")
		c.S("* ENABLED CONDSTORE")
		c.OK("A001")

		c.C("A002 ENABLE")
		c.BAD("A002")
	})

	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		// QRESYNC is not available yet, so it is ignored like any unknown capability.
		c.C("A001 ENABLE QRESYNC")
		c.S("* ENABLED")
		c.OK("A001")
	})
}

func TestEnableWithSelectedMailbox(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")
		c.C("A001 SELECT INBOX").OK("A001")

		c.C("A002 ENABLE CONDSTORE")

		untagged, tagged := c.readUntilTag("A002")
		require.Contains(t, tagged, "OK")
		require.Len(t, untagged, 2)
		require.Regexp(t, `^\* OK \[HIGHESTMODSEQ \d+\]`, untagged[0])
		require.Equal(t, "* ENABLED CONDSTORE", untagged[1])

		// Enabling again does not report anything.
		untagged = c.doCommand("ENABLE CONDSTORE")
		require.Equal(t, []string{"* ENABLED"}, untagged)
	})
}

func TestCondStoreSelect(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		// Without CONDSTORE the HIGHESTMODSEQ is not reported.
		untagged := c.doCommand("SELECT INBOX")
		require.NotContains(t, strings.Join(untagged, "\n"), "HIGHESTMODSEQ")
		require.NotContains(t, strings.Join(untagged, "\n"), "CLOSED")

		// The select parameter enables CONDSTORE and reports the highest mod-sequence.
		c.C("A001 SELECT INBOX (CONDSTORE)")

		untagged, tagged := c.readUntilTag("A001")
		require.Contains(t, tagged, "[READ-WRITE]")
		require.Equal(t, "* OK [CLOSED] Previous mailbox closed", untagged[0])
		require.GreaterOrEqual(t, findModSeq(t, highestModSeqRegexp, untagged), uint64(1))

		// Once enabled, every selection reports it.
		untagged = c.doCommand("EXAMINE INBOX")
		require.Equal(t, "* OK [CLOSED] Previous mailbox closed", untagged[0])
		require.GreaterOrEqual(t, findModSeq(t, highestModSeqRegexp, untagged), uint64(1))
	})

	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		c.C("A001 EXAMINE INBOX (CONDSTORE)")

		untagged, tagged := c.readUntilTag("A001")
		require.Contains(t, tagged, "[READ-ONLY]")
		require.NotContains(t, strings.Join(untagged, "\n"), "CLOSED")
		require.GreaterOrEqual(t, findModSeq(t, highestModSeqRegexp, untagged), uint64(1))
	})

	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		c.doCommand("ENABLE CONDSTORE")

		untagged := c.doCommand("EXAMINE INBOX")
		require.GreaterOrEqual(t, findModSeq(t, highestModSeqRegexp, untagged), uint64(1))

		// The QRESYNC select parameter is not supported yet.
		c.C("A001 SELECT INBOX (QRESYNC (1 1))").BAD("A001")
	})
}

func TestCondStoreHighestModSeqDoesNotDecrease(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")

		first := c.doSelectCondStore("INBOX")

		c.doCommand(`STORE 1 +FLAGS (\Flagged)`)

		second := c.doSelectCondStore("INBOX")
		require.Greater(t, second, first)

		require.Equal(t, second, c.doStatusHighestModSeq("INBOX"))
	})
}

func TestCondStoreHighestModSeqRisesWithLocalChanges(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		c.C("A001 CREATE other").OK("A001")

		for i := 1; i <= 3; i++ {
			c.doAppend("INBOX", newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")).expect("OK")
		}

		inbox := c.doSelectCondStore("INBOX")
		other := c.doStatusHighestModSeq("other")

		require.Equal(t, inbox, c.doStatusHighestModSeq("INBOX"))

		check := func(command string, wantInbox, wantOther bool) {
			t.Helper()

			c.doCommand(command)
			s.flush("user")
			c.doCommand("NOOP")

			newInbox := c.doStatusHighestModSeq("INBOX")
			newOther := c.doStatusHighestModSeq("other")

			if wantInbox {
				require.Greater(t, newInbox, inbox, command)
			} else {
				require.Equal(t, inbox, newInbox, command)
			}

			if wantOther {
				require.Greater(t, newOther, other, command)
			} else {
				require.Equal(t, other, newOther, command)
			}

			inbox, other = newInbox, newOther
		}

		check(`STORE 1 +FLAGS (\Flagged)`, true, false)
		check(`STORE 1 -FLAGS (\Flagged)`, true, false)
		check(`STORE 1 FLAGS (\Flagged)`, true, false)
		check(`STORE 2 +FLAGS (\Deleted)`, true, false)

		// Nothing changes if the flag is already set or not present.
		check(`STORE 2 +FLAGS (\Deleted)`, false, false)
		check(`STORE 3 -FLAGS (\Flagged)`, false, false)

		check(`STORE 2 -FLAGS (\Deleted)`, true, false)
		check(`STORE 2 +FLAGS (\Deleted)`, true, false)
		check(`EXPUNGE`, true, false)

		// The remaining messages are 1 and 2.
		check(`COPY 1 other`, false, true)
		check(`MOVE 1 other`, true, true)
		check(`UID STORE 3 +FLAGS (\Seen)`, true, false)
		check(`UID STORE 3 +FLAGS (\Seen)`, false, false)

		c.doAppend("INBOX", newCondStoreTestLiteral("4@pm.me")).expect("OK")
		s.flush("user")
		c.doCommand("NOOP")

		require.Greater(t, c.doStatusHighestModSeq("INBOX"), inbox)
		require.Equal(t, other, c.doStatusHighestModSeq("other"))
	})
}

func TestCondStoreHighestModSeqRisesWithRemoteChanges(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		otherID := s.mailboxCreated("user", []string{"other"})

		messageID := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())

		mbox := c.doSelectCondStore("mbox")
		other := c.doStatusHighestModSeq("other")

		check := func(name string, change func(), wantMbox, wantOther bool) {
			t.Helper()

			change()

			var newMbox, newOther uint64

			if wantMbox {
				// The change arrives asynchronously, wait until the session has seen it.
				require.Eventually(t, func() bool {
					c.doCommand("NOOP")

					newMbox = c.doStatusHighestModSeq("mbox")

					return newMbox > mbox
				}, 5*time.Second, 10*time.Millisecond, name)
			} else {
				c.doCommand("NOOP")

				newMbox = c.doStatusHighestModSeq("mbox")
			}

			newOther = c.doStatusHighestModSeq("other")

			if wantMbox {
				require.Greater(t, newMbox, mbox, name)
			} else {
				require.Equal(t, mbox, newMbox, name)
			}

			if wantOther {
				require.Greater(t, newOther, other, name)
			} else {
				require.Equal(t, other, newOther, name)
			}

			mbox, other = newMbox, newOther
		}

		check("seen", func() { s.messageSeen("user", messageID, true) }, true, false)
		check("seen again", func() { s.messageSeen("user", messageID, true) }, false, false)
		check("unseen", func() { s.messageSeen("user", messageID, false) }, true, false)
		check("flagged", func() { s.messageFlagged("user", messageID, true) }, true, false)
		check("unflagged", func() { s.messageFlagged("user", messageID, false) }, true, false)

		check("added to other", func() { s.messageAdded("user", messageID, otherID) }, false, true)
		check("flagged in both", func() { s.messageFlagged("user", messageID, true) }, true, true)
		check("removed from other", func() { s.messageRemoved("user", messageID, otherID) }, false, true)

		// Changes of messages which are not part of the mailbox do not matter.
		secondID := s.messageCreated("user", otherID, []byte(newCondStoreTestLiteral("2@pm.me")), time.Now())

		check("created in other", func() {}, false, true)
		check("seen in other", func() { s.messageSeen("user", secondID, true) }, false, true)

		check("added", func() { s.messageAdded("user", secondID, mboxID) }, true, false)
		check("removed", func() { s.messageRemoved("user", secondID, mboxID) }, true, false)
	})
}

func TestCondStoreDeletedFlagIsPerMailbox(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		boxA := s.mailboxCreated("user", []string{"A"})
		boxB := s.mailboxCreated("user", []string{"B"})

		s.messageCreatedWithMailboxes("user", []imap.MailboxID{boxA, boxB}, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())

		modSeqA := c[1].doSelectCondStore("A")
		modSeqB := c[2].doSelectCondStore("B")

		// \Deleted only belongs to the mailbox it was set in.
		c[1].doCommand(`STORE 1 +FLAGS (\Deleted)`)
		c[2].doCommand("NOOP")

		require.Greater(t, c[1].doStatusHighestModSeq("A"), modSeqA)
		require.Equal(t, modSeqB, c[2].doStatusHighestModSeq("B"))

		modSeqA = c[1].doStatusHighestModSeq("A")

		// Other flags are shared by all mailboxes.
		c[1].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		untagged := c[2].doNoopUntilUpdate()
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent\) UID 1 MODSEQ \(\d+\)\)$`, untagged[0])

		require.Greater(t, c[1].doStatusHighestModSeq("A"), modSeqA)
		require.Equal(t, findModSeq(t, modSeqRegexp, untagged), c[2].doStatusHighestModSeq("B"))
		require.Greater(t, c[2].doStatusHighestModSeq("B"), modSeqB)
	})
}

func TestCondStoreFetchChangedSince(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		boxA := s.mailboxCreated("user", []string{"A"})
		boxB := s.mailboxCreated("user", []string{"B"})

		messageIDs := make([]imap.MessageID, 4)

		for i := range messageIDs {
			messageIDs[i] = s.messageCreatedWithMailboxes(
				"user",
				[]imap.MailboxID{boxA, boxB},
				[]byte(newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")),
				time.Now(),
			)
		}

		start := c[1].doSelectCondStore("A")
		startStr := strconv.FormatUint(start, 10)

		startB := c[2].doSelectCondStore("B")
		startBStr := strconv.FormatUint(startB, 10)

		// Nothing changed.
		require.Empty(t, c[1].doCommand("UID FETCH 1:* (FLAGS) (CHANGEDSINCE "+startStr+")"))

		// A local change shows up with the new mod-sequence.
		c[1].doCommand(`STORE 2 +FLAGS (\Flagged)`)

		untagged := c[1].doCommand("UID FETCH 1:* (FLAGS) (CHANGEDSINCE " + startStr + ")")
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 2 FETCH \(FLAGS \(\\Flagged \\Recent\) MODSEQ \(\d+\) UID 2\)$`, untagged[0])

		afterStore := findModSeq(t, modSeqRegexp, untagged)
		require.Greater(t, afterStore, start)

		// A remote change as well.
		s.messageSeen("user", messageIDs[2], true)

		untagged = c[1].doNoopUntilUpdate()
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 3 FETCH \(FLAGS \(\\Recent \\Seen\) UID 3 MODSEQ \(\d+\)\)$`, untagged[0])

		untagged = c[1].doCommand("UID FETCH 1:* (UID) (CHANGEDSINCE " + strconv.FormatUint(afterStore, 10) + ")")
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 3 FETCH \(UID 3 MODSEQ \(\d+\)\)$`, untagged[0])

		// Both are returned when asking from the start, with a sequence number FETCH as well.
		untagged = c[1].doCommand("FETCH 1:* (FLAGS) (CHANGEDSINCE " + startStr + ")")
		require.Len(t, untagged, 2)
		require.Regexp(t, `^\* 2 FETCH \(FLAGS \(\\Flagged \\Recent\) MODSEQ \(\d+\) UID 2\)$`, untagged[0])
		require.Regexp(t, `^\* 3 FETCH \(FLAGS \(\\Recent \\Seen\) MODSEQ \(\d+\) UID 3\)$`, untagged[1])

		// The changes are visible in the other mailbox the message lives in.
		// The updates arrive asynchronously, so they may be split over several NOOP commands.
		var pending []string

		require.Eventually(t, func() bool {
			pending = append(pending, c[2].doCommand("NOOP")...)

			return len(pending) >= 2
		}, 5*time.Second, 10*time.Millisecond)

		require.Len(t, pending, 2)

		untagged = c[2].doCommand("UID FETCH 1:* (FLAGS) (CHANGEDSINCE " + startBStr + ")")
		require.Len(t, untagged, 2)
		require.Regexp(t, `^\* 2 FETCH \(FLAGS \(\\Flagged \\Recent\) MODSEQ \(\d+\) UID 2\)$`, untagged[0])
		require.Regexp(t, `^\* 3 FETCH \(FLAGS \(\\Recent \\Seen\) MODSEQ \(\d+\) UID 3\)$`, untagged[1])

		// A change in the other mailbox is seen by the first one.
		c[2].doCommand(`UID STORE 1 +FLAGS (\Flagged)`)

		untagged = c[1].doNoopUntilUpdate()
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent\) UID 1 MODSEQ \(\d+\)\)$`, untagged[0])

		untagged = c[1].doCommand("UID FETCH 1:* (UID) (CHANGEDSINCE " + strconv.FormatUint(afterStore, 10) + ")")
		require.Len(t, untagged, 2)
	})
}

func TestCondStoreFetchModSeq(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")
		c.doAppend("INBOX", newCondStoreTestLiteral("2@pm.me")).expect("OK")

		c.C("A001 SELECT INBOX").OK("A001")

		// Fetching the mod-sequence enables CONDSTORE and reports the highest one first.
		c.C("A002 FETCH 1:2 (MODSEQ)")

		untagged, tagged := c.readUntilTag("A002")
		require.Contains(t, tagged, "OK")
		require.Len(t, untagged, 3)
		require.Regexp(t, `^\* OK \[HIGHESTMODSEQ \d+\]`, untagged[0])
		require.Regexp(t, `^\* 1 FETCH \(MODSEQ \(\d+\) UID 1\)$`, untagged[1])
		require.Regexp(t, `^\* 2 FETCH \(MODSEQ \(\d+\) UID 2\)$`, untagged[2])

		first := findModSeq(t, modSeqRegexp, untagged[1:2])
		second := findModSeq(t, modSeqRegexp, untagged[2:3])
		require.Less(t, first, second)

		// Every FETCH response contains the UID now.
		untagged = c.doCommand("FETCH 1 (FLAGS)")
		require.Equal(t, []string{`* 1 FETCH (FLAGS (\Recent) UID 1)`}, untagged)

		untagged = c.doCommand("FETCH 1 (UID FLAGS)")
		require.Equal(t, []string{`* 1 FETCH (UID 1 FLAGS (\Recent))`}, untagged)

		untagged = c.doCommand("UID FETCH 2 (FLAGS)")
		require.Equal(t, []string{`* 2 FETCH (FLAGS (\Recent) UID 2)`}, untagged)

		untagged = c.doCommand("FETCH 1 (BODY.PEEK[HEADER.FIELDS (TO)])")
		require.Len(t, untagged, 1)
		require.Contains(t, untagged[0], " UID 1")
	})
}

func TestCondStoreUnsolicitedFetch(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		messageID := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())

		start := c[1].doSelectCondStore("mbox")

		c[2].C("B001 SELECT mbox").OK("B001")

		// The other session does not use CONDSTORE and keeps seeing the old responses.
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		untagged := c[1].doNoopUntilUpdate()
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent\) UID 1 MODSEQ \(\d+\)\)$`, untagged[0])
		require.Greater(t, findModSeq(t, modSeqRegexp, untagged), start)

		// Remote changes as well.
		s.messageSeen("user", messageID, true)

		untagged = c[1].doNoopUntilUpdate()
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent \\Seen\) UID 1 MODSEQ \(\d+\)\)$`, untagged[0])

		untagged = c[2].doNoopUntilUpdate()
		require.Equal(t, []string{`* 1 FETCH (FLAGS (\Flagged \Seen))`}, untagged)
	})
}

func TestCondStoreUnsolicitedFetchDuringIdle(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t, withIdleBulkTime(0)), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		messageID := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())

		c[1].doSelectCondStore("mbox")
		c[2].C("B001 SELECT mbox").OK("B001")

		c[1].C("A001 IDLE")
		c[1].S("+ Ready")

		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		c[1].Sx(`^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent\) UID 1 MODSEQ \(\d+\)\)\r\n$`)

		s.messageSeen("user", messageID, true)

		c[1].Sx(`^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent \\Seen\) UID 1 MODSEQ \(\d+\)\)\r\n$`)

		c[1].C("DONE")
		c[1].OK("A001")
	})
}

func TestCondStoreUnchangedSince(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		for i := range 3 {
			s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")), time.Now())
		}

		start := c.doSelectCondStore("mbox")
		startStr := strconv.FormatUint(start, 10)

		// Nothing changed since the highest mod-sequence, so the change is applied.
		untagged := c.doCommand(`STORE 1 (UNCHANGEDSINCE ` + startStr + `) +FLAGS (\Flagged)`)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \(\\Flagged \\Recent\) UID 1 MODSEQ \(\d+\)\)$`, untagged[0])

		changed := findModSeq(t, modSeqRegexp, untagged)
		require.Greater(t, changed, start)

		// Message 1 changed since the mod-sequence, 2 did not.
		c.C(`A001 STORE 1:2 (UNCHANGEDSINCE ` + startStr + `) +FLAGS (\Seen)`)

		untagged, tagged := c.readUntilTag("A001")
		require.Regexp(t, `^A001 OK \[MODIFIED 1\]`, tagged)
		require.Len(t, untagged, 2)
		require.Contains(t, untagged, `* 1 FETCH (UID 1 FLAGS (\Flagged \Recent) MODSEQ (`+strconv.FormatUint(changed, 10)+`))`)

		successful := slices.IndexFunc(untagged, func(line string) bool { return strings.HasPrefix(line, "* 2 FETCH") })
		require.GreaterOrEqual(t, successful, 0)
		require.Regexp(t, `^\* 2 FETCH \(FLAGS \(\\Recent \\Seen\) UID 2 MODSEQ \(\d+\)\)$`, untagged[successful])

		// The conflicting message was not modified.
		untagged = c.doCommand("FETCH 1:2 (FLAGS)")
		require.Equal(t, []string{`* 1 FETCH (FLAGS (\Flagged \Recent) UID 1)`, `* 2 FETCH (FLAGS (\Recent \Seen) UID 2)`}, untagged)

		// UID STORE reports UIDs.
		c.C(`A002 UID STORE 1:3 (UNCHANGEDSINCE ` + startStr + `) -FLAGS (\Seen)`)

		untagged, tagged = c.readUntilTag("A002")
		require.Regexp(t, `^A002 OK \[MODIFIED 1:2\]`, tagged)
		require.Len(t, untagged, 2)

		// An UNCHANGEDSINCE of 0 never succeeds.
		c.C(`A003 STORE 3 (UNCHANGEDSINCE 0) +FLAGS (\Seen)`)

		untagged, tagged = c.readUntilTag("A003")
		require.Regexp(t, `^A003 OK \[MODIFIED 3\]`, tagged)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 3 FETCH \(UID 3 FLAGS \(\\Recent\) MODSEQ \(\d+\)\)$`, untagged[0])
	})
}

func TestCondStoreUnchangedSinceSilent(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		for i := range 2 {
			s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")), time.Now())
		}

		start := c.doSelectCondStore("mbox")
		startStr := strconv.FormatUint(start, 10)

		// The mod-sequence is reported although the flags are not.
		untagged := c.doCommand(`UID STORE 1 (UNCHANGEDSINCE ` + startStr + `) +FLAGS.SILENT (\Flagged)`)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(UID 1 MODSEQ \(\d+\)\)$`, untagged[0])

		// Without UNCHANGEDSINCE as well.
		untagged = c.doCommand(`STORE 2 +FLAGS.SILENT (\Flagged)`)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 2 FETCH \(UID 2 MODSEQ \(\d+\)\)$`, untagged[0])

		// A conflict is reported without flags as well.
		c.C(`A001 UID STORE 1 (UNCHANGEDSINCE ` + startStr + `) +FLAGS.SILENT (\Seen)`)

		untagged, tagged := c.readUntilTag("A001")
		require.Regexp(t, `^A001 OK \[MODIFIED 1\]`, tagged)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* 1 FETCH \(UID 1 MODSEQ \(\d+\)\)$`, untagged[0])
	})
}

func TestStoreSilentWithoutCondStore(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")
		c.C("A001 SELECT INBOX").OK("A001")

		require.Empty(t, c.doCommand(`STORE 1 +FLAGS.SILENT (\Flagged)`))
		require.Equal(t, []string{`* 1 FETCH (FLAGS (\Flagged \Recent))`}, c.doCommand("FETCH 1 (FLAGS)"))
	})
}

func TestCondStoreSearchModSeq(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		for i := range 4 {
			s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")), time.Now())
		}

		start := c.doSelectCondStore("mbox")

		c.doCommand(`STORE 2 +FLAGS (\Flagged)`)
		c.doCommand(`STORE 4 +FLAGS (\Flagged)`)

		next := strconv.FormatUint(start+1, 10)

		untagged := c.doCommand("SEARCH MODSEQ " + next)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* SEARCH 2 4 \(MODSEQ \d+\)$`, untagged[0])

		highest := findModSeq(t, searchModSeqRegexp, untagged)
		require.Equal(t, highest, c.doStatusHighestModSeq("mbox"))

		// The entry name and type are accepted.
		untagged = c.doCommand(`SEARCH MODSEQ "/flags/\\flagged" priv ` + next)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* SEARCH 2 4 \(MODSEQ \d+\)$`, untagged[0])

		// Nested keys and UID searches.
		untagged = c.doCommand("UID SEARCH UID 1:* MODSEQ " + next)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* SEARCH 2 4 \(MODSEQ \d+\)$`, untagged[0])

		untagged = c.doCommand("SEARCH OR MODSEQ " + strconv.FormatUint(highest, 10) + " 1")
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* SEARCH 1 4 \(MODSEQ \d+\)$`, untagged[0])

		untagged = c.doCommand("SEARCH NOT MODSEQ " + next)
		require.Len(t, untagged, 1)
		require.Regexp(t, `^\* SEARCH 1 3 \(MODSEQ \d+\)$`, untagged[0])

		// Without results there is no suffix.
		untagged = c.doCommand("SEARCH MODSEQ " + strconv.FormatUint(highest+100, 10))
		require.Equal(t, []string{"* SEARCH"}, untagged)

		// Searches without MODSEQ do not report it.
		untagged = c.doCommand("SEARCH FLAGGED")
		require.Equal(t, []string{"* SEARCH 2 4"}, untagged)
	})

	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")
		c.C("A001 SELECT INBOX").OK("A001")

		// Searching for mod-sequences enables CONDSTORE.
		c.C("A002 SEARCH MODSEQ 1")

		untagged, tagged := c.readUntilTag("A002")
		require.Contains(t, tagged, "OK")
		require.Len(t, untagged, 2)
		require.Regexp(t, `^\* OK \[HIGHESTMODSEQ \d+\]`, untagged[0])
		require.Regexp(t, `^\* SEARCH 1 \(MODSEQ \d+\)$`, untagged[1])
	})
}

func TestCondStoreImplicitSeen(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())

		start := c.doSelectCondStore("mbox")

		c.C("A001 FETCH 1 (BODY[HEADER.FIELDS (TO)])")

		untagged, tagged := c.readUntilTag("A001")
		require.Contains(t, tagged, "OK")

		// Besides the response to the command, the change of the mod-sequence is reported.
		var unsolicited []string

		for _, line := range untagged {
			if strings.Contains(line, "MODSEQ") {
				unsolicited = append(unsolicited, line)
			}
		}

		require.Len(t, unsolicited, 1)
		require.Regexp(t, `^\* 1 FETCH \(FLAGS \(\\Recent \\Seen\) UID 1 MODSEQ \(\d+\)\)$`, unsolicited[0])
		require.Greater(t, findModSeq(t, modSeqRegexp, unsolicited), start)
	})
}

func TestCondStoreExpungeHoldBack(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		for i := range 3 {
			s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral(strconv.Itoa(i)+"@pm.me")), time.Now())
		}

		c[1].doSelectCondStore("mbox")
		c[2].C("B001 SELECT mbox").OK("B001")

		// The second client expunges message 1 and then changes the flags of the next message.
		c[2].doCommand(`STORE 1 +FLAGS (\Deleted)`)
		c[2].doCommand("EXPUNGE")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		// Give the updates time to reach the first session.
		time.Sleep(200 * time.Millisecond)

		// The pending flag change is not sent before the expunge, as a client could otherwise record a mod-sequence that
		// is higher than the one of the expunge.
		c[1].C("A001 STORE 3 +FLAGS (\\Seen)")

		untagged, tagged := c[1].readUntilTag("A001")
		require.Contains(t, tagged, "OK")

		for _, line := range untagged {
			require.NotContains(t, line, "EXPUNGE")
			require.NotContains(t, line, `\Flagged`)
		}

		// The next command without the restriction receives all of them in order.
		untagged = c[1].doCommand("NOOP")
		require.GreaterOrEqual(t, len(untagged), 2)
		require.Contains(t, untagged, "* 1 EXPUNGE")
	})
}

func TestCondStoreModSeqPersistsBetweenRuns(t *testing.T) {
	options := defaultServerOptions(t, withDataDir(t.TempDir()))

	var first, second uint64

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		c.doAppend("INBOX", newCondStoreTestLiteral("1@pm.me")).expect("OK")
		c.doAppend("INBOX", newCondStoreTestLiteral("2@pm.me")).expect("OK")

		first = c.doSelectCondStore("INBOX")
		require.Equal(t, first, c.doStatusHighestModSeq("INBOX"))
	})

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		require.Equal(t, first, c.doSelectCondStore("INBOX"))

		untagged := c.doCommand("FETCH 2 (MODSEQ)")
		require.LessOrEqual(t, findModSeq(t, modSeqRegexp, untagged), first)

		// New changes continue after the persisted value.
		c.doCommand(`STORE 1 +FLAGS (\Answered)`)

		second = c.doStatusHighestModSeq("INBOX")
		require.Greater(t, second, first)
	})

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		require.GreaterOrEqual(t, c.doSelectCondStore("INBOX"), second)

		untagged := c.doCommand("FETCH 1 (MODSEQ)")
		require.Greater(t, findModSeq(t, modSeqRegexp, untagged), first)
	})
}

// maxModSeqIn returns the highest MODSEQ or HIGHESTMODSEQ value in the lines, the way clients like Horde track their sync
// point.
func maxModSeqIn(tb testing.TB, lines ...string) uint64 {
	tb.Helper()

	var res uint64

	for _, line := range lines {
		for _, re := range []*regexp.Regexp{modSeqRegexp, highestModSeqRegexp} {
			for _, match := range re.FindAllStringSubmatch(line, -1) {
				value, err := strconv.ParseUint(match[1], 10, 64)
				require.NoError(tb, err)

				res = max(res, value)
			}
		}
	}

	return res
}

// A session whose snapshot still holds a message that was removed from the mailbox in the database must not report a
// mod-sequence the database assigned to the message in another mailbox.
func TestCondStoreModSeqOfMessageRemovedFromMailbox(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		x := s.mailboxCreated("user", []string{"x"})
		y := s.mailboxCreated("user", []string{"y"})
		s.messageCreated("user", y, []byte(newCondStoreTestLiteral("0@pm.me")), time.Now())
		m := s.messageCreated("user", x, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())
		s.messageAdded("user", m, y)

		c[1].doSelectCondStore("y")

		// Another session removes the message from y and changes it in x afterwards.
		c[2].C("B1 SELECT y").OK("B1")
		c[2].doCommand(`UID STORE 2 +FLAGS (\Deleted)`)
		c[2].doCommand(`EXPUNGE`)
		c[2].C("B2 SELECT x").OK("B2")
		c[2].doCommand(`STORE 1 +FLAGS (\Flagged)`)

		time.Sleep(200 * time.Millisecond)

		highest := c[3].doSelectCondStore("y")

		for _, command := range []string{"FETCH 1:* (FLAGS)", "STATUS y (HIGHESTMODSEQ)", "NOOP", "STATUS y (HIGHESTMODSEQ)"} {
			require.LessOrEqual(t, maxModSeqIn(t, c[1].doCommand(command)...), highest, command)
		}
	})
}
