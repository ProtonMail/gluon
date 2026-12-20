package sqlite3

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/db"
	"github.com/stretchr/testify/require"
)

func TestAfterCommit(t *testing.T) {
	client := newModSeqTestClient(t, t.TempDir())

	defer func() { require.NoError(t, client.Close()) }()

	t.Run("called in order after the commit", func(t *testing.T) {
		var calls []int

		require.NoError(t, client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
			tx.AfterCommit(func() { calls = append(calls, 1) })
			tx.AfterCommit(func() { calls = append(calls, 2) })

			require.Empty(t, calls)

			return nil
		}))

		require.Equal(t, []int{1, 2}, calls)
	})

	t.Run("not called after a rollback", func(t *testing.T) {
		errRollback := errors.New("rollback")
		called := false

		err := client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
			tx.AfterCommit(func() { called = true })

			return errRollback
		})

		require.ErrorIs(t, err, errRollback)
		require.False(t, called)
	})

	t.Run("called while the database is still locked", func(t *testing.T) {
		var order []string

		started := make(chan struct{})
		done := make(chan struct{})

		go func() {
			defer close(done)

			<-started

			// This write has to wait until the first transaction and its hooks are finished.
			_ = client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
				order = append(order, "second")

				return nil
			})
		}()

		require.NoError(t, client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
			tx.AfterCommit(func() {
				close(started)

				time.Sleep(100 * time.Millisecond)

				order = append(order, "hook")
			})

			return nil
		}))

		<-done

		require.Equal(t, []string{"hook", "second"}, order)
	})

	t.Run("hooks of different transactions do not mix", func(t *testing.T) {
		var calls []string

		require.NoError(t, client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
			tx.AfterCommit(func() { calls = append(calls, "first") })

			return nil
		}))
		require.NoError(t, client.Write(context.Background(), func(ctx context.Context, tx db.Transaction) error {
			return nil
		}))

		require.Equal(t, []string{"first"}, calls)
	})
}
