package state

import (
	"context"
	"fmt"
	"strings"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/contexts"
	"github.com/ProtonMail/gluon/internal/ids"
	"github.com/bradenaw/juniper/xslices"
)

type Update interface {
	// Filter returns true when the state can be passed into A.
	Filter(s *State) bool
	// Apply the update to a given state.
	Apply(cxt context.Context, tx db.Transaction, s *State) error

	String() string
}

// barrierUpdate marks a position in the update queue of a state. It does not change anything. The struct is not empty
// on purpose: pointers to distinct zero-size values may be equal, but barriers are told apart by their address.
type barrierUpdate struct {
	_ byte
}

func (*barrierUpdate) Filter(*State) bool {
	return false
}

func (*barrierUpdate) Apply(context.Context, db.Transaction, *State) error {
	return nil
}

func (*barrierUpdate) String() string {
	return "BarrierUpdate"
}

// flagModSeqs collects the mod-sequences the database assigned while applying a flag change, per mailbox and message.
// Global flags are shared by all mailboxes that contain the message while the \Deleted flag only belongs to a single
// mailbox. A message that the database did not bump in a mailbox has no entry there, for instance because it was
// already removed from it. When there are several changes for one message, the highest mod-sequence wins.
type flagModSeqs struct {
	modSeqs map[imap.InternalMailboxID]map[imap.InternalMessageID]imap.ModSeq
}

func newFlagModSeqs() *flagModSeqs {
	return &flagModSeqs{modSeqs: make(map[imap.InternalMailboxID]map[imap.InternalMessageID]imap.ModSeq)}
}

// add records the mod-sequence the database assigned to the given messages in their mailboxes.
func (m *flagModSeqs) add(modSeq imap.ModSeq, changed db.MailboxMessageIDs) {
	for mboxID, messageIDs := range changed {
		perMailbox, ok := m.modSeqs[mboxID]
		if !ok {
			perMailbox = make(map[imap.InternalMessageID]imap.ModSeq, len(messageIDs))
			m.modSeqs[mboxID] = perMailbox
		}

		for _, id := range messageIDs {
			perMailbox[id] = max(perMailbox[id], modSeq)
		}
	}
}

// get returns the mod-sequence the database assigned to the message in the given mailbox, 0 if it did not change there.
func (m *flagModSeqs) get(mboxID imap.InternalMailboxID, messageID imap.InternalMessageID) imap.ModSeq {
	return m.modSeqs[mboxID][messageID]
}

type messageFlagsComboStateUpdate struct {
	AllStateFilter
	updates []Update
}

func newMessageFlagsComboStateUpdate() *messageFlagsComboStateUpdate {
	return &messageFlagsComboStateUpdate{}
}

func (u *messageFlagsComboStateUpdate) Apply(ctx context.Context, tx db.Transaction, s *State) error {
	for _, v := range u.updates {
		if err := v.Apply(ctx, tx, s); err != nil {
			return err
		}
	}

	return nil
}

func (u *messageFlagsComboStateUpdate) addUpdate(update Update) {
	u.updates = append(u.updates, update)
}

func (u *messageFlagsComboStateUpdate) String() string {
	return fmt.Sprintf("messageFlagsComboStateUpdate: %v", u.updates)
}

type messageFlagsAddedStateUpdate struct {
	AllStateFilter
	messageIDs []imap.InternalMessageID
	flags      imap.FlagSet
	mboxID     db.MailboxIDPair
	stateID    StateID
	modSeqs    *flagModSeqs
}

func newMessageFlagsAddedStateUpdate(flags imap.FlagSet, mboxID db.MailboxIDPair, messageIDs []imap.InternalMessageID, stateID StateID, modSeqs *flagModSeqs) Update {
	return &messageFlagsAddedStateUpdate{
		flags:      flags,
		mboxID:     mboxID,
		messageIDs: messageIDs,
		stateID:    stateID,
		modSeqs:    modSeqs,
	}
}

func (u *messageFlagsAddedStateUpdate) Apply(ctx context.Context, tx db.Transaction, s *State) error {
	for _, messageID := range u.messageIDs {
		newFlags := u.flags

		if err := s.PushResponder(ctx, tx, NewFetch(
			messageID,
			newFlags,
			contexts.IsUID(ctx),
			s.StateID == u.stateID && contexts.IsSilent(ctx),
			s.snap.mboxID != u.mboxID,
			FetchFlagOpAdd,
			u.modSeqs.get(s.snap.mboxID.InternalID, messageID),
		)); err != nil {
			return err
		}
	}

	return nil
}

func (u *messageFlagsAddedStateUpdate) String() string {
	return fmt.Sprintf("MessagFlagsAddedStateUpdate: mbox = %v messages = %v flags = %v",
		u.mboxID.InternalID.ShortID(),
		xslices.Map(u.messageIDs, func(id imap.InternalMessageID) string {
			return id.ShortID()
		}),
		u.flags)
}

// applyMessageFlagsAdded adds the flags to the given messages.
func (state *State) applyMessageFlagsAdded(ctx context.Context,
	tx db.Transaction,
	messageIDs []imap.InternalMessageID,
	addFlags imap.FlagSet) ([]Update, error) {
	if addFlags.ContainsUnchecked(imap.FlagRecentLowerCase) {
		return nil, fmt.Errorf("the recent flag is read-only")
	}

	var allUpdates []Update

	// Since DB state can be more up to date then the flag state we should only emit add flag updates for values
	// that actually changed.

	curFlags, err := tx.GetMessagesFlags(ctx, messageIDs)
	if err != nil {
		return nil, err
	}

	doFlagAdd := func(check func(*imap.FlagSet) bool, remoteDo func([]imap.MessageID) ([]Update, error)) error {
		if check(&addFlags) {
			var messagesToApply []imap.MessageID

			for _, msg := range curFlags {
				if !check(&msg.FlagSet) && !ids.IsRecoveredRemoteMessageID(msg.RemoteID) {
					messagesToApply = append(messagesToApply, msg.RemoteID)
				}
			}

			if len(messagesToApply) != 0 {
				updates, err := remoteDo(messagesToApply)
				if err != nil {
					return err
				}

				allUpdates = append(allUpdates, updates...)
			}
		}

		return nil
	}

	// If setting messages as seen, only set those messages that aren't currently seen.
	if err := doFlagAdd(func(set *imap.FlagSet) bool {
		return set.ContainsUnchecked(imap.FlagSeenLowerCase)
	}, func(ids []imap.MessageID) ([]Update, error) {
		return state.user.GetRemote().SetMessagesSeen(ctx, tx, ids, true)
	}); err != nil {
		return nil, err
	}

	// If setting messages as flagged, only set those messages that aren't currently flagged.
	if err := doFlagAdd(func(set *imap.FlagSet) bool {
		return set.ContainsUnchecked(imap.FlagFlaggedLowerCase)
	}, func(ids []imap.MessageID) ([]Update, error) {
		return state.user.GetRemote().SetMessagesFlagged(ctx, tx, ids, true)
	}); err != nil {
		return nil, err
	}

	// If setting messages as forwarded, only set those messages that aren't currently forwarded.
	if err := doFlagAdd(func(set *imap.FlagSet) bool {
		return set.ContainsAnyUnchecked(imap.ForwardFlagListLowerCase...)
	}, func(ids []imap.MessageID) ([]Update, error) {
		return state.user.GetRemote().SetMessagesForwarded(ctx, tx, ids, true)
	}); err != nil {
		return nil, err
	}

	// Add all known variations of forward flags to the list if one of them is present.
	if addFlags.ContainsAnyUnchecked(imap.ForwardFlagListLowerCase...) {
		addFlags.AddToSelf(imap.ForwardFlagList...)
	}

	flagStateUpdate := newMessageFlagsComboStateUpdate()
	modSeqs := newFlagModSeqs()

	if addFlags.ContainsUnchecked(imap.FlagDeletedLowerCase) {
		modSeq, changed, err := tx.SetMailboxMessagesDeletedFlag(ctx, state.snap.mboxID.InternalID, messageIDs, true)
		if err != nil {
			return nil, err
		}

		modSeqs.add(modSeq, changed)

		flagStateUpdate.addUpdate(newMessageFlagsAddedStateUpdate(imap.NewFlagSet(imap.FlagDeleted), state.snap.mboxID, messageIDs, state.StateID, modSeqs))
	}

	remainingFlags := addFlags.Remove(imap.FlagDeleted)
	for _, flag := range remainingFlags {
		flagLowerCase := strings.ToLower(flag)

		messagesToFlag := make([]imap.InternalMessageID, 0, len(messageIDs)/2)

		for _, v := range curFlags {
			if !v.FlagSet.ContainsUnchecked(flagLowerCase) {
				messagesToFlag = append(messagesToFlag, v.ID)
			}
		}

		modSeq, changed, err := tx.AddFlagToMessages(ctx, messagesToFlag, flag)
		if err != nil {
			return nil, err
		}

		modSeqs.add(modSeq, changed)

		flagStateUpdate.addUpdate(newMessageFlagsAddedStateUpdate(remainingFlags, state.snap.mboxID, messagesToFlag, state.StateID, modSeqs))
	}

	return append(allUpdates, flagStateUpdate), nil
}

type messageFlagsRemovedStateUpdate struct {
	AllStateFilter
	messageIDs []imap.InternalMessageID
	flags      imap.FlagSet
	mboxID     db.MailboxIDPair
	stateID    StateID
	modSeqs    *flagModSeqs
}

func NewMessageFlagsRemovedStateUpdate(flags imap.FlagSet, mboxID db.MailboxIDPair, messageIDs []imap.InternalMessageID, stateID StateID, modSeqs *flagModSeqs) Update {
	return &messageFlagsRemovedStateUpdate{
		flags:      flags,
		mboxID:     mboxID,
		messageIDs: messageIDs,
		stateID:    stateID,
		modSeqs:    modSeqs,
	}
}

func (u *messageFlagsRemovedStateUpdate) Apply(ctx context.Context, tx db.Transaction, s *State) error {
	for _, messageID := range u.messageIDs {
		newFlags := u.flags

		if err := s.PushResponder(ctx, tx, NewFetch(
			messageID,
			newFlags,
			contexts.IsUID(ctx),
			s.StateID == u.stateID && contexts.IsSilent(ctx),
			s.snap.mboxID != u.mboxID,
			FetchFlagOpRem,
			u.modSeqs.get(s.snap.mboxID.InternalID, messageID),
		)); err != nil {
			return err
		}
	}

	return nil
}

func (u *messageFlagsRemovedStateUpdate) String() string {
	return fmt.Sprintf("MessagFlagsRemovedStateUpdate: mbox = %v messages = %v flags = %v",
		u.mboxID.InternalID,
		xslices.Map(u.messageIDs, func(id imap.InternalMessageID) string {
			return id.ShortID()
		}),
		u.flags)
}

// applyMessageFlagsRemoved removes the flags from the given messages.
func (state *State) applyMessageFlagsRemoved(ctx context.Context,
	tx db.Transaction,
	messageIDs []imap.InternalMessageID,
	remFlags imap.FlagSet) ([]Update, error) {
	if remFlags.ContainsUnchecked(imap.FlagRecentLowerCase) {
		return nil, fmt.Errorf("the recent flag is read-only")
	}

	var allUpdates []Update

	curFlags, err := tx.GetMessagesFlags(ctx, messageIDs)
	if err != nil {
		return nil, err
	}

	doRemoveFlags := func(check func(set *imap.FlagSet) bool, remoteDo func([]imap.MessageID) ([]Update, error)) error {
		if check(&remFlags) {
			var messagesToApply []imap.MessageID

			for _, msg := range curFlags {
				if check(&msg.FlagSet) && !ids.IsRecoveredRemoteMessageID(msg.RemoteID) {
					messagesToApply = append(messagesToApply, msg.RemoteID)
				}
			}

			if len(messagesToApply) != 0 {
				updates, err := remoteDo(messagesToApply)
				if err != nil {
					return err
				}

				allUpdates = append(allUpdates, updates...)
			}
		}

		return nil
	}

	// If setting messages as unseen, only set those messages that are currently seen.
	if err := doRemoveFlags(func(set *imap.FlagSet) bool {
		return set.ContainsUnchecked(imap.FlagSeenLowerCase)
	}, func(messageIDS []imap.MessageID) ([]Update, error) {
		return state.user.GetRemote().SetMessagesSeen(ctx, tx, messageIDS, false)
	}); err != nil {
		return nil, err
	}

	// If setting messages as unflagged, only set those messages that are currently flagged.
	if err := doRemoveFlags(func(set *imap.FlagSet) bool {
		return set.ContainsUnchecked(imap.FlagFlaggedLowerCase)
	}, func(messageIDS []imap.MessageID) ([]Update, error) {
		return state.user.GetRemote().SetMessagesFlagged(ctx, tx, messageIDS, false)
	}); err != nil {
		return nil, err
	}

	// If setting messages as unforwarded, only set those messages that are  currently forwarded
	if err := doRemoveFlags(func(set *imap.FlagSet) bool {
		return set.ContainsAnyUnchecked(imap.ForwardFlagListLowerCase...)
	}, func(messageIDS []imap.MessageID) ([]Update, error) {
		return state.user.GetRemote().SetMessagesForwarded(ctx, tx, messageIDS, false)
	}); err != nil {
		return nil, err
	}

	// Add all known variations of forward flags to the list if one of them is present.
	if remFlags.ContainsAnyUnchecked(imap.ForwardFlagListLowerCase...) {
		remFlags.AddToSelf(imap.ForwardFlagList...)
	}

	flagStateUpdate := newMessageFlagsComboStateUpdate()
	modSeqs := newFlagModSeqs()

	if remFlags.ContainsUnchecked(imap.FlagDeletedLowerCase) {
		modSeq, changed, err := tx.SetMailboxMessagesDeletedFlag(ctx, state.snap.mboxID.InternalID, messageIDs, false)
		if err != nil {
			return nil, err
		}

		modSeqs.add(modSeq, changed)

		flagStateUpdate.addUpdate(NewMessageFlagsRemovedStateUpdate(imap.NewFlagSet(imap.FlagDeleted), state.snap.mboxID, messageIDs, state.StateID, modSeqs))
	}

	remainingFlags := remFlags.Remove(imap.FlagDeleted)
	for _, flag := range remainingFlags {
		flagLowerCase := strings.ToLower(flag)

		messagesToFlag := make([]imap.InternalMessageID, 0, len(messageIDs)/2)

		for _, v := range curFlags {
			if v.FlagSet.ContainsUnchecked(flagLowerCase) {
				messagesToFlag = append(messagesToFlag, v.ID)
			}
		}

		modSeq, changed, err := tx.RemoveFlagFromMessages(ctx, messagesToFlag, flag)
		if err != nil {
			return nil, err
		}

		modSeqs.add(modSeq, changed)

		flagStateUpdate.addUpdate(NewMessageFlagsRemovedStateUpdate(remainingFlags, state.snap.mboxID, messagesToFlag, state.StateID, modSeqs))
	}

	return append(allUpdates, flagStateUpdate), nil
}

type messageFlagsSetStateUpdate struct {
	AllStateFilter
	messageIDs []imap.InternalMessageID
	flags      imap.FlagSet
	mboxID     db.MailboxIDPair
	stateID    StateID
	modSeqs    *flagModSeqs
}

func NewMessageFlagsSetStateUpdate(flags imap.FlagSet, mboxID db.MailboxIDPair, messageIDs []imap.InternalMessageID, stateID StateID, modSeqs *flagModSeqs) Update {
	return &messageFlagsSetStateUpdate{
		flags:      flags,
		mboxID:     mboxID,
		messageIDs: messageIDs,
		stateID:    stateID,
		modSeqs:    modSeqs,
	}
}

func (u *messageFlagsSetStateUpdate) Apply(ctx context.Context, tx db.Transaction, state *State) error {
	for _, messageID := range u.messageIDs {
		newFlags := u.flags

		if err := state.PushResponder(ctx, tx, NewFetch(
			messageID,
			newFlags,
			contexts.IsUID(ctx),
			state.StateID == u.stateID && contexts.IsSilent(ctx),
			state.snap.mboxID != u.mboxID,
			FetchFlagOpSet,
			u.modSeqs.get(state.snap.mboxID.InternalID, messageID),
		)); err != nil {
			return err
		}
	}

	return nil
}

func (u *messageFlagsSetStateUpdate) String() string {
	return fmt.Sprintf("MessageFlagsSetStateUpdate: mbox = %v messages = %v flags=%v",
		u.mboxID.InternalID.ShortID(),
		xslices.Map(u.messageIDs, func(id imap.InternalMessageID) string {
			return id.ShortID()
		}),
		u.flags)
}

// applyMessageFlagsSet sets the flags of the given messages.
func (state *State) applyMessageFlagsSet(ctx context.Context,
	tx db.Transaction,
	messageIDs []imap.InternalMessageID,
	setFlags imap.FlagSet) ([]Update, error) {
	if setFlags.ContainsUnchecked(imap.FlagRecentLowerCase) {
		return nil, fmt.Errorf("the recent flag is read-only")
	}

	if state.snap == nil {
		return nil, nil
	}

	curFlags, err := tx.GetMessagesFlags(ctx, messageIDs)
	if err != nil {
		return nil, err
	}

	var allUpdates []Update

	doSetFlag := func(check func(set *imap.FlagSet) bool, remoteDo func([]imap.MessageID, bool) ([]Update, error)) error {
		setList := map[bool][]imap.MessageID{true: {}, false: {}}

		for _, msg := range curFlags {
			if hasValue := check(&setFlags); hasValue != check(&msg.FlagSet) && !ids.IsRecoveredRemoteMessageID(msg.RemoteID) {
				setList[hasValue] = append(setList[hasValue], msg.RemoteID)
			}
		}

		for seen, messageIDs := range setList {
			updates, err := remoteDo(messageIDs, seen)
			if err != nil {
				return err
			}

			allUpdates = append(allUpdates, updates...)
		}

		return nil
	}

	// If setting messages as seen, only set those messages that aren't currently seen, and vice versa.
	if err := doSetFlag(func(set *imap.FlagSet) bool {
		return set.ContainsUnchecked(imap.FlagSeenLowerCase)
	}, func(messageIDs []imap.MessageID, b bool) ([]Update, error) {
		return state.user.GetRemote().SetMessagesSeen(ctx, tx, messageIDs, b)
	}); err != nil {
		return nil, err
	}

	// If setting messages as flagged, only set those messages that aren't currently flagged, and vice versa.
	if err := doSetFlag(func(set *imap.FlagSet) bool {
		return set.ContainsUnchecked(imap.FlagFlaggedLowerCase)
	}, func(messageIDs []imap.MessageID, b bool) ([]Update, error) {
		return state.user.GetRemote().SetMessagesFlagged(ctx, tx, messageIDs, b)
	}); err != nil {
		return nil, err
	}

	// If setting messages as forwarded, only set those messages that aren't currently forwarded, and vice versa.
	if err := doSetFlag(func(set *imap.FlagSet) bool {
		return set.ContainsAnyUnchecked(imap.ForwardFlagListLowerCase...)
	}, func(messageIDs []imap.MessageID, b bool) ([]Update, error) {
		return state.user.GetRemote().SetMessagesForwarded(ctx, tx, messageIDs, b)
	}); err != nil {
		return nil, err
	}

	// Add all known variations of forward flags to the list if one of them is present.
	if setFlags.ContainsAnyUnchecked(imap.ForwardFlagListLowerCase...) {
		setFlags.AddToSelf(imap.ForwardFlagList...)
	}

	modSeqs := newFlagModSeqs()

	localModSeq, localChanged, err := tx.SetMailboxMessagesDeletedFlag(ctx, state.snap.mboxID.InternalID, messageIDs, setFlags.Contains(imap.FlagDeleted))
	if err != nil {
		return nil, err
	}

	modSeqs.add(localModSeq, localChanged)

	globalModSeq, globalChanged, err := tx.SetFlagsOnMessages(ctx, messageIDs, setFlags.Remove(imap.FlagDeleted))
	if err != nil {
		return nil, err
	}

	modSeqs.add(globalModSeq, globalChanged)

	return append(allUpdates, NewMessageFlagsSetStateUpdate(setFlags, state.snap.mboxID, messageIDs, state.StateID, modSeqs)), nil
}

type mailboxRemoteIDUpdateStateUpdate struct {
	SnapFilter
	remoteID imap.MailboxID
}

func NewMailboxRemoteIDUpdateStateUpdate(internalID imap.InternalMailboxID, remoteID imap.MailboxID) Update {
	return &mailboxRemoteIDUpdateStateUpdate{
		SnapFilter: NewMBoxIDStateFilter(internalID),
		remoteID:   remoteID,
	}
}

func (u *mailboxRemoteIDUpdateStateUpdate) Apply(_ context.Context, _ db.Transaction, s *State) error {
	s.snap.mboxID.RemoteID = u.remoteID

	return nil
}

func (u *mailboxRemoteIDUpdateStateUpdate) String() string {
	return fmt.Sprintf("MailboxRemoteIDUpdateStateUpdate: %v remote = %v", u.SnapFilter.String(), u.remoteID.ShortID())
}

type mailboxDeletedStateUpdate struct {
	MBoxIDStateFilter
}

func NewMailboxDeletedStateUpdate(mboxID imap.InternalMailboxID) Update {
	return &mailboxDeletedStateUpdate{MBoxIDStateFilter: MBoxIDStateFilter{MboxID: mboxID}}
}

func (u *mailboxDeletedStateUpdate) Apply(_ context.Context, _ db.Transaction, s *State) error {
	s.markInvalid()

	return nil
}

func (u *mailboxDeletedStateUpdate) String() string {
	return fmt.Sprintf("MailboxDeletedStateUpdate: %v", u.MBoxIDStateFilter.String())
}

type uidValidityBumpedStateUpdate struct {
	AllStateFilter
}

func NewUIDValidityBumpedStateUpdate() Update {
	return &uidValidityBumpedStateUpdate{}
}

func (u *uidValidityBumpedStateUpdate) Apply(_ context.Context, _ db.Transaction, s *State) error {
	s.markInvalid()

	return nil
}

func (u *uidValidityBumpedStateUpdate) String() string {
	return "UIDValidityBumpedStateUpdate"
}
