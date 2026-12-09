package tests

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/connector"
	"github.com/ProtonMail/gluon/imap"
	"github.com/stretchr/testify/require"
)

// removalRecordingConnector records every RemoveMessagesFromMailbox call.
// Moves out of rejectMovesFrom fail the way. Bridge rejects moves out of All Mail.
type removalRecordingConnector struct {
	*connector.Dummy

	lock            sync.Mutex
	removedFrom     []imap.MailboxID
	rejectMovesFrom imap.MailboxID
}

func (c *removalRecordingConnector) RemoveMessagesFromMailbox(
	ctx context.Context,
	cache connector.IMAPStateWrite,
	ids []imap.MessageID,
	mboxID imap.MailboxID,
) error {
	c.lock.Lock()
	c.removedFrom = append(c.removedFrom, mboxID)
	c.lock.Unlock()

	return c.Dummy.RemoveMessagesFromMailbox(ctx, cache, ids, mboxID)
}

func (c *removalRecordingConnector) MoveMessages(
	ctx context.Context,
	cache connector.IMAPStateWrite,
	ids []imap.MessageID,
	from imap.MailboxID,
	to imap.MailboxID,
) (bool, error) {
	c.lock.Lock()
	reject := from == c.rejectMovesFrom
	c.lock.Unlock()

	if reject {
		return false, connector.ErrOperationNotAllowed
	}

	return c.Dummy.MoveMessages(ctx, cache, ids, from, to)
}

func (c *removalRecordingConnector) rejectMovesOutOf(mboxID imap.MailboxID) {
	c.lock.Lock()
	defer c.lock.Unlock()

	c.rejectMovesFrom = mboxID
}

func (c *removalRecordingConnector) removals() []imap.MailboxID {
	c.lock.Lock()
	defer c.lock.Unlock()

	return append([]imap.MailboxID(nil), c.removedFrom...)
}

type removalRecordingConnectorBuilder struct {
	connector *removalRecordingConnector
}

func (b *removalRecordingConnectorBuilder) New(usernames []string, password []byte, period time.Duration, flags, permFlags, attrs imap.FlagSet) Connector {
	b.connector = &removalRecordingConnector{
		Dummy: connector.NewDummy(usernames, password, period, flags, permFlags, attrs),
	}

	return b.connector
}

// A MOVE the connector rejects must leave the remote untouched.
// The connector's RemoveMessagesFromMailbox is where Bridge unlabels and permanently deletes,
// so it must not run just because the destination holds the message already.
func TestMoveRejectedByConnectorDoesNotRemoveFromDestinationRemotely(t *testing.T) {
	builder := &removalRecordingConnectorBuilder{}

	runOneToOneTestWithAuth(t, defaultServerOptions(t, withConnectorBuilder(builder)), func(c *testConnection, s *testSession) {
		origID := s.mailboxCreated("user", []string{"orig"})
		destID := s.mailboxCreated("user", []string{"dest"})

		messageID := s.messageCreatedFromFile("user", origID, "testdata/text-plain.eml", imap.FlagSeen)
		s.messageAdded("user", messageID, destID)
		s.flush("user")

		builder.connector.rejectMovesOutOf(origID)

		c.C("A001 select orig").OK("A001")
		c.C("A002 move 1 dest").NO("A002")

		require.Empty(t, builder.connector.removals())

		c.C("A003 status orig (messages)").Sxe("MESSAGES 1").OK("A003")
		c.C("A004 status dest (messages)").Sxe("MESSAGES 1").OK("A004")
	})
}

// Replacing a copy already present in the destination is local bookkeeping to hand out a fresh UID.
// It must not reach the connector for MOVE (different and same mailbox) or COPY.
func TestReplacingMessageInDestinationDoesNotRemoveRemotely(t *testing.T) {
	builder := &removalRecordingConnectorBuilder{}

	runOneToOneTestWithAuth(t, defaultServerOptions(t, withConnectorBuilder(builder)), func(c *testConnection, s *testSession) {
		origID := s.mailboxCreated("user", []string{"orig"})
		destID := s.mailboxCreated("user", []string{"dest"})

		messageID := s.messageCreatedFromFile("user", origID, "testdata/text-plain.eml", imap.FlagSeen)
		s.messageAdded("user", messageID, destID)
		s.flush("user")

		c.C("A001 select orig").OK("A001")

		c.C("A002 copy 1 dest").OK("A002")
		c.C("A003 status dest (messages)").Sxe("MESSAGES 1").OK("A003")

		c.C("A004 move 1 dest").OK("A004")
		c.C("A005 status orig (messages)").Sxe("MESSAGES 0").OK("A005")
		c.C("A006 status dest (messages)").Sxe("MESSAGES 1").OK("A006")

		c.C("A007 select dest").OK("A007")
		c.C("A008 move 1 dest").OK("A008")
		c.C("A009 status dest (messages)").Sxe("MESSAGES 1").OK("A009")

		require.Empty(t, builder.connector.removals())
	})
}

// EXPUNGE is the one command that must still reach the connector, exactly once.
func TestExpungeRemovesFromMailboxRemotely(t *testing.T) {
	builder := &removalRecordingConnectorBuilder{}

	runOneToOneTestWithAuth(t, defaultServerOptions(t, withConnectorBuilder(builder)), func(c *testConnection, s *testSession) {
		origID := s.mailboxCreated("user", []string{"orig"})

		s.messageCreatedFromFile("user", origID, "testdata/text-plain.eml", imap.FlagSeen)
		s.flush("user")

		c.C("A001 select orig").OK("A001")
		c.C(`A002 store 1 +FLAGS (\Deleted)`).OK("A002")
		c.C("A003 expunge").OK("A003")

		require.Equal(t, []imap.MailboxID{origID}, builder.connector.removals())
	})
}
