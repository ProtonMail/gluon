package sqlite3

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/db_impl/sqlite3/utils"
	v1 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v1"
	v2 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v2"
	v4 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v4"
	"github.com/bradenaw/juniper/xslices"
)

type writeOps struct {
	readOps
	qw    utils.QueryWrapper
	hooks *commitHooks
}

// commitHooks collects the functions that are called after the transaction was committed.
type commitHooks struct {
	fns []func()
}

func (h *commitHooks) run() {
	fns := h.fns
	h.fns = nil

	for _, fn := range fns {
		fn()
	}
}

func (w writeOps) AfterCommit(fn func()) {
	w.hooks.fns = append(w.hooks.fns, fn)
}

func (w writeOps) CreateMailbox(
	ctx context.Context,
	mboxID imap.MailboxID,
	name string,
	flags, permFlags, attrs imap.FlagSet,
	uidValidity imap.UID,
) (*db.Mailbox, error) {
	createMBoxQuery := fmt.Sprintf(
		"INSERT INTO %v (`%v`, `%v`, `%v`, `%v`) VALUES (?,?,?,?) RETURNING `%v`",
		v1.MailboxesTableName,
		v1.MailboxesFieldRemoteID,
		v1.MailboxesFieldName,
		v1.MailboxesFieldUIDValidity,
		v1.MailboxesFieldSubscribed,
		v1.MailboxesFieldID,
	)

	internalID, err := utils.MapQueryRow[imap.InternalMailboxID](
		ctx, w.qw, createMBoxQuery,
		mboxID,
		name,
		uidValidity,
		true,
	)
	if err != nil {
		return nil, utils.MapLabelsUniqueConstraintError(
			ctx, w, v1.MailboxesTableName, v1.MailboxesFieldRemoteID, v1.MailboxesFieldName, mboxID, name, err,
		)
	}

	{
		query := v4.CreateMailboxMessageTableQuery(internalID)

		if _, err := utils.ExecQuery(ctx, w.qw, query); err != nil {
			return nil, err
		}
	}

	{
		// A new mailbox starts at the current value of the counter, which is never lower than 1.
		query := fmt.Sprintf(
			"INSERT INTO %v (`%v`, `%v`, `%v`) SELECT ?, `%v`, 0 FROM %v WHERE `%v` = ?",
			v4.MailboxModSeqTableName,
			v4.MailboxModSeqFieldMailboxID,
			v4.MailboxModSeqFieldHighestModSeq,
			v4.MailboxModSeqFieldExpungeFloorModSeq,
			v4.ModSeqCounterFieldValue,
			v4.ModSeqCounterTableName,
			v4.ModSeqCounterFieldID,
		)

		if _, err := utils.ExecQuery(ctx, w.qw, query, internalID, v4.ModSeqCounterID); err != nil {
			return nil, err
		}
	}

	createFlags := func(tableName, fieldID, fieldValue string, flags imap.FlagSet) error {
		query := fmt.Sprintf(
			"INSERT INTO %v (`%v`, `%v`) VALUES (?, ?)",
			tableName,
			fieldID,
			fieldValue,
		)

		stmt, err := w.qw.PrepareStatement(ctx, query)
		if err != nil {
			return err
		}

		defer utils.WrapStmtClose(stmt)

		for _, f := range flags.ToSliceUnsorted() {
			if _, err := utils.ExecStmt(ctx, stmt, internalID, f); err != nil {
				return err
			}
		}

		return nil
	}

	if err := createFlags(v1.MailboxFlagsTableName, v1.MailboxFlagsFieldMailboxID, v1.MailboxFlagsFieldValue, flags); err != nil {
		return nil, err
	}

	if err := createFlags(v1.MailboxPermFlagsTableName, v1.MailboxPermFlagsFieldMailboxID, v1.MailboxPermFlagsFieldValue, permFlags); err != nil {
		return nil, err
	}

	if err := createFlags(v1.MailboxAttrsTableName, v1.MailboxAttrsFieldMailboxID, v1.MailboxAttrsFieldValue, attrs); err != nil {
		return nil, err
	}

	return &db.Mailbox{
		ID:          internalID,
		RemoteID:    mboxID,
		Name:        name,
		UIDValidity: uidValidity,
		Subscribed:  true,
	}, nil
}

func (w writeOps) GetOrCreateMailbox(
	ctx context.Context,
	mboxID imap.MailboxID,
	name string,
	flags, permFlags, attrs imap.FlagSet,
	uidValidity imap.UID,
) (*db.Mailbox, error) {
	mbox, err := w.GetMailboxByRemoteID(ctx, mboxID)
	if err != nil {
		if !errors.Is(err, db.ErrNotFound) {
			return nil, err
		}
	} else {
		return mbox, nil
	}

	return w.CreateMailbox(ctx, mboxID, name, flags, permFlags, attrs, uidValidity)
}

func (w writeOps) GetOrCreateMailboxAlt(ctx context.Context, mbox imap.Mailbox, delimiter string, uidValidity imap.UID) (*db.Mailbox, error) {
	return w.GetOrCreateMailbox(
		ctx,
		mbox.ID,
		strings.Join(mbox.Name, delimiter),
		mbox.Flags,
		mbox.PermanentFlags,
		mbox.Attributes,
		uidValidity,
	)
}

func (w writeOps) RenameMailboxWithRemoteID(ctx context.Context, mboxID imap.MailboxID, name string) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = ? WHERE `%v` = ?",
		v1.MailboxesTableName,
		v1.MailboxesFieldName,
		v1.MailboxesFieldRemoteID,
	)

	err := utils.ExecQueryAndCheckUpdatedNotZero(ctx, w.qw, query, name, mboxID)
	return utils.MapLabelsUniqueConstraintError(
		ctx, w, v1.MailboxesTableName, v1.MailboxesFieldRemoteID, v1.MailboxesFieldName, mboxID, name, err,
	)
}

func (w writeOps) DeleteMailboxWithRemoteID(ctx context.Context, mboxID imap.MailboxID) error {
	mbox, err := w.GetMailboxByRemoteID(ctx, mboxID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil
		}

		return err
	}

	if mbox.Subscribed {
		if err := w.AddDeletedSubscription(ctx, mbox.Name, mboxID); err != nil {
			return err
		}
	}

	{
		query := fmt.Sprintf("DROP TABLE `%v`", v1.MailboxMessageTableName(mbox.ID))

		if _, err = utils.ExecQuery(ctx, w.qw, query); err != nil {
			return err
		}
	}
	{
		query := fmt.Sprintf("DELETE FROM %v WHERE `%v` = ?",
			v1.MailboxesTableName,
			v1.MailboxesFieldRemoteID)

		if _, err = utils.ExecQuery(ctx, w.qw, query, mboxID); err != nil {
			return err
		}
	}

	return nil
}

func (w writeOps) DeleteMailboxWithRemoteIDSilent(ctx context.Context, mboxID imap.MailboxID) error {
	mbox, err := w.GetMailboxByRemoteID(ctx, mboxID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			return nil
		}
		return err
	}

	var errs []error

	if mbox.Subscribed {
		if err := w.AddDeletedSubscription(ctx, mbox.Name, mboxID); err != nil {
			errs = append(errs, fmt.Errorf("failed to add deleted subscription: %w", err))
		}
	}

	{
		query := fmt.Sprintf("DROP TABLE `%v`", v1.MailboxMessageTableName(mbox.ID))
		if _, err = utils.ExecQuery(ctx, w.qw, query); err != nil {
			errs = append(errs, fmt.Errorf("failed to drop message table: %w", err))
		}
	}
	{
		query := fmt.Sprintf("DELETE FROM %v WHERE `%v` = ?",
			v1.MailboxesTableName,
			v1.MailboxesFieldRemoteID)

		if _, err = utils.ExecQuery(ctx, w.qw, query, mboxID); err != nil {
			errs = append(errs, fmt.Errorf("failed to delete mailbox record: %w", err))
		}
	}

	return errors.Join(errs...)
}

func (w writeOps) AddMessagesToMailbox(
	ctx context.Context,
	mboxID imap.InternalMailboxID,
	messageIDs []db.MessageIDPair,
) ([]db.UIDWithFlags, error) {
	if len(messageIDs) == 0 {
		return nil, nil
	}

	modSeq, err := w.allocateModSeq(ctx)
	if err != nil {
		return nil, err
	}

	for _, chunk := range xslices.Chunk(messageIDs, db.ChunkLimit/3) {
		// Insert into Mailbox table.
		{
			query := fmt.Sprintf(
				"INSERT INTO %v (`%v`, `%v`, `%v`) VALUES %v",
				v1.MailboxMessageTableName(mboxID),
				v1.MailboxMessagesFieldMessageID,
				v1.MailboxMessagesFieldMessageRemoteID,
				v4.MailboxMessagesFieldModSeq,
				strings.Join(xslices.Repeat("(?,?,?)", len(chunk)), ","),
			)

			args := make([]any, 0, 3*len(chunk))

			for _, id := range chunk {
				args = append(args, id.InternalID, id.RemoteID, modSeq)
			}

			if _, err := utils.ExecQuery(ctx, w.qw, query, args...); err != nil {
				return nil, err
			}
		}

		// Insert into Message To Mailbox table.
		{
			query := fmt.Sprintf(
				"INSERT INTO %v (`%v`, `%v`) VALUES %v",
				v1.MessageToMailboxTableName,
				v1.MessageToMailboxFieldMessageID,
				v1.MessageToMailboxFieldMailboxID,
				strings.Join(xslices.Repeat("(?,?)", len(chunk)), ","),
			)

			args := make([]any, 0, 2*len(chunk))

			for _, id := range chunk {
				args = append(args, id.InternalID, mboxID)
			}

			if _, err := utils.ExecQuery(ctx, w.qw, query, args...); err != nil {
				return nil, err
			}
		}
	}

	if err := w.raiseHighestModSeq(ctx, modSeq, mboxID); err != nil {
		return nil, err
	}

	return w.GetMailboxMessageUIDsWithFlagsAfterAddOrUIDBump(ctx, mboxID, xslices.Map(messageIDs, func(t db.MessageIDPair) imap.InternalMessageID {
		return t.InternalID
	}))
}

func (w writeOps) RemoveMessagesFromMailbox(
	ctx context.Context,
	mboxID imap.InternalMailboxID,
	messageIDs []imap.InternalMessageID,
) (imap.ModSeq, error) {
	type removed struct {
		messageID imap.InternalMessageID
		uid       imap.UID
	}

	var present []removed

	for _, chunk := range xslices.Chunk(messageIDs, db.ChunkLimit) {
		query := fmt.Sprintf(
			"SELECT `%v`, `%v` FROM %v WHERE `%v` IN (%v)",
			v1.MailboxMessagesFieldMessageID,
			v1.MailboxMessagesFieldUID,
			v1.MailboxMessageTableName(mboxID),
			v1.MailboxMessagesFieldMessageID,
			utils.GenSQLIn(len(chunk)),
		)

		rows, err := utils.MapQueryRowsFn(ctx, w.qw, query, func(scanner utils.RowScanner) (removed, error) {
			var r removed

			err := scanner.Scan(&r.messageID, &r.uid)

			return r, err
		}, utils.MapSliceToAny(chunk)...)
		if err != nil {
			return 0, err
		}

		present = append(present, rows...)
	}

	if len(present) == 0 {
		return 0, nil
	}

	modSeq, err := w.allocateModSeq(ctx)
	if err != nil {
		return 0, err
	}

	// Record the removed messages so that clients can learn about the expunge later on.
	for _, chunk := range xslices.Chunk(present, db.ChunkLimit/3) {
		query := fmt.Sprintf(
			"INSERT OR REPLACE INTO %v (`%v`, `%v`, `%v`) VALUES %v",
			v4.MailboxExpungedTableName,
			v4.MailboxExpungedFieldMailboxID,
			v4.MailboxExpungedFieldUID,
			v4.MailboxExpungedFieldModSeq,
			strings.Join(xslices.Repeat("(?,?,?)", len(chunk)), ","),
		)

		args := make([]any, 0, 3*len(chunk))

		for _, r := range chunk {
			args = append(args, mboxID, r.uid, modSeq)
		}

		if _, err := utils.ExecQuery(ctx, w.qw, query, args...); err != nil {
			return 0, err
		}
	}

	for _, chunk := range xslices.Chunk(present, db.ChunkLimit) {
		ids := xslices.Map(chunk, func(r removed) imap.InternalMessageID {
			return r.messageID
		})

		// Delete from mailbox table.
		{
			query := fmt.Sprintf(
				"DELETE FROM %v WHERE `%v` IN (%v)",
				v1.MailboxMessageTableName(mboxID),
				v1.MailboxMessagesFieldMessageID,
				utils.GenSQLIn(len(ids)),
			)

			if _, err := utils.ExecQuery(ctx, w.qw, query, utils.MapSliceToAny(ids)...); err != nil {
				return 0, err
			}
		}

		// Delete from message to mailbox table.
		{
			query := fmt.Sprintf(
				"DELETE FROM %v WHERE `%v` IN (%v) AND `%v` =?",
				v1.MessageToMailboxTableName,
				v1.MailboxMessagesFieldMessageID,
				utils.GenSQLIn(len(ids)),
				v1.MessageToMailboxFieldMailboxID,
			)

			if _, err := utils.ExecQuery(ctx, w.qw, query, append(utils.MapSliceToAny(ids), mboxID)...); err != nil {
				return 0, err
			}
		}
	}

	if err := w.raiseHighestModSeq(ctx, modSeq, mboxID); err != nil {
		return 0, err
	}

	return modSeq, nil
}

func (w writeOps) ClearRecentFlagInMailboxOnMessage(ctx context.Context, mboxID imap.InternalMailboxID, messageID imap.InternalMessageID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = FALSE WHERE `%v` = ?",
		v1.MailboxMessageTableName(mboxID),
		v1.MailboxMessagesFieldRecent,
		v1.MailboxMessagesFieldMessageID,
	)

	_, err := utils.ExecQuery(ctx, w.qw, query, messageID)

	return err
}

func (w writeOps) ClearRecentFlagsInMailbox(ctx context.Context, mboxID imap.InternalMailboxID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = FALSE WHERE `%v` = TRUE",
		v1.MailboxMessageTableName(mboxID),
		v1.MailboxMessagesFieldRecent,
		v1.MailboxMessagesFieldRecent,
	)

	_, err := utils.ExecQuery(ctx, w.qw, query)

	return err
}

func (w writeOps) CreateMailboxIfNotExists(ctx context.Context, mbox imap.Mailbox, delimiter string, uidValidity imap.UID) error {
	_, err := w.GetOrCreateMailboxAlt(ctx, mbox, delimiter, uidValidity)

	return err
}

func (w writeOps) SetMailboxMessagesDeletedFlag(
	ctx context.Context,
	mboxID imap.InternalMailboxID,
	messageIDs []imap.InternalMessageID,
	deleted bool,
) (imap.ModSeq, db.MailboxMessageIDs, error) {
	var changed []imap.InternalMessageID

	// Only the messages whose flag differs are modified.
	for _, chunk := range xslices.Chunk(messageIDs, db.ChunkLimit) {
		query := fmt.Sprintf(
			"SELECT `%v` FROM %v WHERE `%v` IN (%v) AND `%v` != ?",
			v1.MailboxMessagesFieldMessageID,
			v1.MailboxMessageTableName(mboxID),
			v1.MailboxMessagesFieldMessageID,
			utils.GenSQLIn(len(chunk)),
			v1.MailboxMessagesFieldDeleted,
		)

		ids, err := utils.MapQueryRows[imap.InternalMessageID](ctx, w.qw, query, append(utils.MapSliceToAny(chunk), deleted)...)
		if err != nil {
			return 0, nil, err
		}

		changed = append(changed, ids...)
	}

	changed = uniqueMessageIDs(changed)

	if len(changed) == 0 {
		return 0, nil, nil
	}

	modSeq, err := w.allocateModSeq(ctx)
	if err != nil {
		return 0, nil, err
	}

	for _, chunk := range xslices.Chunk(changed, db.ChunkLimit) {
		query := fmt.Sprintf(
			"UPDATE %v SET `%v` = ?, `%v` = ? WHERE `%v` IN (%v)",
			v1.MailboxMessageTableName(mboxID),
			v1.MailboxMessagesFieldDeleted,
			v4.MailboxMessagesFieldModSeq,
			v1.MailboxMessagesFieldMessageID,
			utils.GenSQLIn(len(chunk)),
		)

		args := make([]any, 0, len(chunk)+2)
		args = append(args, deleted, modSeq)
		args = append(args, utils.MapSliceToAny(chunk)...)

		if _, err := utils.ExecQuery(ctx, w.qw, query, args...); err != nil {
			return 0, nil, err
		}
	}

	if err := w.raiseHighestModSeq(ctx, modSeq, mboxID); err != nil {
		return 0, nil, err
	}

	return modSeq, db.MailboxMessageIDs{mboxID: changed}, nil
}

func (w writeOps) SetMailboxSubscribed(ctx context.Context, mboxID imap.InternalMailboxID, subscribed bool) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = ? WHERE `%v` = ?",
		v1.MailboxesTableName,
		v1.MailboxesFieldSubscribed,
		v1.MailboxesFieldID,
	)

	_, err := utils.ExecQuery(ctx, w.qw, query, subscribed, mboxID)
	return err
}

func (w writeOps) UpdateRemoteMailboxID(ctx context.Context, mboxID imap.InternalMailboxID, remoteID imap.MailboxID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = ? WHERE `%v` = ?",
		v1.MailboxesTableName,
		v1.MailboxesFieldRemoteID,
		v1.MailboxesFieldID,
	)

	err := utils.ExecQueryAndCheckUpdatedNotZero(ctx, w.qw, query, remoteID, mboxID)
	return utils.MapLabelsUniqueConstraintError(
		ctx, w, v1.MailboxesTableName, v1.MailboxesFieldRemoteID, v1.MailboxesFieldName, remoteID, "", err,
	)
}

func (w writeOps) SetMailboxUIDValidity(ctx context.Context, mboxID imap.InternalMailboxID, uidValidity imap.UID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = ? WHERE `%v` = ?",
		v1.MailboxesTableName,
		v1.MailboxesFieldUIDValidity,
		v1.MailboxesFieldID,
	)

	return utils.ExecQueryAndCheckUpdatedNotZero(ctx, w.qw, query, uidValidity, mboxID)
}

func (w writeOps) CreateMessages(ctx context.Context, reqs ...*db.CreateMessageReq) error {
	for _, chunk := range xslices.Chunk(reqs, db.ChunkLimit) {
		createMessageQuery := fmt.Sprintf(
			"INSERT INTO %v (`%v`, `%v`, `%v`, `%v`, `%v`, `%v`, `%v`) VALUES %v",
			v1.MessagesTableName,
			v1.MessagesFieldID,
			v1.MessagesFieldRemoteID,
			v1.MessagesFieldDate,
			v1.MessagesFieldSize,
			v1.MessagesFieldBody,
			v1.MessagesFieldBodyStructure,
			v1.MessagesFieldEnvelope,
			strings.Join(xslices.Repeat("(?,?,?,?,?,?,?)", len(chunk)), ","),
		)

		args := make([]any, 0, len(chunk)*6)
		flagArgs := make([]any, 0, len(chunk)*2)

		for _, req := range chunk {
			args = append(args,
				req.InternalID,
				req.Message.ID,
				req.Message.Date,
				req.LiteralSize,
				req.Body,
				req.Structure,
				req.Envelope)

			for _, f := range req.Message.Flags.ToSliceUnsorted() {
				flagArgs = append(flagArgs, req.InternalID, f)
			}
		}

		if _, err := utils.ExecQuery(ctx, w.qw, createMessageQuery, args...); err != nil {
			return err
		}

		for _, chunk := range xslices.Chunk(flagArgs, db.ChunkLimit) {
			createFlagsQuery := fmt.Sprintf(
				"INSERT INTO %v (`%v`, `%v`) VALUES %v",
				v1.MessageFlagsTableName,
				v1.MessageFlagsFieldMessageID,
				v1.MessageFlagsFieldValue,
				strings.Join(xslices.Repeat("(?,?)", len(chunk)/2), ","),
			)

			if _, err := utils.ExecQuery(ctx, w.qw, createFlagsQuery, chunk...); err != nil {
				return err
			}
		}
	}

	return nil
}

func (w writeOps) CreateMessageAndAddToMailbox(ctx context.Context, mbox imap.InternalMailboxID, req *db.CreateMessageReq) (imap.UID, imap.FlagSet, imap.ModSeq, error) {
	createMessageQuery := fmt.Sprintf(
		"INSERT INTO %v (`%v`, `%v`, `%v`, `%v`, `%v`, `%v`, `%v`) VALUES (?,?,?,?,?,?,?)",
		v1.MessagesTableName,
		v1.MessagesFieldID,
		v1.MessagesFieldRemoteID,
		v1.MessagesFieldDate,
		v1.MessagesFieldSize,
		v1.MessagesFieldBody,
		v1.MessagesFieldBodyStructure,
		v1.MessagesFieldEnvelope,
	)

	if _, err := utils.ExecQuery(
		ctx, w.qw,
		createMessageQuery,
		req.InternalID,
		req.Message.ID,
		req.Message.Date,
		req.LiteralSize,
		req.Body,
		req.Structure,
		req.Envelope,
	); err != nil {
		return 0, imap.FlagSet{}, 0, err
	}

	if req.Message.Flags.Len() != 0 {
		createFlagsQuery := fmt.Sprintf(
			"INSERT INTO %v (`%v`, `%v`) VALUES %v",
			v1.MessageFlagsTableName,
			v1.MessageFlagsFieldMessageID,
			v1.MessageFlagsFieldValue,
			strings.Join(xslices.Repeat("(?, ?)", req.Message.Flags.Len()), ","),
		)

		args := make([]any, 0, req.Message.Flags.Len()*2)
		for _, f := range req.Message.Flags.ToSliceUnsorted() {
			args = append(args, req.InternalID, f)
		}

		if _, err := utils.ExecQuery(ctx, w.qw, createFlagsQuery, args...); err != nil {
			return 0, imap.FlagSet{}, 0, err
		}
	}

	{
		query := fmt.Sprintf(
			"INSERT INTO %v (`%v`, `%v`) VALUES (?,?)",
			v1.MessageToMailboxTableName,
			v1.MessageToMailboxFieldMessageID,
			v1.MessageToMailboxFieldMailboxID,
		)

		if _, err := utils.ExecQuery(ctx, w.qw, query, req.InternalID, mbox); err != nil {
			return 0, imap.FlagSet{}, 0, err
		}
	}

	modSeq, err := w.allocateModSeq(ctx)
	if err != nil {
		return 0, imap.FlagSet{}, 0, err
	}

	addToMboxQuery := fmt.Sprintf(
		"INSERT INTO %v (`%v`, `%v`, `%v`) VALUES (?,?,?) RETURNING `%v`",
		v1.MailboxMessageTableName(mbox),
		v1.MailboxMessagesFieldMessageID,
		v1.MailboxMessagesFieldMessageRemoteID,
		v4.MailboxMessagesFieldModSeq,
		v1.MailboxMessagesFieldUID,
	)

	mboxUID, err := utils.MapQueryRow[imap.UID](ctx, w.qw, addToMboxQuery, req.InternalID, req.Message.ID, modSeq)
	if err != nil {
		return 0, imap.FlagSet{}, 0, err
	}

	if err := w.raiseHighestModSeq(ctx, modSeq, mbox); err != nil {
		return 0, imap.FlagSet{}, 0, err
	}

	flags := req.Message.Flags.Add(imap.FlagRecent)

	return mboxUID, flags, modSeq, nil
}

func (w writeOps) MarkMessageAsDeleted(ctx context.Context, id imap.InternalMessageID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = TRUE WHERE `%v` = ?",
		v1.MessagesTableName,
		v1.MessagesFieldDeleted,
		v1.MessagesFieldID,
	)

	_, err := utils.ExecQuery(ctx, w.qw, query, id)

	return err
}

func (w writeOps) MarkMessageAsDeletedAndAssignRandomRemoteID(ctx context.Context, id imap.InternalMessageID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = TRUE, `%v` = ? WHERE `%v` = ?",
		v1.MessagesTableName,
		v1.MessagesFieldDeleted,
		v1.MessagesFieldRemoteID,
		v1.MessagesFieldID,
	)

	randomID := imap.MessageID(fmt.Sprintf("DELETED-%v", imap.NewInternalMessageID()))

	_, err := utils.ExecQuery(ctx, w.qw, query, randomID, id)

	return err
}

func (w writeOps) MarkMessageAsDeletedWithRemoteID(ctx context.Context, id imap.MessageID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = TRUE WHERE `%v` = ?",
		v1.MessagesTableName,
		v1.MessagesFieldDeleted,
		v1.MessagesFieldRemoteID,
	)

	_, err := utils.ExecQuery(ctx, w.qw, query, id)

	return err
}

func (w writeOps) DeleteMessages(ctx context.Context, ids []imap.InternalMessageID) error {
	for _, chunk := range xslices.Chunk(ids, db.ChunkLimit) {
		query := fmt.Sprintf(
			"DELETE FROM %v WHERE `%v` IN (%v)",
			v1.MessagesTableName,
			v1.MessagesFieldID,
			utils.GenSQLIn(len(chunk)),
		)

		if _, err := utils.ExecQuery(ctx, w.qw, query, utils.MapSliceToAny(chunk)...); err != nil {
			return err
		}
	}

	return nil
}

func (w writeOps) UpdateRemoteMessageID(ctx context.Context, internalID imap.InternalMessageID, remoteID imap.MessageID) error {
	query := fmt.Sprintf(
		"UPDATE %v SET `%v` = ? WHERE `%v` = ?",
		v1.MessagesTableName,
		v1.MessagesFieldRemoteID,
		v1.MessagesFieldID,
	)

	return utils.ExecQueryAndCheckUpdatedNotZero(ctx, w.qw, query, remoteID, internalID)
}

func (w writeOps) AddFlagToMessages(
	ctx context.Context,
	ids []imap.InternalMessageID,
	flag string,
) (imap.ModSeq, db.MailboxMessageIDs, error) {
	var changed []imap.InternalMessageID

	for _, chunk := range xslices.Chunk(ids, db.ChunkLimit/2) {
		changedInChunk, err := w.insertMessageFlags(ctx, chunk, []string{flag})
		if err != nil {
			return 0, nil, err
		}

		changed = append(changed, changedInChunk...)
	}

	return w.bumpMessages(ctx, changed)
}

func (w writeOps) RemoveFlagFromMessages(
	ctx context.Context,
	ids []imap.InternalMessageID,
	flag string,
) (imap.ModSeq, db.MailboxMessageIDs, error) {
	var changed []imap.InternalMessageID

	for _, chunk := range xslices.Chunk(ids, db.ChunkLimit) {
		query := fmt.Sprintf(
			"DELETE FROM %v WHERE `%v` IN (%v) AND `%v` = ? RETURNING `%v`",
			v1.MessageFlagsTableName,
			v1.MessageFlagsFieldMessageID,
			utils.GenSQLIn(len(chunk)),
			v1.MessageFlagsFieldValue,
			v1.MessageFlagsFieldMessageID,
		)

		removed, err := utils.MapQueryRows[imap.InternalMessageID](ctx, w.qw, query, append(utils.MapSliceToAny(chunk), flag)...)
		if err != nil {
			return 0, nil, err
		}

		changed = append(changed, removed...)
	}

	return w.bumpMessages(ctx, changed)
}

func (w writeOps) SetFlagsOnMessages(
	ctx context.Context,
	ids []imap.InternalMessageID,
	flags imap.FlagSet,
) (imap.ModSeq, db.MailboxMessageIDs, error) {
	// GODT-2522: can silently ignore duplicates with INSERT OR IGNORE INTO ... if constraint exists.
	flagSlice := flags.ToSliceUnsorted()

	var changed []imap.InternalMessageID

	for _, chunk := range xslices.Chunk(ids, db.ChunkLimit/2) {
		// Remove all flags that are not part of the new set.
		{
			query := fmt.Sprintf(
				"DELETE FROM %v WHERE `%v` IN (%v)",
				v1.MessageFlagsTableName,
				v1.MessageFlagsFieldMessageID,
				utils.GenSQLIn(len(chunk)),
			)

			args := utils.MapSliceToAny(chunk)

			if len(flagSlice) != 0 {
				query += fmt.Sprintf(" AND `%v` NOT IN (%v)", v1.MessageFlagsFieldValue, utils.GenSQLIn(len(flagSlice)))
				args = append(args, utils.MapSliceToAny(flagSlice)...)
			}

			query += fmt.Sprintf(" RETURNING `%v`", v1.MessageFlagsFieldMessageID)

			removed, err := utils.MapQueryRows[imap.InternalMessageID](ctx, w.qw, query, args...)
			if err != nil {
				return 0, nil, err
			}

			changed = append(changed, removed...)
		}

		// Add the flags that are missing.
		if len(flagSlice) != 0 {
			added, err := w.insertMessageFlags(ctx, chunk, flagSlice)
			if err != nil {
				return 0, nil, err
			}

			changed = append(changed, added...)
		}
	}

	return w.bumpMessages(ctx, changed)
}

// insertMessageFlags adds each of the flags to each of the messages and returns the messages for which at least one
// flag was not yet set.
func (w writeOps) insertMessageFlags(
	ctx context.Context,
	ids []imap.InternalMessageID,
	flags []string,
) ([]imap.InternalMessageID, error) {
	type pair struct {
		id   imap.InternalMessageID
		flag string
	}

	pairs := make([]pair, 0, len(ids)*len(flags))

	for _, id := range ids {
		for _, flag := range flags {
			pairs = append(pairs, pair{id: id, flag: flag})
		}
	}

	var added []imap.InternalMessageID

	for _, chunk := range xslices.Chunk(pairs, db.ChunkLimit/2) {
		query := fmt.Sprintf(
			"INSERT OR IGNORE INTO %v (`%v`, `%v`) VALUES %v RETURNING `%v`",
			v1.MessageFlagsTableName,
			v1.MessageFlagsFieldMessageID,
			v1.MessageFlagsFieldValue,
			strings.Join(xslices.Repeat("(?,?)", len(chunk)), ","),
			v1.MessageFlagsFieldMessageID,
		)

		args := make([]any, 0, len(chunk)*2)

		for _, p := range chunk {
			args = append(args, p.id, p.flag)
		}

		inserted, err := utils.MapQueryRows[imap.InternalMessageID](ctx, w.qw, query, args...)
		if err != nil {
			return nil, err
		}

		added = append(added, inserted...)
	}

	return added, nil
}

func (w writeOps) AddDeletedSubscription(ctx context.Context, mboxName string, mboxID imap.MailboxID) error {
	updateQuery := fmt.Sprintf(
		"UPDATE %v SET `%v` = ? WHERE `%v` = ?",
		v1.DeletedSubscriptionsTableName,
		v1.DeletedSubscriptionsFieldRemoteID,
		v1.DeletedSubscriptionsFieldName,
	)

	count, err := utils.ExecQuery(ctx, w.qw, updateQuery, mboxID, mboxName)
	if err != nil {
		return err
	}

	if count == 0 {
		createQuery := fmt.Sprintf(
			"INSERT INTO %v (`%v`, `%v`) VALUES (?, ?)",
			v1.DeletedSubscriptionsTableName,
			v1.DeletedSubscriptionsFieldName,
			v1.DeletedSubscriptionsFieldRemoteID,
		)

		if _, err := utils.ExecQuery(ctx, w.qw, createQuery, mboxName, mboxID); err != nil {
			return err
		}
	}

	return nil
}

func (w writeOps) RemoveDeletedSubscriptionWithName(ctx context.Context, mboxName string) (int, error) {
	query := fmt.Sprintf(
		"DELETE FROM %v WHERE `%v` = ?",
		v1.DeletedSubscriptionsTableName,
		v1.DeletedSubscriptionsFieldName,
	)

	return utils.ExecQuery(ctx, w.qw, query, mboxName)
}

func (w writeOps) StoreConnectorSettings(ctx context.Context, settings string) error {
	query := fmt.Sprintf(
		"UPDATE `%v` SET `%v`=? WHERE `%v`=?",
		v2.ConnectorSettingsTableName,
		v2.ConnectorSettingsFieldValue,
		v2.ConnectorSettingsFieldID,
	)

	_, err := utils.ExecQuery(ctx, w.qw, query, settings, v2.ConnectorSettingsDefaultID)

	return err
}

func (w writeOps) AddFlagsToAllMailboxes(ctx context.Context, flags ...string) error {
	flagsJoined := strings.Join(xslices.Map(flags, func(s string) string {
		return "('" + s + "')"
	}), ",")

	queryInsert := fmt.Sprintf(
		"INSERT OR IGNORE INTO %v (`%v`, `%v`) SELECT `%v`,`value` FROM %v CROSS JOIN (WITH T(value) AS (VALUES %v) SELECT * FROM T)",
		v1.MailboxFlagsTableName,
		v1.MailboxFlagsFieldMailboxID,
		v1.MailboxFlagsFieldValue,
		v1.MailboxesFieldID,
		v1.MailboxesTableName,
		flagsJoined,
	)

	_, err := utils.ExecQuery(ctx, w.qw, queryInsert)

	return err
}

func (w writeOps) AddPermFlagsToAllMailboxes(ctx context.Context, flags ...string) error {
	flagsJoined := strings.Join(xslices.Map(flags, func(s string) string {
		return "('" + s + "')"
	}), ",")

	queryInsert := fmt.Sprintf(
		"INSERT OR IGNORE INTO %v (`%v`, `%v`) SELECT `%v`,`value` FROM %v CROSS JOIN (WITH T(value) AS (VALUES %v) SELECT * FROM T)",
		v1.MailboxPermFlagsTableName,
		v1.MailboxPermFlagsFieldMailboxID,
		v1.MailboxPermFlagsFieldValue,
		v1.MailboxesFieldID,
		v1.MailboxesTableName,
		flagsJoined,
	)

	_, err := utils.ExecQuery(ctx, w.qw, queryInsert)

	return err
}
