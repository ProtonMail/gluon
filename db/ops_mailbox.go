package db

import (
	"context"
	"strings"

	"github.com/ProtonMail/gluon/imap"
)

type MailboxNameAndRemoteID struct {
	Name     string
	RemoteID imap.MailboxID
}

type MailboxReadOps interface {
	MailboxExistsWithID(ctx context.Context, mboxID imap.InternalMailboxID) (bool, error)

	MailboxExistsWithRemoteID(ctx context.Context, mboxID imap.MailboxID) (bool, error)

	MailboxExistsWithName(ctx context.Context, name string) (bool, error)

	GetMailboxIDFromRemoteID(ctx context.Context, mboxID imap.MailboxID) (imap.InternalMailboxID, error)

	GetMailboxName(ctx context.Context, mboxID imap.InternalMailboxID) (string, error)

	GetMailboxNameWithRemoteID(ctx context.Context, mboxID imap.MailboxID) (string, error)

	GetMailboxMessageIDPairs(ctx context.Context, mboxID imap.InternalMailboxID) ([]MessageIDPair, error)

	GetAllMailboxesWithAttr(ctx context.Context) ([]*MailboxWithAttr, error)

	GetAllMailboxesAsRemoteIDs(ctx context.Context) ([]imap.MailboxID, error)

	GetMailboxByName(ctx context.Context, name string) (*Mailbox, error)

	GetMailboxByID(ctx context.Context, mboxID imap.InternalMailboxID) (*Mailbox, error)

	GetMailboxByRemoteID(ctx context.Context, mboxID imap.MailboxID) (*Mailbox, error)

	GetMailboxRecentCount(ctx context.Context, mboxID imap.InternalMailboxID) (int, error)

	GetMailboxMessageCount(ctx context.Context, mboxID imap.InternalMailboxID) (int, error)

	// GetMailboxStatus returns the message counts, the next UID and the highest mod-sequence of the mailbox without
	// loading its messages. All values are read from a consistent view of the database.
	GetMailboxStatus(ctx context.Context, mboxID imap.InternalMailboxID) (MailboxStatus, error)

	GetMailboxMessageCountWithRemoteID(ctx context.Context, mboxID imap.MailboxID) (int, error)

	GetMailboxFlags(ctx context.Context, mboxID imap.InternalMailboxID) (imap.FlagSet, error)

	GetMailboxPermanentFlags(ctx context.Context, mboxID imap.InternalMailboxID) (imap.FlagSet, error)

	GetMailboxAttributes(ctx context.Context, mboxID imap.InternalMailboxID) (imap.FlagSet, error)

	GetMailboxUID(ctx context.Context, mboxID imap.InternalMailboxID) (imap.UID, error)

	GetMailboxMessageCountAndUID(ctx context.Context, mboxID imap.InternalMailboxID) (int, imap.UID, error)

	GetMailboxMessageForNewSnapshot(ctx context.Context, mboxID imap.InternalMailboxID) ([]SnapshotMessageResult, error)

	// GetMailboxHighestModSeq returns the highest mod-sequence of the mailbox.
	GetMailboxHighestModSeq(ctx context.Context, mboxID imap.InternalMailboxID) (imap.ModSeq, error)

	// GetMailboxMessagesModSeq returns the current mod-sequence of each of the given messages that is part of the mailbox.
	GetMailboxMessagesModSeq(ctx context.Context, mboxID imap.InternalMailboxID, messageIDs []imap.InternalMessageID) (map[imap.InternalMessageID]imap.ModSeq, error)

	// GetMailboxExpungedUIDsSince returns the sorted UIDs of the messages expunged from the mailbox after the given
	// mod-sequence. The returned flag is false if expunge records newer than the given mod-sequence have been pruned,
	// in which case the list may be incomplete.
	GetMailboxExpungedUIDsSince(ctx context.Context, mboxID imap.InternalMailboxID, since imap.ModSeq) ([]imap.UID, bool, error)

	MailboxTranslateRemoteIDs(ctx context.Context, mboxIDs []imap.MailboxID) ([]imap.InternalMailboxID, error)

	MailboxFilterContains(ctx context.Context, mboxID imap.InternalMailboxID, messageIDs []MessageIDPair) ([]imap.InternalMessageID, error)

	GetMailboxCount(ctx context.Context) (int, error)

	GetAllMailboxesNameAndRemoteID(ctx context.Context) ([]MailboxNameAndRemoteID, error)
}

type MailboxWriteOps interface {
	MailboxReadOps

	CreateMailbox(ctx context.Context,
		mboxID imap.MailboxID,
		name string,
		flags, permFlags, attrs imap.FlagSet,
		uidValidity imap.UID) (*Mailbox, error)

	GetOrCreateMailbox(ctx context.Context,
		mboxID imap.MailboxID,
		name string,
		flags, permFlags, attrs imap.FlagSet,
		uidValidity imap.UID) (*Mailbox, error)

	GetOrCreateMailboxAlt(ctx context.Context,
		mbox imap.Mailbox,
		delimiter string,
		uidValidity imap.UID) (*Mailbox, error)

	RenameMailboxWithRemoteID(ctx context.Context, mboxID imap.MailboxID, name string) error

	DeleteMailboxWithRemoteID(ctx context.Context, mboxID imap.MailboxID) error

	DeleteMailboxWithRemoteIDSilent(ctx context.Context, mboxID imap.MailboxID) error

	AddMessagesToMailbox(ctx context.Context, mboxID imap.InternalMailboxID, messageIDs []MessageIDPair) ([]UIDWithFlags, error)

	// RemoveMessagesFromMailbox removes the messages from the mailbox and records them as expunged. It returns the
	// mod-sequence of the removal or 0 if none of the messages was part of the mailbox.
	RemoveMessagesFromMailbox(ctx context.Context, mboxID imap.InternalMailboxID, messageIDs []imap.InternalMessageID) (imap.ModSeq, error)

	// PruneMailboxExpunged keeps only the newest keepPerMailbox expunge records of each mailbox.
	PruneMailboxExpunged(ctx context.Context, keepPerMailbox int) error

	ClearRecentFlagInMailboxOnMessage(ctx context.Context, mboxID imap.InternalMailboxID, messageID imap.InternalMessageID) error

	ClearRecentFlagsInMailbox(ctx context.Context, mboxID imap.InternalMailboxID) error

	CreateMailboxIfNotExists(ctx context.Context, mbox imap.Mailbox, delimiter string, uidValidity imap.UID) error

	// SetMailboxMessagesDeletedFlag sets the \Deleted flag of the messages in the mailbox. It returns the mod-sequence
	// assigned to the messages for which the flag actually changed, and those messages per mailbox (only the given one).
	SetMailboxMessagesDeletedFlag(
		ctx context.Context,
		mboxID imap.InternalMailboxID,
		messageIDs []imap.InternalMessageID,
		deleted bool,
	) (imap.ModSeq, MailboxMessageIDs, error)

	SetMailboxSubscribed(ctx context.Context, mboxID imap.InternalMailboxID, subscribed bool) error

	UpdateRemoteMailboxID(ctx context.Context, mobxID imap.InternalMailboxID, remoteID imap.MailboxID) error

	SetMailboxUIDValidity(ctx context.Context, mboxID imap.InternalMailboxID, uidValidity imap.UID) error

	AddFlagsToAllMailboxes(ctx context.Context, flags ...string) error

	AddPermFlagsToAllMailboxes(ctx context.Context, flags ...string) error
}

// MailboxStatus holds the values needed to answer a STATUS command for a mailbox.
type MailboxStatus struct {
	// Messages is the number of messages in the mailbox.
	Messages int
	// Recent is the number of messages with the \Recent flag.
	Recent int
	// Unseen is the number of messages without the \Seen flag. The flag is matched case-insensitively.
	Unseen int
	// UIDNext is the UID the next message added to the mailbox will get.
	UIDNext imap.UID
	// HighestModSeq is the highest mod-sequence of the mailbox.
	HighestModSeq imap.ModSeq
}

type SnapshotMessageResult struct {
	InternalID imap.InternalMessageID `json:"uid_message"`
	RemoteID   imap.MessageID         `json:"remote_id"`
	UID        imap.UID               `json:"uid"`
	Recent     bool                   `json:"recent"`
	Deleted    bool                   `json:"deleted"`
	Flags      string                 `json:"flags"`
	ModSeq     imap.ModSeq            `json:"modseq"`
}

func (msg *SnapshotMessageResult) GetFlagSet() imap.FlagSet {
	var flagSet imap.FlagSet

	if len(msg.Flags) > 0 {
		flags := strings.Split(msg.Flags, ",")
		flagSet = imap.NewFlagSetFromSlice(flags)
	} else {
		flagSet = imap.NewFlagSet()
	}

	if msg.Deleted {
		flagSet.AddToSelf(imap.FlagDeleted)
	}

	if msg.Recent {
		flagSet.AddToSelf(imap.FlagRecent)
	}

	return flagSet
}

type UIDWithFlags struct {
	InternalID imap.InternalMessageID `json:"uid_message"`
	RemoteID   imap.MessageID         `json:"remote_id"`
	UID        imap.UID               `json:"uid"`
	Recent     bool                   `json:"recent"`
	Deleted    bool                   `json:"deleted"`
	Flags      string                 `json:"flags"`
	ModSeq     imap.ModSeq            `json:"modseq"`
}

func (u *UIDWithFlags) GetFlagSet() imap.FlagSet {
	var flagSet imap.FlagSet

	if len(u.Flags) > 0 {
		flags := strings.Split(u.Flags, ",")
		flagSet = imap.NewFlagSetFromSlice(flags)
	} else {
		flagSet = imap.NewFlagSet()
	}

	if u.Deleted {
		flagSet.AddToSelf(imap.FlagDeleted)
	}

	if u.Recent {
		flagSet.AddToSelf(imap.FlagRecent)
	}

	return flagSet
}
