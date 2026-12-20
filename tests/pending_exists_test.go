package tests

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A flag change that arrives while the EXISTS of the message is still pending in the session must not be dropped.
func TestRemoteFlagChangeWhileExistsPending(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("0@pm.me")), time.Now())

		c[1].doSelectCondStore("mbox")

		// The session does not send any command in between, so the EXISTS is still pending in its responder list
		// when the flag change arrives.
		m := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())
		s.messageSeen("user", m, true)

		s.flush("user")
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("2@pm.me")), time.Now())
		s.flush("user")

		c[1].doCommand("NOOP")
		view1 := c[1].doCommand("UID FETCH 1:* (FLAGS MODSEQ)")

		c[2].doSelectCondStore("mbox")
		view2 := c[2].doCommand("UID FETCH 1:* (FLAGS MODSEQ)")

		require.Len(t, view1, 3)
		require.Contains(t, view1[1], `\Seen`)
		require.Equal(t, findModSeq(t, modSeqRegexp, view2[1:2]), findModSeq(t, modSeqRegexp, view1[1:2]))
	})
}

// A removal that arrives while the EXISTS of the message is still pending in the session must not be dropped.
func TestRemoteRemovalWhileExistsPending(t *testing.T) {
	runManyToOneTestWithAuth(t, defaultServerOptions(t), []int{1, 2}, func(c map[int]*testConnection, s *testSession) {
		mboxID := s.mailboxCreated("user", []string{"mbox"})
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("0@pm.me")), time.Now())

		c[1].doEnableQResync()
		c[1].doSelectCondStore("mbox")

		m := s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("1@pm.me")), time.Now())
		s.messageRemoved("user", m, mboxID)

		s.flush("user")
		s.messageCreated("user", mboxID, []byte(newCondStoreTestLiteral("2@pm.me")), time.Now())
		s.flush("user")

		c[1].doCommand("NOOP")
		view1 := c[1].doCommand("UID FETCH 1:* (FLAGS MODSEQ)")

		c[2].doSelectCondStore("mbox")
		view2 := c[2].doCommand("UID FETCH 1:* (FLAGS MODSEQ)")

		require.Len(t, view1, 2)
		require.Len(t, view2, 2)

		for _, line := range view1 {
			require.NotRegexp(t, `UID 2[ )]`, line)
		}
	})
}
