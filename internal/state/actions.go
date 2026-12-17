package state

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/ids"
	"github.com/ProtonMail/gluon/observability"
	"github.com/ProtonMail/gluon/observability/metrics"
	pkgutils "github.com/ProtonMail/gluon/pkg/utils"
	"github.com/ProtonMail/gluon/rfc822"
	"github.com/bradenaw/juniper/xslices"
)

func (state *State) actionCreateAndGetMailbox(ctx context.Context, tx db.Transaction, name string, uidValidity imap.UID) ([]Update, *db.Mailbox, error) {
	updates, res, err := state.user.GetRemote().CreateMailbox(ctx, tx, strings.Split(name, state.delimiter))
	if err != nil {
		return nil, nil, err
	}

	exists, err := tx.MailboxExistsWithRemoteID(ctx, res.ID)
	if err != nil {
		return nil, nil, err
	}

	if !exists {
		mbox, err := tx.CreateMailbox(
			ctx,
			res.ID,
			strings.Join(res.Name, state.user.GetDelimiter()),
			res.Flags,
			res.PermanentFlags,
			res.Attributes,
			uidValidity,
		)
		if err != nil {
			return nil, nil, err
		}

		return updates, mbox, nil
	}

	mbox, err := tx.GetMailboxByRemoteID(ctx, res.ID)

	return updates, mbox, err
}

func (state *State) actionCreateMailbox(ctx context.Context, tx db.Transaction, name string, uidValidity imap.UID) ([]Update, error) {
	updates, res, err := state.user.GetRemote().CreateMailbox(ctx, tx, strings.Split(name, state.delimiter))
	if err != nil {
		return nil, err
	}

	return updates, tx.CreateMailboxIfNotExists(ctx, res, state.delimiter, uidValidity)
}

func (state *State) actionDeleteMailbox(ctx context.Context, tx db.Transaction, mboxID db.MailboxIDPair) ([]Update, error) {
	updates, err := state.user.GetRemote().DeleteMailbox(ctx, tx, mboxID.RemoteID)
	if err != nil {
		return nil, err
	}

	if err := tx.DeleteMailboxWithRemoteID(ctx, mboxID.RemoteID); err != nil {
		return nil, err
	}

	return append(updates, NewMailboxDeletedStateUpdate(mboxID.InternalID)), nil
}

func (state *State) actionUpdateMailbox(ctx context.Context, tx db.Transaction, mboxID imap.MailboxID, newName string) ([]Update, error) {
	updates, err := state.user.GetRemote().UpdateMailbox(
		ctx,
		tx,
		mboxID,
		strings.Split(newName, state.delimiter),
	)
	if err != nil {
		return nil, err
	}

	return updates, tx.RenameMailboxWithRemoteID(ctx, mboxID, newName)
}

func (state *State) actionCreateMessage(
	ctx context.Context,
	tx db.Transaction,
	mboxID db.MailboxIDPair,
	literal []byte,
	flags imap.FlagSet,
	date time.Time,
	isSelectedMailbox bool,
	cameFromDrafts bool,
) ([]Update, imap.UID, error) {
	updates := make([]Update, 0, 128) // update cap is optimistic here.

	createUpdates, internalID, res, newLiteral, err := state.user.GetRemote().CreateMessage(ctx, tx, mboxID.RemoteID, literal, flags, date)
	if err != nil {
		return nil, 0, err
	}

	updates = append(updates, createUpdates...)

	{
		// Handle the case where duplicate messages can return the same remote ID.
		knownInternalID, knownErr := tx.GetMessageIDFromRemoteID(ctx, res.ID)
		if knownErr != nil && !db.IsErrNotFound(knownErr) {
			return nil, 0, knownErr
		}
		if knownErr == nil {
			if cameFromDrafts {
				observability.AddOtherMetric(ctx, metrics.GenerateAppendToDraftsMustNotReturnExistingRemoteID())
				state.log.Errorf("Append to drafts must not return an existing RemoteID (Remote=%v, Internal=%v)", res.ID, knownInternalID)

				return nil, 0, fmt.Errorf("append to drafts returned an existing remote ID")
			}

			state.log.Debugf("Deduped message detected, adding existing %v message to mailbox instead.", knownInternalID.ShortID())

			addMsgToMBoxUpdates, result, err := state.actionAddMessagesToMailbox(
				ctx,
				tx,
				[]db.MessageIDPair{{InternalID: knownInternalID, RemoteID: res.ID}},
				mboxID,
				isSelectedMailbox,
			)
			if err != nil {
				return nil, 0, err
			}

			return append(updates, addMsgToMBoxUpdates...), result[0].UID, nil
		}
	}

	parsedMessage, err := imap.NewParsedMessage(newLiteral)
	if err != nil {
		return nil, 0, err
	}

	literalWithHeader, literalSize, err := rfc822.SetHeaderValueNoMemCopy(newLiteral, ids.InternalIDKey, internalID.String())
	if err != nil {
		return nil, 0, fmt.Errorf("failed to set internal ID: %w", err)
	}

	if err := state.user.GetStore().SetUnchecked(internalID, literalWithHeader); err != nil {
		return nil, 0, fmt.Errorf("failed to store message literal: %w", err)
	}

	req := db.CreateMessageReq{
		Message:     res,
		LiteralSize: literalSize,
		Body:        parsedMessage.Body,
		Structure:   parsedMessage.Structure,
		Envelope:    parsedMessage.Envelope,
		InternalID:  internalID,
	}

	messageUID, flagSet, err := tx.CreateMessageAndAddToMailbox(ctx, mboxID.InternalID, &req)
	if err != nil {
		return nil, 0, err
	}

	// We can append to non-selected mailboxes.
	var st *State

	if isSelectedMailbox {
		st = state
	}

	updates = append(updates, newExistsStateUpdateWithExists(
		mboxID.InternalID,
		[]*exists{newExists(db.MessageIDPair{InternalID: internalID, RemoteID: res.ID}, messageUID, flagSet)},
		st,
	))

	return updates, messageUID, nil
}

func (state *State) actionCreateRecoveredMessage(
	ctx context.Context,
	tx db.Transaction,
	literal []byte,
	flags imap.FlagSet,
	date time.Time,
) ([]Update, bool, error) {
	internalID := imap.NewInternalMessageID()
	remoteID := ids.NewRecoveredRemoteMessageID(internalID)

	parsedMessage, err := imap.NewParsedMessage(literal)
	if err != nil {
		return nil, false, err
	}

	alreadyKnown, err := state.user.GetRecoveredMessageHashesMap().Insert(internalID, literal)
	if err == nil && alreadyKnown {
		// Message is already known to us, so we ignore it.
		return nil, true, nil
	}

	if err := state.user.GetStore().SetUnchecked(internalID, bytes.NewReader(literal)); err != nil {
		return nil, false, fmt.Errorf("failed to store message literal: %w", err)
	}

	req := db.CreateMessageReq{
		Message: imap.Message{
			ID:    remoteID,
			Flags: flags,
			Date:  date,
		},
		LiteralSize: len(literal),
		Body:        parsedMessage.Body,
		Structure:   parsedMessage.Structure,
		Envelope:    parsedMessage.Envelope,
		InternalID:  internalID,
	}

	recoveryMBoxID := state.user.GetRecoveryMailboxID()

	messageUID, flagSet, err := tx.CreateMessageAndAddToMailbox(ctx, recoveryMBoxID.InternalID, &req)
	if err != nil {
		return nil, false, err
	}

	updates := []Update{
		newExistsStateUpdateWithExists(
			recoveryMBoxID.InternalID,
			[]*exists{newExists(db.MessageIDPair{InternalID: internalID, RemoteID: remoteID}, messageUID, flagSet)},
			nil,
		),
	}

	return updates, false, nil
}

func (state *State) actionAddMessagesToMailbox(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxID db.MailboxIDPair,
	isMailboxSelected bool,
) ([]Update, []db.UIDWithFlags, error) {
	var allUpdates []Update

	{
		haveMessageIDs, err := tx.MailboxFilterContains(ctx, mboxID.InternalID, messageIDs)
		if err != nil {
			return nil, nil, err
		}

		if remMessageIDs := pkgutils.Filter(messageIDs, func(messageID db.MessageIDPair) bool {
			return slices.Contains(haveMessageIDs, messageID.InternalID)
		}); len(remMessageIDs) > 0 {
			updates, err := state.actionRemoveMessagesFromMailboxLocal(ctx, tx, remMessageIDs, mboxID)
			if err != nil {
				return nil, nil, err
			}

			allUpdates = append(allUpdates, updates...)
		}
	}

	remoteIDs := xslices.Map(messageIDs, func(id db.MessageIDPair) imap.MessageID {
		return id.RemoteID
	})

	addMsgUpdates, err := state.user.GetRemote().AddMessagesToMailbox(ctx, tx, remoteIDs, mboxID.RemoteID)
	if err != nil {
		return nil, nil, err
	}

	allUpdates = append(allUpdates, addMsgUpdates...)

	// Messages can be added to a mailbox that is not selected.
	var st *State
	if isMailboxSelected {
		st = state
	}

	messageUIDs, update, err := AddMessagesToMailbox(ctx, tx, mboxID.InternalID, messageIDs, st, state.imapLimits)
	if err != nil {
		return nil, nil, err
	}

	allUpdates = append(allUpdates, update)

	return allUpdates, messageUIDs, nil
}

func (state *State) actionAddRecoveredMessagesToMailbox(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxID db.MailboxIDPair,
) ([]Update, []db.UIDWithFlags, error) {
	filter, err := tx.MailboxFilterContains(ctx, mboxID.InternalID, messageIDs)
	if err != nil {
		return nil, nil, err
	}

	toAdd := pkgutils.Filter(messageIDs, func(t db.MessageIDPair) bool {
		return !slices.Contains(filter, t.InternalID)
	})

	remoteIDs := xslices.Map(toAdd, func(id db.MessageIDPair) imap.MessageID {
		return id.RemoteID
	})

	updates, err := state.user.GetRemote().AddMessagesToMailbox(ctx, tx, remoteIDs, mboxID.RemoteID)
	if err != nil {
		return nil, nil, err
	}

	uid, up, err := AddMessagesToMailbox(ctx, tx, mboxID.InternalID, toAdd, state, state.imapLimits)

	return append(updates, up), uid, err
}

// loadRecoveredMessageLiterals reads all on-disk literals for the given messages.
// The goal is to fetch these before any DB write transaction is opened.
// Primarily used in `actionImportRecoveredMessage` which always runs inside an already open transaction.
func (state *State) loadRecoveredMessageLiterals(ids []db.MessageIDPair) (map[imap.InternalMessageID][]byte, error) {
	literals := make(map[imap.InternalMessageID][]byte, len(ids))

	for _, id := range ids {
		literal, err := state.user.GetStore().Get(id.InternalID)
		if err != nil {
			return nil, err
		}

		literals[id.InternalID] = literal
	}

	return literals, nil
}

func (state *State) actionImportRecoveredMessage(
	ctx context.Context,
	tx db.Transaction,
	id imap.InternalMessageID,
	mboxID imap.MailboxID,
	literal []byte,
) ([]Update, db.MessageIDPair, bool, error) {
	message, err := tx.GetImportedMessageData(ctx, id)
	if err != nil {
		return nil, db.MessageIDPair{}, false, err
	}

	updates, internalID, res, newLiteral, err := state.user.GetRemote().CreateMessage(ctx, tx, mboxID, literal, message.Flags, message.Date)
	if err != nil {
		return nil, db.MessageIDPair{}, false, err
	}

	{
		// Handle the unlikely case where duplicate messages can return the same remote ID.
		internalID, err := tx.GetMessageIDFromRemoteID(ctx, res.ID)
		if err != nil && !db.IsErrNotFound(err) {
			return nil, db.MessageIDPair{}, false, err
		}

		if err == nil {
			return updates, db.MessageIDPair{
				InternalID: internalID,
				RemoteID:   res.ID,
			}, true, nil
		}
	}

	parsedMessage, err := imap.NewParsedMessage(newLiteral)
	if err != nil {
		return nil, db.MessageIDPair{}, false, err
	}

	literalReader, literalSize, err := rfc822.SetHeaderValueNoMemCopy(newLiteral, ids.InternalIDKey, internalID.String())
	if err != nil {
		return nil, db.MessageIDPair{}, false, fmt.Errorf("failed to set internal ID: %w", err)
	}

	if err := state.user.GetStore().SetUnchecked(internalID, literalReader); err != nil {
		return nil, db.MessageIDPair{}, false, fmt.Errorf("failed to store message literal: %w", err)
	}

	req := db.CreateMessageReq{
		Message:     res,
		LiteralSize: literalSize,
		Body:        parsedMessage.Body,
		Structure:   parsedMessage.Structure,
		Envelope:    parsedMessage.Envelope,
		InternalID:  internalID,
	}

	if err := tx.CreateMessages(ctx, &req); err != nil {
		return nil, db.MessageIDPair{}, false, err
	}

	return updates, db.MessageIDPair{
		InternalID: internalID,
		RemoteID:   res.ID,
	}, false, nil
}

func (state *State) actionCopyMessagesOutOfRecoveryMailbox(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxID db.MailboxIDPair,
	literals map[imap.InternalMessageID][]byte,
) ([]Update, []db.UIDWithFlags, error) {
	var allUpdates []Update

	ids := make([]db.MessageIDPair, 0, len(messageIDs))

	// Import messages to remote.
	for _, id := range messageIDs {
		updates, id, _, err := state.actionImportRecoveredMessage(ctx, tx, id.InternalID, mboxID.RemoteID, literals[id.InternalID])
		if err != nil {
			return nil, nil, err
		}

		ids = append(ids, id)

		allUpdates = append(allUpdates, updates...)
	}

	// Label messages in destination.
	updates, uidWithFlags, err := state.actionAddRecoveredMessagesToMailbox(ctx, tx, ids, mboxID)
	if err != nil {
		return nil, nil, err
	}

	return append(allUpdates, updates...), uidWithFlags, nil
}

func (state *State) actionMoveMessagesOutOfRecoveryMailbox(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxID db.MailboxIDPair,
	literals map[imap.InternalMessageID][]byte,
) ([]Update, []db.UIDWithFlags, error) {
	updates := make([]Update, 0, len(messageIDs))

	ids := make([]db.MessageIDPair, 0, len(messageIDs))
	oldInternalIDs := make([]imap.InternalMessageID, 0, len(messageIDs))

	// Import messages to remote.
	for _, id := range messageIDs {
		recoverUpdates, newID, deduped, err := state.actionImportRecoveredMessage(ctx, tx, id.InternalID, mboxID.RemoteID, literals[id.InternalID])
		if err != nil {
			return nil, nil, err
		}

		if !deduped {
			if err := tx.MarkMessageAsDeleted(ctx, id.InternalID); err != nil {
				return nil, nil, err
			}
		}

		ids = append(ids, newID)
		oldInternalIDs = append(oldInternalIDs, id.InternalID)
		updates = append(updates, recoverUpdates...)
	}

	// Expunge messages
	{
		removeUpdates, err := RemoveMessagesFromMailbox(ctx, tx, state.user.GetRecoveryMailboxID().InternalID, oldInternalIDs)
		if err != nil {
			return nil, nil, err
		}

		state.user.GetRecoveredMessageHashesMap().Erase(oldInternalIDs...)

		updates = append(updates, removeUpdates...)
	}

	// Label messages in destination.
	addToMboxUpdates, uidWithFlags, err := state.actionAddRecoveredMessagesToMailbox(ctx, tx, ids, mboxID)
	if err != nil {
		return nil, nil, err
	}

	updates = append(updates, addToMboxUpdates...)

	return updates, uidWithFlags, nil
}

// actionRemoveMessagesFromMailboxLocal removes the messages from the mailbox in the local database only, without
// informing the connector.
//
// Use it when remote state is already correct or a later call updates it.
// The deduplication before a re-add (COPY, MOVE, APPEND operation) must stay local.
// A remote removal there runs before the connector has validated the operation and can unlabel or permanently delete the message.
func (state *State) actionRemoveMessagesFromMailboxLocal(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxID db.MailboxIDPair,
) ([]Update, error) {
	internalIDs, _ := db.SplitMessageIDPairSlice(messageIDs)

	if mboxID.InternalID == state.user.GetRecoveryMailboxID().InternalID {
		state.user.GetRecoveredMessageHashesMap().Erase(internalIDs...)
	}

	return RemoveMessagesFromMailbox(ctx, tx, mboxID.InternalID, internalIDs)
}

func (state *State) actionRemoveMessagesFromMailbox(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxID db.MailboxIDPair,
) ([]Update, error) {
	haveMessageIDs, err := tx.MailboxFilterContains(ctx, mboxID.InternalID, messageIDs)
	if err != nil {
		return nil, err
	}

	messageIDs = pkgutils.Filter(messageIDs, func(messageID db.MessageIDPair) bool {
		return slices.Contains(haveMessageIDs, messageID.InternalID)
	})

	if len(messageIDs) == 0 {
		return nil, nil
	}

	allUpdates := make([]Update, 0, len(messageIDs))

	if mboxID.InternalID != state.user.GetRecoveryMailboxID().InternalID {
		_, remoteIDs := db.SplitMessageIDPairSlice(messageIDs)

		updates, err := state.user.GetRemote().RemoveMessagesFromMailbox(ctx, tx, remoteIDs, mboxID.RemoteID)
		if err != nil {
			return nil, err
		}

		allUpdates = append(allUpdates, updates...)
	}

	updates, err := state.actionRemoveMessagesFromMailboxLocal(ctx, tx, messageIDs, mboxID)

	return append(allUpdates, updates...), err
}

func (state *State) actionMoveMessages(
	ctx context.Context,
	tx db.Transaction,
	messageIDs []db.MessageIDPair,
	mboxFromID, mboxToID db.MailboxIDPair,
) ([]Update, []db.UIDWithFlags, error) {
	allUpdates := make([]Update, 0, len(messageIDs))

	if mboxFromID.InternalID == mboxToID.InternalID {
		// actionAddMessagesToMailbox drops the existing copies first, so the re-add gets a fresh UID.
		updates, uid, err := state.actionAddMessagesToMailbox(ctx, tx, messageIDs, mboxToID, false)
		if err != nil {
			return nil, nil, err
		}

		allUpdates = append(allUpdates, updates...)

		return allUpdates, uid, err
	}

	{
		messageIDsToAdd, err := tx.MailboxFilterContains(ctx, mboxToID.InternalID, messageIDs)
		if err != nil {
			return nil, nil, err
		}

		if remMessageIDs := pkgutils.Filter(messageIDs, func(messageID db.MessageIDPair) bool {
			return slices.Contains(messageIDsToAdd, messageID.InternalID)
		}); len(remMessageIDs) > 0 {
			updates, err := state.actionRemoveMessagesFromMailboxLocal(ctx, tx, remMessageIDs, mboxToID)
			if err != nil {
				return nil, nil, err
			}

			allUpdates = append(allUpdates, updates...)
		}
	}

	messageInFromMBox, err := tx.MailboxFilterContains(ctx, mboxFromID.InternalID, messageIDs)
	if err != nil {
		return nil, nil, err
	}

	messagesIDsToMove := pkgutils.Filter(messageIDs, func(messageID db.MessageIDPair) bool {
		return slices.Contains(messageInFromMBox, messageID.InternalID)
	})

	internalIDs, remoteIDs := db.SplitMessageIDPairSlice(messagesIDsToMove)

	moveUpdates, shouldRemoveOldMessages, err := state.user.GetRemote().MoveMessagesFromMailbox(ctx, tx, remoteIDs, mboxFromID.RemoteID, mboxToID.RemoteID)
	if err != nil {
		return nil, nil, err
	}

	allUpdates = append(allUpdates, moveUpdates...)

	messageUIDs, updates, err := MoveMessagesFromMailbox(
		ctx,
		tx,
		mboxFromID.InternalID,
		mboxToID.InternalID,
		messagesIDsToMove,
		internalIDs,
		state,
		state.imapLimits,
		shouldRemoveOldMessages,
	)
	if err != nil {
		return nil, nil, err
	}

	allUpdates = append(allUpdates, updates...)

	return allUpdates, messageUIDs, nil
}

func (state *State) actionAddMessageFlags(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	addFlags imap.FlagSet,
) ([]Update, error) {
	internalMessageIDs := xslices.Map(messages, func(sm snapMsgWithSeq) imap.InternalMessageID {
		return sm.ID.InternalID
	})

	return state.applyMessageFlagsAdded(ctx, tx, internalMessageIDs, addFlags)
}

func (state *State) actionRemoveMessageFlags(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	remFlags imap.FlagSet,
) ([]Update, error) {
	internalMessageIDs := xslices.Map(messages, func(sm snapMsgWithSeq) imap.InternalMessageID {
		return sm.ID.InternalID
	})

	return state.applyMessageFlagsRemoved(ctx, tx, internalMessageIDs, remFlags)
}

func (state *State) actionSetMessageFlags(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	setFlags imap.FlagSet,
) ([]Update, error) {
	if setFlags.ContainsUnchecked(imap.FlagRecentLowerCase) {
		return nil, fmt.Errorf("recent flag is read-only")
	}

	internalMessageIDs := xslices.Map(messages, func(sm snapMsgWithSeq) imap.InternalMessageID {
		return sm.ID.InternalID
	})

	return state.applyMessageFlagsSet(ctx, tx, internalMessageIDs, setFlags)
}

// actionAddGmailLabels adds Gmail-style labels to messages via the connector.
func (state *State) actionAddGmailLabels(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	labels []string,
) ([]Update, error) {
	messageIDs := make([]imap.MessageID, 0, len(messages))

	for _, sm := range messages {
		if !ids.IsRecoveredRemoteMessageID(sm.ID.RemoteID) {
			messageIDs = append(messageIDs, sm.ID.RemoteID)
		}
	}

	if len(messageIDs) == 0 {
		return nil, nil
	}

	return state.user.GetRemote().SetGmailLabels(ctx, tx, messageIDs, labels, true)
}

// actionRemoveGmailLabels removes Gmail-style labels from messages via the connector.
func (state *State) actionRemoveGmailLabels(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	labels []string,
) ([]Update, error) {
	messageIDs := make([]imap.MessageID, 0, len(messages))

	for _, sm := range messages {
		if !ids.IsRecoveredRemoteMessageID(sm.ID.RemoteID) {
			messageIDs = append(messageIDs, sm.ID.RemoteID)
		}
	}

	if len(messageIDs) == 0 {
		return nil, nil
	}

	return state.user.GetRemote().SetGmailLabels(ctx, tx, messageIDs, labels, false)
}

// actionSetGmailLabels replaces the Gmail-style labels of each message with the given ones.
func (state *State) actionSetGmailLabels(
	ctx context.Context,
	tx db.Transaction,
	messages []snapMsgWithSeq,
	labels []string,
) ([]Update, error) {
	// Group the messages by the label they have to lose, so that each label takes one call rather than
	// one call per message.
	surplus := make(map[string][]snapMsgWithSeq)

	for _, sm := range messages {
		if ids.IsRecoveredRemoteMessageID(sm.ID.RemoteID) {
			continue
		}

		current, err := state.user.GetRemote().GetGmailLabels(ctx, sm.ID.RemoteID)
		if err != nil {
			return nil, err
		}

		for _, label := range current {
			if !slices.Contains(labels, label) {
				surplus[label] = append(surplus[label], sm)
			}
		}
	}

	// Add before removing: if a call fails halfway, the messages keep too many labels rather than too few.
	allUpdates, err := state.actionAddGmailLabels(ctx, tx, messages, labels)
	if err != nil {
		return nil, err
	}

	for label, messages := range surplus {
		updates, err := state.actionRemoveGmailLabels(ctx, tx, messages, []string{label})
		if err != nil {
			return nil, err
		}

		allUpdates = append(allUpdates, updates...)
	}

	return allUpdates, nil
}
