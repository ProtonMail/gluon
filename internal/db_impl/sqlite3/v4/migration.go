package v4

import (
	"context"
	"fmt"

	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/db_impl/sqlite3/utils"
	v1 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v1"
)

// Migration adds the tables and columns needed to track RFC 7162 mod-sequences.
//
// A failing migration causes the database to be deleted and all messages to be downloaded again, so this migration
// only adds tables and columns and skips everything that is already there instead of failing.
type Migration struct{}

func (m Migration) Run(ctx context.Context, tx utils.QueryWrapper, _ imap.UIDValidityGenerator) error {
	// Create the per-user counter.
	{
		query := fmt.Sprintf("CREATE TABLE `%[1]v` (`%[2]v` integer NOT NULL PRIMARY KEY CHECK (`%[2]v` = %[4]v), `%[3]v` integer NOT NULL)",
			ModSeqCounterTableName,
			ModSeqCounterFieldID,
			ModSeqCounterFieldValue,
			ModSeqCounterID,
		)

		if _, err := utils.ExecQuery(ctx, tx, query); err != nil {
			return fmt.Errorf("failed to create mod-sequence counter table: %w", err)
		}

		insert := fmt.Sprintf("INSERT INTO `%v` (`%v`, `%v`) VALUES (%v, 1)",
			ModSeqCounterTableName,
			ModSeqCounterFieldID,
			ModSeqCounterFieldValue,
			ModSeqCounterID,
		)

		if _, err := utils.ExecQuery(ctx, tx, insert); err != nil {
			return fmt.Errorf("failed to initialize mod-sequence counter: %w", err)
		}
	}

	// Create the per-mailbox highest mod-sequence table.
	{
		query := fmt.Sprintf("CREATE TABLE `%[1]v` (`%[2]v` integer NOT NULL PRIMARY KEY, "+
			"`%[3]v` integer NOT NULL, `%[4]v` integer NOT NULL DEFAULT 0, "+
			"CONSTRAINT `%[1]v_mailbox_id` FOREIGN KEY (`%[2]v`) REFERENCES `%[5]v` (`%[6]v`) ON DELETE CASCADE)",
			MailboxModSeqTableName,
			MailboxModSeqFieldMailboxID,
			MailboxModSeqFieldHighestModSeq,
			MailboxModSeqFieldExpungeFloorModSeq,
			v1.MailboxesTableName,
			v1.MailboxesFieldID,
		)

		if _, err := utils.ExecQuery(ctx, tx, query); err != nil {
			return fmt.Errorf("failed to create mailbox mod-sequence table: %w", err)
		}
	}

	// Create the expunge tombstone table.
	{
		query := fmt.Sprintf("CREATE TABLE `%[1]v` (`%[2]v` integer NOT NULL, `%[3]v` integer NOT NULL, `%[4]v` integer NOT NULL, "+
			"PRIMARY KEY (`%[2]v`, `%[3]v`), "+
			"CONSTRAINT `%[1]v_mailbox_id` FOREIGN KEY (`%[2]v`) REFERENCES `%[5]v` (`%[6]v`) ON DELETE CASCADE)",
			MailboxExpungedTableName,
			MailboxExpungedFieldMailboxID,
			MailboxExpungedFieldUID,
			MailboxExpungedFieldModSeq,
			v1.MailboxesTableName,
			v1.MailboxesFieldID,
		)

		if _, err := utils.ExecQuery(ctx, tx, query); err != nil {
			return fmt.Errorf("failed to create mailbox expunged table: %w", err)
		}

		index := fmt.Sprintf("CREATE INDEX `%[1]v_modseq_idx` ON `%[1]v` (`%[2]v`, `%[3]v`)",
			MailboxExpungedTableName,
			MailboxExpungedFieldMailboxID,
			MailboxExpungedFieldModSeq,
		)

		if _, err := utils.ExecQuery(ctx, tx, index); err != nil {
			return fmt.Errorf("failed to create mailbox expunged index: %w", err)
		}
	}

	// Initialize the existing mailboxes.
	mboxIDs, err := utils.MapQueryRows[imap.InternalMailboxID](
		ctx, tx,
		fmt.Sprintf("SELECT `%v` FROM `%v`", v1.MailboxesFieldID, v1.MailboxesTableName),
	)
	if err != nil {
		return fmt.Errorf("failed to load mailboxes: %w", err)
	}

	for _, mboxID := range mboxIDs {
		insert := fmt.Sprintf("INSERT INTO `%v` (`%v`, `%v`, `%v`) VALUES (?, 1, 0)",
			MailboxModSeqTableName,
			MailboxModSeqFieldMailboxID,
			MailboxModSeqFieldHighestModSeq,
			MailboxModSeqFieldExpungeFloorModSeq,
		)

		if _, err := utils.ExecQuery(ctx, tx, insert, mboxID); err != nil {
			return fmt.Errorf("failed to initialize mod-sequence of mailbox %v: %w", mboxID, err)
		}

		if err := addModSeqColumn(ctx, tx, mboxID); err != nil {
			return err
		}
	}

	return nil
}

// addModSeqColumn adds the mod-sequence column to the message table of the given mailbox. Tables that already have the
// column are skipped. A mailbox without a message table gets an empty one, as the code that bumps mod-sequences writes
// to the table of every mailbox that contains a message.
func addModSeqColumn(ctx context.Context, tx utils.QueryWrapper, mboxID imap.InternalMailboxID) error {
	tableName := v1.MailboxMessageTableName(mboxID)

	tableExists, err := utils.QueryExists(ctx, tx,
		"SELECT 1 FROM sqlite_master WHERE `type` = 'table' AND `name` = ? LIMIT 1", tableName)
	if err != nil {
		return fmt.Errorf("failed to check message table of mailbox %v: %w", mboxID, err)
	}

	if !tableExists {
		if _, err := utils.ExecQuery(ctx, tx, CreateMailboxMessageTableQuery(mboxID)); err != nil {
			return fmt.Errorf("failed to create missing message table of mailbox %v: %w", mboxID, err)
		}

		return nil
	}

	columnExists, err := utils.QueryExists(ctx, tx,
		"SELECT 1 FROM pragma_table_info(?) WHERE `name` = ? LIMIT 1", tableName, MailboxMessagesFieldModSeq)
	if err != nil {
		return fmt.Errorf("failed to check columns of mailbox %v: %w", mboxID, err)
	}

	if columnExists {
		return nil
	}

	query := fmt.Sprintf("ALTER TABLE `%v` ADD COLUMN `%v` integer NOT NULL DEFAULT 1", tableName, MailboxMessagesFieldModSeq)

	if _, err := utils.ExecQuery(ctx, tx, query); err != nil {
		return fmt.Errorf("failed to add mod-sequence column to mailbox %v: %w", mboxID, err)
	}

	return nil
}
