package v4

const ModSeqCounterTableName = "modseq_counter"
const ModSeqCounterFieldID = "id"
const ModSeqCounterFieldValue = "value"

// ModSeqCounterID is the id of the one and only row in the counter table.
const ModSeqCounterID = 0

const MailboxModSeqTableName = "mailbox_modseq"
const MailboxModSeqFieldMailboxID = "mailbox_id"
const MailboxModSeqFieldHighestModSeq = "highest_modseq"
const MailboxModSeqFieldExpungeFloorModSeq = "expunge_floor_modseq"

const MailboxExpungedTableName = "mailbox_expunged"
const MailboxExpungedFieldMailboxID = "mailbox_id"
const MailboxExpungedFieldUID = "uid"
const MailboxExpungedFieldModSeq = "modseq"

// MailboxMessagesFieldModSeq is the mod-sequence column of the per-mailbox message tables.
const MailboxMessagesFieldModSeq = "modseq"
