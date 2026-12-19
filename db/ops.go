package db

import "context"

type ReadOnly interface {
	MailboxReadOps
	MessageReadOps
	SubscriptionReadOps

	// GetConnectorSettings returns true if no previous setting was ever stored before.
	GetConnectorSettings(ctx context.Context) (string, bool, error)
}

type Transaction interface {
	ReadOnly
	MailboxWriteOps
	MessageWriteOps
	SubscriptionWriteOps

	StoreConnectorSettings(ctx context.Context, settings string) error

	// AfterCommit registers a function that is called after the transaction was committed successfully, in the order of
	// registration. It is called while the database is still locked for writing, so everything that has to be ordered
	// like the commits can be done in it. The function must not block, and must not use the database. It is not called
	// if the transaction is rolled back.
	AfterCommit(fn func())
}
