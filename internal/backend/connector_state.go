package backend

import (
	"context"

	"github.com/ProtonMail/gluon/connector"
	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/internal/state"
)

type DBIMAPState struct {
	user   *user
	client db.Client
}

func NewDBIMAPState(client db.Client, user *user) *DBIMAPState {
	return &DBIMAPState{client: client, user: user}
}

func (d *DBIMAPState) Read(ctx context.Context, f func(context.Context, connector.IMAPStateRead) error) error {
	return d.client.Read(ctx, func(ctx context.Context, only db.ReadOnly) error {
		rd := DBIMAPStateRead{rd: only, delimiter: d.user.delimiter}

		return f(ctx, &rd)
	})
}

func (d *DBIMAPState) Write(ctx context.Context, f func(context.Context, connector.IMAPStateWrite) error) error {
	err := d.client.Write(ctx, func(ctx context.Context, tx db.Transaction) error {
		wr := DBIMAPStateWrite{
			DBIMAPStateRead: DBIMAPStateRead{rd: tx, delimiter: d.user.delimiter},
			tx:              tx,
			user:            d.user,
		}

		if err := f(ctx, &wr); err != nil {
			return err
		}

		d.user.queueStateUpdateAfterCommit(tx, state.NoStateID, wr.stateUpdates...)

		return nil
	})

	return err
}
