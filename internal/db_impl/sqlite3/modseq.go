package sqlite3

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/db_impl/sqlite3/utils"
	v1 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v1"
	v4 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v4"
	"github.com/bradenaw/juniper/xslices"
)

// allocateModSeq returns a new mod-sequence which is greater than all the ones handed out before. Writes are
// serialized, so every call within a transaction yields a distinct value.
func (w writeOps) allocateModSeq(ctx context.Context) (imap.ModSeq, error) {
	query := fmt.Sprintf(
		"UPDATE %[1]v SET `%[2]v` = `%[2]v` + 1 WHERE `%[3]v` = ? RETURNING `%[2]v`",
		v4.ModSeqCounterTableName,
		v4.ModSeqCounterFieldValue,
		v4.ModSeqCounterFieldID,
	)

	return utils.MapQueryRow[imap.ModSeq](ctx, w.qw, query, v4.ModSeqCounterID)
}

// raiseHighestModSeq raises the highest mod-sequence of each of the given mailboxes to at least the given value. All the
// mailboxes of a chunk are raised with a single statement.
func (w writeOps) raiseHighestModSeq(ctx context.Context, modSeq imap.ModSeq, mboxIDs ...imap.InternalMailboxID) error {
	for _, chunk := range xslices.Chunk(mboxIDs, db.ChunkLimit/2) {
		values := strings.TrimSuffix(strings.Repeat("(?, ?, 0), ", len(chunk)), ", ")

		query := fmt.Sprintf(
			"INSERT INTO %[1]v (`%[2]v`, `%[3]v`, `%[4]v`) VALUES %[5]v "+
				"ON CONFLICT (`%[2]v`) DO UPDATE SET `%[3]v` = MAX(`%[3]v`, excluded.`%[3]v`)",
			v4.MailboxModSeqTableName,
			v4.MailboxModSeqFieldMailboxID,
			v4.MailboxModSeqFieldHighestModSeq,
			v4.MailboxModSeqFieldExpungeFloorModSeq,
			values,
		)

		args := make([]any, 0, 2*len(chunk))

		for _, mboxID := range chunk {
			args = append(args, mboxID, modSeq)
		}

		if _, err := utils.ExecQuery(ctx, w.qw, query, args...); err != nil {
			return err
		}
	}

	return nil
}

// bumpMessages assigns a new mod-sequence to the given messages in all the mailboxes that contain them and raises the
// highest mod-sequence of those mailboxes. It returns the mod-sequence and the bumped messages per mailbox. It does
// nothing and returns 0 if no message is given.
func (w writeOps) bumpMessages(ctx context.Context, messageIDs []imap.InternalMessageID) (imap.ModSeq, db.MailboxMessageIDs, error) {
	messageIDs = uniqueMessageIDs(messageIDs)

	if len(messageIDs) == 0 {
		return 0, nil, nil
	}

	modSeq, err := w.allocateModSeq(ctx)
	if err != nil {
		return 0, nil, err
	}

	type mailboxMessage struct {
		mboxID    imap.InternalMailboxID
		messageID imap.InternalMessageID
	}

	byMailbox := make(db.MailboxMessageIDs)

	for _, chunk := range xslices.Chunk(messageIDs, db.ChunkLimit) {
		query := fmt.Sprintf(
			"SELECT `%v`, `%v` FROM %v WHERE `%v` IN (%v)",
			v1.MessageToMailboxFieldMailboxID,
			v1.MessageToMailboxFieldMessageID,
			v1.MessageToMailboxTableName,
			v1.MessageToMailboxFieldMessageID,
			utils.GenSQLIn(len(chunk)),
		)

		rows, err := utils.MapQueryRowsFn(ctx, w.qw, query, func(scanner utils.RowScanner) (mailboxMessage, error) {
			var r mailboxMessage

			err := scanner.Scan(&r.mboxID, &r.messageID)

			return r, err
		}, utils.MapSliceToAny(chunk)...)
		if err != nil {
			return 0, nil, err
		}

		for _, r := range rows {
			byMailbox[r.mboxID] = append(byMailbox[r.mboxID], r.messageID)
		}
	}

	mboxIDs := make([]imap.InternalMailboxID, 0, len(byMailbox))

	for mboxID, ids := range byMailbox {
		mboxIDs = append(mboxIDs, mboxID)

		for _, chunk := range xslices.Chunk(ids, db.ChunkLimit) {
			query := fmt.Sprintf(
				"UPDATE %v SET `%v` = ? WHERE `%v` IN (%v)",
				v1.MailboxMessageTableName(mboxID),
				v4.MailboxMessagesFieldModSeq,
				v1.MailboxMessagesFieldMessageID,
				utils.GenSQLIn(len(chunk)),
			)

			if _, err := utils.ExecQuery(ctx, w.qw, query, append([]any{modSeq}, utils.MapSliceToAny(chunk)...)...); err != nil {
				return 0, nil, err
			}
		}

	}

	if err := w.raiseHighestModSeq(ctx, modSeq, mboxIDs...); err != nil {
		return 0, nil, err
	}

	return modSeq, byMailbox, nil
}

func (w writeOps) PruneMailboxExpunged(ctx context.Context, keepPerMailbox int) error {
	if keepPerMailbox < 0 {
		keepPerMailbox = 0
	}

	mboxIDs, err := utils.MapQueryRows[imap.InternalMailboxID](ctx, w.qw, fmt.Sprintf(
		"SELECT DISTINCT `%v` FROM %v",
		v4.MailboxExpungedFieldMailboxID,
		v4.MailboxExpungedTableName,
	))
	if err != nil {
		return err
	}

	// The rows to prune are all except the newest ones. Rows with the same mod-sequence are ordered by their UID.
	prunedWhere := fmt.Sprintf(
		"WHERE `%[1]v` = ? AND `rowid` NOT IN (SELECT `rowid` FROM %[2]v WHERE `%[1]v` = ? ORDER BY `%[3]v` DESC, `%[4]v` DESC LIMIT ?)",
		v4.MailboxExpungedFieldMailboxID,
		v4.MailboxExpungedTableName,
		v4.MailboxExpungedFieldModSeq,
		v4.MailboxExpungedFieldUID,
	)

	highestPrunedQuery := fmt.Sprintf("SELECT MAX(`%v`) FROM %v %v", v4.MailboxExpungedFieldModSeq, v4.MailboxExpungedTableName, prunedWhere)
	deleteQuery := fmt.Sprintf("DELETE FROM %v %v", v4.MailboxExpungedTableName, prunedWhere)
	floorQuery := fmt.Sprintf(
		"UPDATE %[1]v SET `%[2]v` = MAX(`%[2]v`, ?) WHERE `%[3]v` = ?",
		v4.MailboxModSeqTableName,
		v4.MailboxModSeqFieldExpungeFloorModSeq,
		v4.MailboxModSeqFieldMailboxID,
	)

	for _, mboxID := range mboxIDs {
		highestPruned, err := utils.MapQueryRow[sql.NullInt64](ctx, w.qw, highestPrunedQuery, mboxID, mboxID, keepPerMailbox)
		if err != nil {
			return err
		}

		if !highestPruned.Valid {
			continue
		}

		if _, err := utils.ExecQuery(ctx, w.qw, deleteQuery, mboxID, mboxID, keepPerMailbox); err != nil {
			return err
		}

		if _, err := utils.ExecQuery(ctx, w.qw, floorQuery, highestPruned.Int64, mboxID); err != nil {
			return err
		}
	}

	return nil
}

func uniqueMessageIDs(ids []imap.InternalMessageID) []imap.InternalMessageID {
	if len(ids) < 2 {
		return ids
	}

	seen := make(map[imap.InternalMessageID]struct{}, len(ids))
	result := make([]imap.InternalMessageID, 0, len(ids))

	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}

		seen[id] = struct{}{}
		result = append(result, id)
	}

	return result
}
