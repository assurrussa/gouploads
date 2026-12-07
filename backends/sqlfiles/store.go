// Package sqlfiles persists original uploads in MySQL or SQLite.
package sqlfiles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/assurrussa/gouploads/backends/internal/tablenames"
	"github.com/assurrussa/gouploads/host"
)

const (
	MySQL  = "mysql"
	SQLite = "sqlite"
)

type Store struct {
	pool     *sql.DB
	dialect  string
	tables   tablenames.Names
	external host.SQLTransaction
	readHost host.SQLReader
}

type (
	transactionKey    struct{}
	activeTransaction struct {
		store *Store
		tx    host.SQLExecutor
	}
)

var (
	errTransactionRequired                              = errors.New("sqlfiles: write lock requires the active store transaction")
	errForeignTransaction                               = errors.New("sqlfiles: context contains a transaction for a different store")
	_                      host.TransactionRunner       = (*Store)(nil)
	_                      host.OriginalFilePersistence = (*Store)(nil)
)

// New uses an application-owned pool; it does not run migrations or close it.
func New(dialect string, pool *sql.DB) (*Store, error) {
	names, err := tablenames.Resolve(tablenames.Options{})
	if err != nil {
		return nil, err
	}
	return NewWithTables(dialect, pool, names)
}

func NewWithTables(dialect string, pool *sql.DB, names tablenames.Names) (*Store, error) {
	if pool == nil {
		return nil, errors.New("sqlfiles: SQL pool is required")
	}
	if dialect != MySQL && dialect != SQLite {
		return nil, fmt.Errorf("sqlfiles: unsupported dialect %q", dialect)
	}
	return &Store{pool: pool, dialect: dialect, tables: names}, nil
}

// NewExternal constructs a store whose write transactions are owned by the
// application. The reader also sees ambient transactions of that application.
func NewExternal(dialect string, pool *sql.DB, names tablenames.Names, reader host.SQLReader, external host.SQLTransaction) (*Store, error) {
	if external == nil || reader == nil {
		return nil, errors.New("sqlfiles: external reader and transaction runner are required")
	}
	store, err := NewWithTables(dialect, pool, names)
	if err != nil {
		return nil, err
	}
	store.external, store.readHost = external, reader
	return store, nil
}

// Tx returns the raw transaction for the built-in database/sql collaborators.
// The application-owned mode deliberately does not expose a raw transaction.
func (s *Store) Tx(ctx context.Context) (*sql.Tx, error) {
	e, err := s.active(ctx)
	if err != nil {
		return nil, err
	}
	tx, ok := e.(*sql.Tx)
	if !ok || s.external != nil {
		return nil, errors.New("sqlfiles: active transaction is application-owned")
	}
	return tx, nil
}

func (s *Store) active(ctx context.Context) (host.SQLExecutor, error) {
	active, _ := ctx.Value(transactionKey{}).(activeTransaction)
	switch {
	case active.tx == nil:
		return nil, errTransactionRequired
	case active.store != s:
		return nil, errForeignTransaction
	default:
		return active.tx, nil
	}
}

func (s *Store) executor(ctx context.Context) (host.SQLExecutor, error) {
	tx, err := s.active(ctx)
	if errors.Is(err, errTransactionRequired) {
		if s.readHost != nil {
			read, err := s.readHost(ctx)
			if err == nil && read == nil {
				return nil, errors.New("sqlfiles: host reader returned no executor")
			}
			return read, err
		}
		return s.pool, nil
	}
	return tx, err
}

func (s *Store) writeExecutor(ctx context.Context) (host.SQLExecutor, error) {
	if s.external != nil {
		return s.active(ctx)
	}
	return s.executor(ctx)
}

func (s *Store) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	if _, err := s.active(ctx); err == nil {
		return fn(ctx)
	} else if !errors.Is(err, errTransactionRequired) {
		return err
	}
	if s.external != nil {
		return s.external(ctx, func(ctx context.Context, e host.SQLExecutor) error {
			if e == nil {
				return errTransactionRequired
			}
			return s.runBound(ctx, e, fn)
		})
	}
	var opts *sql.TxOptions
	if s.dialect == MySQL {
		// READ COMMITTED preserves visibility of a completed deletion plan
		// after waiting on the file row's lock.
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	tx, err := s.pool.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.runBound(ctx, tx, fn); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) runBound(ctx context.Context, tx host.SQLExecutor, fn func(context.Context) error) error {
	if s.dialect == SQLite {
		// Obtain the writer lock before reading even for pools with deferred
		// transactions. This prevents a snapshot that cannot become writable.
		if _, err := tx.ExecContext(ctx, "UPDATE "+s.table(s.tables.Writer)+" SET id=id WHERE id=1"); err != nil {
			return fmt.Errorf("sqlfiles: acquire SQLite writer: %w", err)
		}
	}
	return fn(context.WithValue(ctx, transactionKey{}, activeTransaction{s, tx}))
}

func (s *Store) table(name string) string { return tablenames.Quote(s.dialect, name) }

func (s *Store) lockingClause() string {
	if s.dialect == MySQL {
		return " FOR UPDATE"
	}
	return ""
}
