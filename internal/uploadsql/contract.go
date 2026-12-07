// Package uploadsql defines the database/sql boundary for host-owned writes.
package uploadsql

import (
	"context"
	"database/sql"
)

// SQLExecutor is the database/sql method set needed by host-owned file
// transactions. A framework may implement it without exposing its raw tx.
type SQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// SQLReader resolves reads against the host's current writer, including an
// ambient transaction on that writer. It must reject a mismatched transaction.
type SQLReader func(context.Context) (SQLExecutor, error)

// SQLTransaction runs fn on an active writer from the same configured database
// used for reads and migrations. It propagates callback errors and never calls
// fn with a pool. The context carries the same transaction for collaborators
// such as the Outbox producer. On MySQL the writer must use READ COMMITTED.
type SQLTransaction func(context.Context, func(context.Context, SQLExecutor) error) error
