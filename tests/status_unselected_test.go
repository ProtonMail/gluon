package tests

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const statusAllItems = "MESSAGES RECENT UIDNEXT UIDVALIDITY UNSEEN"

var statusUIDValidityRegexp = regexp.MustCompile(`UIDVALIDITY \d+`)

var statusRecentRegexp = regexp.MustCompile(` RECENT \d+`)

// doStatus returns the untagged STATUS response of the mailbox for the given items.
func (s *testConnection) doStatus(mailbox, items string) string {
	s.tb.Helper()

	var status []string

	for _, line := range s.doCommand("STATUS " + mailbox + " (" + items + ")") {
		if strings.HasPrefix(line, "* STATUS ") {
			status = append(status, line)
		}
	}

	require.Len(s.tb, status, 1)

	return status[0]
}

// requireStatus checks the STATUS response of the mailbox. If the mailbox is not selected by the connection, the
// response is answered from the database without loading the messages.
func (s *testConnection) requireStatus(mailbox string, messages, recent, uidNext, unseen int) {
	s.tb.Helper()

	require.Equal(s.tb,
		formatStatus(mailbox, messages, recent, uidNext, unseen),
		statusUIDValidityRegexp.ReplaceAllString(s.doStatus(mailbox, statusAllItems), "UIDVALIDITY 1"),
	)
}

func formatStatus(mailbox string, messages, recent, uidNext, unseen int) string {
	return "* STATUS \"" + mailbox + "\" (MESSAGES " + strconv.Itoa(messages) + " RECENT " + strconv.Itoa(recent) + " UIDNEXT " + strconv.Itoa(uidNext) +
		" UIDVALIDITY 1 UNSEEN " + strconv.Itoa(unseen) + ")"
}

// requireStatusMatchesSnapshot compares the answer for the unselected mailbox with the answer based on the snapshot
// of the mailbox, which is what a connection that has the mailbox selected gets. The recent count is not compared
// because selecting the mailbox resets it.
func requireStatusMatchesSnapshot(t *testing.T, unselected, selecting *testConnection, mailbox string) {
	t.Helper()

	items := statusAllItems + " HIGHESTMODSEQ"

	want := unselected.doStatus(mailbox, items)

	selecting.C(`S001 SELECT ` + mailbox).OK("S001")

	got := selecting.doStatus(mailbox, items)

	require.Equal(t, statusRecentRegexp.ReplaceAllString(want, ""), statusRecentRegexp.ReplaceAllString(got, ""))
}

func TestStatusUnselectedAppend(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, _ *testSession) {
		c[1].C("A001 CREATE mbox").OK("A001")

		c[1].requireStatus("mbox", 0, 0, 1, 0)

		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 1@pm.me"), `\Seen`).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 2@pm.me")).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 3@pm.me"), `\Flagged`).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 4@pm.me"), `\Seen`, `\Flagged`).expect("OK")

		c[1].requireStatus("mbox", 4, 4, 5, 2)

		requireStatusMatchesSnapshot(t, c[1], c[2], "mbox")
	})
}

// The flag is stored as the client sent it, but it is matched case-insensitively.
func TestStatusUnselectedFlagCase(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, _ *testSession) {
		c[1].C("A001 CREATE mbox").OK("A001")

		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 1@pm.me"), `\SEEN`).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 2@pm.me"), `\seen`).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 3@pm.me"), `\sEeN`, `\Flagged`).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 4@pm.me"), `\Seenx`).expect("OK")
		c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 5@pm.me")).expect("OK")

		c[1].requireStatus("mbox", 5, 5, 6, 2)

		requireStatusMatchesSnapshot(t, c[1], c[2], "mbox")
	})
}

func TestStatusUnselectedStoreInOtherSession(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		c[1].C("A001 CREATE mbox").OK("A001")
		c[1].C("A002 CREATE other").OK("A002")

		for i := 0; i < 4; i++ {
			c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 1@pm.me")).expect("OK")
		}

		c[2].C("B001 SELECT mbox").OK("B001")

		c[1].requireStatus("mbox", 4, 0, 5, 4)

		c[2].C(`B002 STORE 1:2 +FLAGS (\Seen)`).OK("B002")
		s.flush("user")

		c[1].requireStatus("mbox", 4, 0, 5, 2)

		// Lower case is stored as is.
		c[2].C(`B003 STORE 3 +FLAGS (\seen)`).OK("B003")
		c[1].requireStatus("mbox", 4, 0, 5, 1)

		c[2].C(`B004 STORE 1:2 -FLAGS (\Seen)`).OK("B004")
		c[1].requireStatus("mbox", 4, 0, 5, 3)

		c[2].C(`B005 STORE 1:4 FLAGS (\Seen \Flagged)`).OK("B005")
		c[1].requireStatus("mbox", 4, 0, 5, 0)

		c[2].C(`B006 STORE 1:4 FLAGS ()`).OK("B006")
		c[1].requireStatus("mbox", 4, 0, 5, 4)

		requireStatusMatchesSnapshot(t, c[1], c[3], "mbox")

		c[1].requireStatus("other", 0, 0, 1, 0)
	})
}

func TestStatusUnselectedRemoteFlagChanges(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		otherID := s.mailboxCreated("user", []string{"other"})

		first := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())
		second := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("2@pm.me")), time.Now(), `\Seen`)
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("3@pm.me")), time.Now())

		c[1].requireStatus("mbox", 3, 3, 4, 2)
		c[1].requireStatus("other", 0, 0, 1, 0)

		s.messageSeen("user", first, true)
		c[1].requireStatus("mbox", 3, 3, 4, 1)

		s.messageSeen("user", second, false)
		c[1].requireStatus("mbox", 3, 3, 4, 2)

		// The flags belong to the message, so every mailbox it is part of is affected.
		s.messageAdded("user", first, otherID)
		c[1].requireStatus("mbox", 3, 3, 4, 2)
		c[1].requireStatus("other", 1, 1, 2, 0)

		s.messageSeen("user", first, false)
		c[1].requireStatus("mbox", 3, 3, 4, 3)
		c[1].requireStatus("other", 1, 1, 2, 1)

		s.messageSeen("user", first, true)
		s.messageSeen("user", second, true)
		c[1].requireStatus("mbox", 3, 3, 4, 1)
		c[1].requireStatus("other", 1, 1, 2, 0)

		s.messageRemoved("user", first, mboxID)
		c[1].requireStatus("mbox", 2, 2, 4, 1)

		s.messageDeleted("user", second)
		c[1].requireStatus("mbox", 1, 1, 4, 1)

		requireStatusMatchesSnapshot(t, c[1], c[2], "mbox")
	})
}

func TestStatusUnselectedRecent(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		s.batchMessageCreated("user", mboxID, 5, func(int) ([]byte, []string) {
			return []byte(newCondStoreTestLiteral("1@pm.me")), nil
		})

		// The mailbox was never selected, all messages are recent.
		c[1].requireStatus("mbox", 5, 5, 6, 5)

		// Selecting the mailbox in another session resets the recent flag, also for the messages of the first session.
		c[2].C("B001 SELECT mbox").OK("B001")
		c[2].doAppend("mbox", buildRFC5322TestLiteral("To: 6@pm.me")).expect("OK")

		c[1].requireStatus("mbox", 6, 0, 7, 6)

		// Messages created remotely after the mailbox was selected are recent until the session is told about them.
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("7@pm.me")), time.Now())

		c[1].requireStatus("mbox", 7, 1, 8, 7)

		c[2].C("B002 CLOSE").OK("B002")
		c[2].C("B003 SELECT mbox").OK("B003")

		c[1].requireStatus("mbox", 7, 0, 8, 7)
	})
}

func TestStatusUnselectedDeleted(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2, 3}, func(c map[int]*testConnection, s *testSession) {
		c[1].C("A001 CREATE mbox").OK("A001")

		for i := 0; i < 4; i++ {
			c[1].doAppend("mbox", buildRFC5322TestLiteral("To: 1@pm.me"), `\Seen`).expect("OK")
		}

		c[2].C("B001 SELECT mbox").OK("B001")
		c[2].C(`B002 STORE 1:2 +FLAGS (\Deleted)`).OK("B002")
		s.flush("user")

		// Deleted messages are still part of the mailbox until they are expunged.
		c[1].requireStatus("mbox", 4, 0, 5, 0)

		requireStatusMatchesSnapshot(t, c[1], c[3], "mbox")

		c[2].C("B003 EXPUNGE").OK("B003")
		s.flush("user")

		c[1].requireStatus("mbox", 2, 0, 5, 0)
	})
}

func TestStatusSelected(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})

		first := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("2@pm.me")), time.Now())

		c[1].C("A001 SELECT mbox").OK("A001")

		// The selected mailbox is answered from the snapshot, which still counts the messages as recent.
		c[1].requireStatus("mbox", 2, 2, 3, 2)

		s.messageSeen("user", first, true)

		c[1].requireStatus("mbox", 2, 2, 3, 1)

		// New messages show up, pending updates are sent before the answer.
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("3@pm.me")), time.Now())

		c[1].requireStatus("mbox", 3, 3, 4, 2)

		// A second session sees the same values for the mailbox that it has not selected.
		c[2].requireStatus("mbox", 3, 0, 4, 2)
	})
}

func TestStatusUnselectedHighestModSeq(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		messageID := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())

		unselected := c[1].doStatusHighestModSeq("mbox")

		s.messageSeen("user", messageID, true)

		changed := c[1].doStatusHighestModSeq("mbox")
		require.Greater(t, changed, unselected)

		c[2].C("B001 SELECT mbox").OK("B001")
		require.Equal(t, changed, c[2].doStatusHighestModSeq("mbox"))

		c[1].C("A001 STATUS missing (MESSAGES)").NO("A001")
	})
}
