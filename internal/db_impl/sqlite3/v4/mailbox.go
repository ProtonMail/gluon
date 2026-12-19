package v4

import (
	"fmt"

	"github.com/ProtonMail/gluon/imap"
	v1 "github.com/ProtonMail/gluon/internal/db_impl/sqlite3/v1"
)

// CreateMailboxMessageTableQuery returns the query to create the message table of a mailbox. It is identical to the
// table created by v1 with the addition of the mod-sequence column.
func CreateMailboxMessageTableQuery(id imap.InternalMailboxID) string {
	tableName := v1.MailboxMessageTableName(id)

	return fmt.Sprintf("CREATE TABLE `%[1]v` ("+
		"`%[2]v` integer NOT NULL PRIMARY KEY AUTOINCREMENT, `%[3]v` bool NOT NULL DEFAULT false, `%[4]v` bool NOT NULL DEFAULT true, "+
		"`%[5]v` uuid NOT NULL UNIQUE, "+
		"`%[6]v` string NOT NULL UNIQUE, "+
		"`%[9]v` integer NOT NULL DEFAULT 1, "+
		"CONSTRAINT `%[1]v_message_id` FOREIGN KEY (`%[5]v`) REFERENCES `%[7]v` (`%[8]v`) ON DELETE SET NULL)",
		tableName,
		v1.MailboxMessagesFieldUID,
		v1.MailboxMessagesFieldDeleted,
		v1.MailboxMessagesFieldRecent,
		v1.MailboxMessagesFieldMessageID,
		v1.MailboxMessagesFieldMessageRemoteID,
		v1.MessagesTableName,
		v1.MessagesFieldID,
		MailboxMessagesFieldModSeq,
	)
}
