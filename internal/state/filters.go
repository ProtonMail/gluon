package state

import (
	"fmt"
	"slices"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
)

type SnapFilter interface {
	Filter(s *State) bool
	String() string
}

type AllStateFilter struct{}

func (*AllStateFilter) Filter(s *State) bool {
	return s.snap != nil
}

func (*AllStateFilter) String() string {
	return "AllStates"
}

func NewAllStateFilter() SnapFilter {
	return &AllStateFilter{}
}

// RemoteMessageStateFilter selects the states that can be affected by a change of a message: the ones that show the
// message and the ones of a mailbox that the database bumped for the change. The message of a state of a bumped mailbox
// can still be unknown to the snapshot, if the EXISTS that announces it has not been handled yet.
type RemoteMessageStateFilter struct {
	MessageID imap.InternalMessageID
	MBoxIDs   map[imap.InternalMailboxID]struct{}
}

func NewRemoteMessageStateFilter(msgID imap.InternalMessageID, bumped db.MailboxMessageIDs) SnapFilter {
	mboxIDs := make(map[imap.InternalMailboxID]struct{}, len(bumped))
	for mboxID := range bumped {
		mboxIDs[mboxID] = struct{}{}
	}

	return &RemoteMessageStateFilter{MessageID: msgID, MBoxIDs: mboxIDs}
}

func (f *RemoteMessageStateFilter) Filter(s *State) bool {
	if s.snap == nil {
		return false
	}

	if _, ok := f.MBoxIDs[s.snap.mboxID.InternalID]; ok {
		return true
	}

	return s.snap.hasMessage(f.MessageID)
}

func (f *RemoteMessageStateFilter) String() string {
	return fmt.Sprintf("message = %v or %v bumped mailboxes", f.MessageID.ShortID(), len(f.MBoxIDs))
}

type MBoxIDStateFilter struct {
	MboxID imap.InternalMailboxID
}

func NewMBoxIDStateFilter(mboxID imap.InternalMailboxID) SnapFilter {
	return &MBoxIDStateFilter{MboxID: mboxID}
}

func (f *MBoxIDStateFilter) String() string {
	return fmt.Sprintf("mbox = %v", f.MboxID.ShortID())
}

func (f *MBoxIDStateFilter) Filter(s *State) bool {
	return s.snap != nil && s.snap.mboxID.InternalID == f.MboxID
}

type MessageIDStateFilter struct {
	MessageID imap.InternalMessageID
}

func NewMessageIDStateFilter(msgID imap.InternalMessageID) SnapFilter {
	return &MessageIDStateFilter{MessageID: msgID}
}

func (f *MessageIDStateFilter) Filter(s *State) bool {
	return s.snap != nil && s.snap.hasMessage(f.MessageID)
}

func (f *MessageIDStateFilter) String() string {
	return fmt.Sprintf("message = %v", f.MessageID.ShortID())
}

type MessageAndMBoxIDStateFilter struct {
	MessageID imap.InternalMessageID
	MBoxID    imap.InternalMailboxID
}

func NewMessageAndMBoxIDStateFilter(msgID imap.InternalMessageID, mboxID imap.InternalMailboxID) SnapFilter {
	return &MessageAndMBoxIDStateFilter{MessageID: msgID, MBoxID: mboxID}
}

func (f *MessageAndMBoxIDStateFilter) Filter(s *State) bool {
	return s.snap != nil && s.snap.mboxID.InternalID == f.MBoxID && s.snap.hasMessage(f.MessageID)
}

func (f *MessageAndMBoxIDStateFilter) String() string {
	return fmt.Sprintf("mbox = %v message = %v", f.MBoxID.ShortID(), f.MessageID.ShortID())
}

type AnyMessageIDStateFilter struct {
	MessageIDs []imap.InternalMessageID
}

func (f *AnyMessageIDStateFilter) Filter(s *State) bool {
	if s.snap == nil {
		return false
	}

	return slices.ContainsFunc(f.MessageIDs, s.snap.hasMessage)
}
