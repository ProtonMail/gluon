package state

import (
	"context"
	"fmt"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/contexts"
)

func newRemoteFlagModSeqs(modSeq imap.ModSeq, bumped db.MailboxMessageIDs) *flagModSeqs {
	modSeqs := newFlagModSeqs()
	modSeqs.add(modSeq, bumped)

	return modSeqs
}

type RemoteAddMessageFlagsStateUpdate struct {
	SnapFilter
	MessageID imap.InternalMessageID
	flag      string
	modSeqs   *flagModSeqs
}

// NewRemoteAddMessageFlagsStateUpdate creates an update for a flag that was added to the message by the remote. The
// mod-sequence is the one the database assigned to the change in the mailboxes that were bumped, sessions of other
// mailboxes report 0.
func NewRemoteAddMessageFlagsStateUpdate(messageID imap.InternalMessageID, flag string, modSeq imap.ModSeq, bumped db.MailboxMessageIDs) Update {
	return &RemoteAddMessageFlagsStateUpdate{
		SnapFilter: NewRemoteMessageStateFilter(messageID, bumped),
		MessageID:  messageID,
		flag:       flag,
		modSeqs:    newRemoteFlagModSeqs(modSeq, bumped),
	}
}

func (u *RemoteAddMessageFlagsStateUpdate) Apply(ctx context.Context, tx db.Transaction, s *State) error {
	return s.PushResponder(ctx, tx, NewFetch(u.MessageID, imap.NewFlagSet(u.flag), contexts.IsUID(ctx), contexts.IsSilent(ctx), false, FetchFlagOpAdd, u.modSeqs.get(s.snap.mboxID.InternalID, u.MessageID)))
}

func (u *RemoteAddMessageFlagsStateUpdate) String() string {
	return fmt.Sprintf("RemoteAddMessageFlagsStateUpdate message = %v flag = %v", u.MessageID.ShortID(), u.flag)
}

type RemoteRemoveMessageFlagsStateUpdate struct {
	SnapFilter
	MessageID imap.InternalMessageID
	flag      string
	modSeqs   *flagModSeqs
}

// NewRemoteRemoveMessageFlagsStateUpdate creates an update for a flag that was removed from the message by the remote.
// The mod-sequence is the one the database assigned to the change in the mailboxes that were bumped, sessions of other
// mailboxes report 0.
func NewRemoteRemoveMessageFlagsStateUpdate(messageID imap.InternalMessageID, flag string, modSeq imap.ModSeq, bumped db.MailboxMessageIDs) Update {
	return &RemoteRemoveMessageFlagsStateUpdate{
		SnapFilter: NewRemoteMessageStateFilter(messageID, bumped),
		MessageID:  messageID,
		flag:       flag,
		modSeqs:    newRemoteFlagModSeqs(modSeq, bumped),
	}
}

func (u *RemoteRemoveMessageFlagsStateUpdate) Apply(ctx context.Context, tx db.Transaction, s *State) error {
	return s.PushResponder(ctx, tx, NewFetch(u.MessageID, imap.NewFlagSet(u.flag), contexts.IsUID(ctx), contexts.IsSilent(ctx), false, FetchFlagOpRem, u.modSeqs.get(s.snap.mboxID.InternalID, u.MessageID)))
}

func (u *RemoteRemoveMessageFlagsStateUpdate) String() string {
	return fmt.Sprintf("RemoteRemoveMessageFlagsStateUpdate message = %v flag = %v", u.MessageID.ShortID(), u.flag)
}

type RemoteMessageDeletedStateUpdate struct {
	MessageIDStateFilter
	remoteID imap.MessageID //nolint: unused
}
