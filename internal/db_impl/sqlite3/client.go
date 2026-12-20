package sqlite3

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/db_impl/sqlite3/utils"
	"github.com/ProtonMail/gluon/observability"
	"github.com/ProtonMail/gluon/observability/metrics"
	"github.com/google/uuid"
	_ "github.com/mattn/go-sqlite3"
	"github.com/sirupsen/logrus"
)

type Client struct {
	db    *sql.DB
	lock  sync.RWMutex
	debug bool
	trace bool
}

func NewClient(dir string, userID string, debug, trace bool) (*Client, bool, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}

	path := getDatabasePath(dir, userID)

	// Check if the database already exists.
	exists, err := pathExists(path)
	if err != nil {
		return nil, false, err
	}

	client, err := sql.Open("sqlite3", getDatabaseConn(dir, userID, path))
	if err != nil {
		return nil, false, err
	}

	return &Client{db: client, debug: debug, trace: trace}, !exists, nil
}

func (c *Client) Init(ctx context.Context, generator imap.UIDValidityGenerator) error {
	if _, err := c.db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("failed to enable db pragma: %w", err)
	}

	if _, err := c.db.ExecContext(ctx, "PRAGMA journal_mode = WAL"); err != nil {
		return fmt.Errorf("failed to enable db pragma: %w", err)
	}

	return c.wrapTx(ctx, func(ctx context.Context, tx *sql.Tx, entry *logrus.Entry) error {
		entry.Debugf("Running database migrations")
		var qw utils.QueryWrapper = &utils.TXWrapper{
			TX: tx,
		}

		if c.debug {
			qw = &utils.DebugQueryWrapper{
				QW:    qw,
				Entry: entry,
			}
		}

		if err := RunMigrations(ctx, qw, generator); err != nil {
			return err
		}

		return nil
	})
}

func (c *Client) Read(ctx context.Context, op func(context.Context, db.ReadOnly) error) error {
	c.lock.RLock()
	defer c.lock.RUnlock()

	rdID := uuid.NewString()

	if c.debug {
		logrus.Debugf("Begin Read %v", rdID)
		defer logrus.Debugf("End Read %v", rdID)
	}

	entry := logrus.WithField("rd", rdID)

	var qw utils.QueryWrapper = &utils.DBWrapper{
		DB: c.db,
	}

	if c.debug {
		qw = &utils.DebugQueryWrapper{
			Entry: entry,
			QW:    qw,
		}
	}

	var ops db.ReadOnly = &readOps{qw: qw}

	if c.trace {
		ops = &utils.ReadTracer{RD: ops, Entry: entry}
	}

	if err := op(ctx, ops); err != nil {
		return err
	}

	return nil
}

func (c *Client) Write(ctx context.Context, op func(context.Context, db.Transaction) error) error {
	var hooks commitHooks

	return c.wrapTxAndRunHooks(ctx, hooks.run, func(ctx context.Context, tx *sql.Tx, entry *logrus.Entry) error {

		var qw utils.QueryWrapper = &utils.TXWrapper{
			TX: tx,
		}

		if c.debug {
			qw = &utils.DebugQueryWrapper{
				QW:    qw,
				Entry: entry,
			}
		}

		var transaction db.Transaction = &writeOps{
			readOps: readOps{
				qw: qw,
			},
			qw:    qw,
			hooks: &hooks,
		}

		if c.trace {
			transaction = &utils.WriteTracer{TX: transaction, ReadTracer: utils.ReadTracer{RD: transaction, Entry: entry}}
		}

		return op(ctx, transaction)
	})
}

func (c *Client) wrapTx(ctx context.Context, op func(context.Context, *sql.Tx, *logrus.Entry) error) error {
	return c.wrapTxAndRunHooks(ctx, nil, op)
}

// wrapTxAndRunHooks runs the operation in a transaction. After the transaction was committed successfully, but before
// the write lock is released, afterCommit is called if it is not nil.
func (c *Client) wrapTxAndRunHooks(
	ctx context.Context,
	afterCommit func(),
	op func(context.Context, *sql.Tx, *logrus.Entry) error,
) error {
	c.lock.Lock()
	defer c.lock.Unlock()

	var entry *logrus.Entry

	if c.debug {
		entry = logrus.WithField("tx", uuid.NewString())
	} else {
		entry = logrus.WithField("tx", "tx")
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	if c.debug {
		entry.Debugf("Begin Transaction")
	}

	committed := false

	defer func() {
		if v := recover(); v != nil {
			if c.debug {
				entry.Debugf("Panic during Transaction")
			}

			// Nothing to roll back if a panic occurs in the code that runs after the commit.
			if committed {
				panic(v)
			}

			if err := tx.Rollback(); err != nil {
				panic(fmt.Errorf("rolling back while recovering (%v): %w", v, err))
			}

			panic(v)
		}
	}()

	if err := op(ctx, tx, entry); err != nil {
		if c.debug {
			entry.Debugf("Rolling back Transaction")
		}

		if rerr := tx.Rollback(); rerr != nil {
			return fmt.Errorf("rolling back transaction: %v, original err=%w", rerr, err)
		}

		return err
	}

	if err := tx.Commit(); err != nil {
		if !errors.Is(err, context.Canceled) {
			observability.AddOtherMetric(ctx, metrics.GenerateFailedToCommitDatabaseTransactionMetric())
		}

		if c.debug {
			entry.Debugf("Failed to commit Transaction")
		}

		return fmt.Errorf("%v: %w", err, db.ErrTransactionFailed)
	}

	committed = true

	if c.debug {
		entry.Debugf("Transaction Committed")
	}

	if afterCommit != nil {
		afterCommit()
	}

	return nil
}

func (c *Client) Close() error {
	c.lock.Lock()
	defer c.lock.Unlock()

	return c.db.Close()
}

type Builder struct {
	debug bool
	trace bool
}

type Option interface {
	apply(builder *Builder)
}

type dbDebugOption struct{}

func (dbDebugOption) apply(builder *Builder) {
	builder.debug = true
}

type dbTraceOption struct{}

func (dbTraceOption) apply(builder *Builder) {
	builder.trace = true
}

// Trace enables db interface call tracing. Name of the called functions will be written to trace log.
func Trace() Option {
	return &dbTraceOption{}
}

// Debug enables logging of the SQL queries and their values. Written to debug log.
func Debug() Option {
	return &dbDebugOption{}
}

func NewBuilder(options ...Option) db.ClientInterface {
	builder := &Builder{
		debug: false,
		trace: false,
	}

	for _, opt := range options {
		opt.apply(builder)
	}

	return builder
}

func (b Builder) New(dir string, userID string) (db.Client, bool, error) {
	return NewClient(dir, userID, b.debug, b.trace)
}

func (Builder) Delete(dir string, userID string) error {
	return db.DeleteDB(dir, userID)
}

func getDatabasePath(dir, userID string) string {
	return filepath.Join(dir, fmt.Sprintf("%v.db", userID))
}

func pathExists(path string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}

	return true, nil
}

func getDatabaseConn(dir, userID, path string) string {
	// We need to escape special characters in the db path, such as #
	escapedPath := url.PathEscape(path)
	return fmt.Sprintf("file:%v?cache=shared&_fk=1&_journal=WAL", escapedPath)
}

func TestUpdateDBVersion(ctx context.Context, dbPath, userID string, version int) error {
	client, _, err := NewClient(dbPath, userID, false, false)
	if err != nil {
		return err
	}

	defer func() {
		if err := client.Close(); err != nil {
			logrus.Panic("failed to close db")
		}
	}()

	return client.wrapTx(ctx, func(ctx context.Context, tx *sql.Tx, entry *logrus.Entry) error {
		qw := utils.TXWrapper{TX: tx}

		return updateDBVersion(ctx, qw, version)
	})
}
