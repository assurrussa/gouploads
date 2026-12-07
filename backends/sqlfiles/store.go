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
	pool    *sql.DB
	dialect string
	tables  tablenames.Names
}

type (
	transactionKey    struct{}
	activeTransaction struct {
		store *Store
		tx    *sql.Tx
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

// Tx gives a transaction to a collaborator such as the Outbox producer. It does
// not fall back to the pool if the enclosing operation isn't transactional.
func (s *Store) Tx(ctx context.Context) (*sql.Tx, error) {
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

type executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) executor(ctx context.Context) (executor, error) {
	tx, err := s.Tx(ctx)
	if err == nil {
		return tx, nil
	}
	if errors.Is(err, errTransactionRequired) {
		return s.pool, nil
	}
	return nil, err
}

func (s *Store) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	if _, err := s.Tx(ctx); err == nil {
		return fn(ctx)
	} else if !errors.Is(err, errTransactionRequired) {
		return err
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
	if s.dialect == SQLite {
		// Obtain the writer lock before reading even for pools with deferred
		// transactions. This prevents a snapshot that cannot become writable.
		if _, err := tx.ExecContext(ctx, "UPDATE "+s.table(s.tables.Writer)+" SET id=id WHERE id=1"); err != nil {
			return fmt.Errorf("sqlfiles: acquire SQLite writer: %w", err)
		}
	}
	if err := fn(context.WithValue(ctx, transactionKey{}, activeTransaction{s, tx})); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) table(name string) string { return tablenames.Quote(s.dialect, name) }

func (s *Store) lockingClause() string {
	if s.dialect == MySQL {
		return " FOR UPDATE"
	}
	return ""
}
