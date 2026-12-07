// Package sqloutbox wires the upstream MySQL and SQLite Outbox repositories
// to a caller-owned SQL pool and transaction. It does not start workers or
// run migrations automatically.
package sqloutbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	mysqlfailed "github.com/assurrussa/outbox/backends/mysql/repositories/jobsfailedrepo"
	mysqljobs "github.com/assurrussa/outbox/backends/mysql/repositories/jobsrepo"
	mysqltx "github.com/assurrussa/outbox/backends/mysql/storage/transaction"
	sqlitefailed "github.com/assurrussa/outbox/backends/sqlite/repositories/jobsfailedrepo"
	sqlitejobs "github.com/assurrussa/outbox/backends/sqlite/repositories/jobsrepo"
	sqlitetx "github.com/assurrussa/outbox/backends/sqlite/storage/transaction"
	"github.com/assurrussa/outbox/outbox"
	"github.com/assurrussa/outbox/outbox/logger"

	"github.com/assurrussa/gouploads/backends/internal/tablenames"
)

const (
	JobsTable        = "gouploads_jobs"
	FailedJobsTable  = "gouploads_jobs_failed"
	IdempotencyTable = "gouploads_outbox_idempotency_keys"
)

// ErrTransactionRequired indicates that an upload job was not enqueued
// because it did not carry this runtime's active write transaction.
var ErrTransactionRequired = errors.New("gouploads outbox requires the upload transaction")

// Runtime coordinates the explicitly started worker and the transaction-only
// producer. Use Producer, not Worker.Put, when wiring the upload runtime.
type Runtime struct {
	Worker   *outbox.Service
	Producer *Producer
	state    *bindingState
}

type bindingState struct {
	withTx func(context.Context, *sql.Tx) context.Context
	getTx  func(context.Context) *sql.Tx
}

type bindingKey struct {
	state *bindingState
}

type Producer struct {
	putter interface {
		Put(context.Context, string, string, time.Time) (outbox.JobID, error)
	}
	state *bindingState
}

// New constructs Outbox repositories for mysql or sqlite. pool remains
// caller-owned and must point to the database used for upload metadata.
func New(driver string, pool *sql.DB) (*Runtime, error) {
	names, err := tablenames.Resolve(tablenames.Options{})
	if err != nil {
		return nil, err
	}
	return NewWithTables(driver, pool, names)
}

func NewWithTables(driver string, pool *sql.DB, names tablenames.Names) (*Runtime, error) {
	if pool == nil {
		return nil, errors.New("gouploads outbox requires a database pool")
	}
	client := borrowedPool{pool: pool}
	var jobs outbox.JobsRepository
	var failed outbox.JobsFailedRepository
	var tx outbox.Transactor
	var state *bindingState
	switch driver {
	case "mysql":
		j, err := mysqljobs.New(client, mysqljobs.WithJobsTable(names.Jobs),
			mysqljobs.WithIdempotencyTable(names.Idempotency))
		if err != nil {
			return nil, err
		}
		f, err := mysqlfailed.New(client, mysqlfailed.WithFailedJobsTable(names.FailedJobs))
		if err != nil {
			return nil, err
		}
		jobs, failed, tx = j, f, mysqltx.New(pool)
		state = &bindingState{withTx: mysqltx.WithTx, getTx: mysqltx.GetTx}
	case "sqlite":
		j, err := sqlitejobs.New(client, sqlitejobs.WithJobsTable(names.Jobs),
			sqlitejobs.WithIdempotencyTable(names.Idempotency))
		if err != nil {
			return nil, err
		}
		f, err := sqlitefailed.New(client, sqlitefailed.WithFailedJobsTable(names.FailedJobs))
		if err != nil {
			return nil, err
		}
		jobs, failed, tx = j, f, sqlitetx.New(pool)
		state = &bindingState{withTx: sqlitetx.WithTx, getTx: sqlitetx.GetTx}
	default:
		return nil, fmt.Errorf("unsupported gouploads outbox driver %q", driver)
	}
	worker, err := outbox.New(outbox.WithJobsRepo(jobs), outbox.WithJobsFailedRepo(failed),
		outbox.WithTransactor(tx), outbox.WithWorkers(1), outbox.WithIdleTime(100*time.Millisecond),
		outbox.WithReserveFor(time.Minute), outbox.WithLogger(logger.Discard()))
	if err != nil {
		return nil, err
	}
	return &Runtime{Worker: worker, Producer: &Producer{putter: worker, state: state}, state: state}, nil
}

// BindTx attaches the same *sql.Tx used for the upload file write. tx must have
// been opened from the pool passed to New. database/sql does not expose a
// transaction's pool, so the caller is responsible for that invariant.
// Binding does not take ownership of commit or rollback.
func (r *Runtime) BindTx(ctx context.Context, tx *sql.Tx) (context.Context, error) {
	if r == nil || r.state == nil || tx == nil {
		return nil, ErrTransactionRequired
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := bindingKey{r.state}
	if previous := r.state.getTx(ctx); previous != nil && previous != tx {
		return nil, errors.New("cannot replace an existing gouploads outbox transaction")
	}
	return context.WithValue(r.state.withTx(ctx, tx), key, tx), nil
}

// Put rejects missing, unrelated or superseded transaction bindings instead
// of letting the upstream repository fall back to a pool write.
func (p *Producer) Put(ctx context.Context, name, payload string, availableAt time.Time) (outbox.JobID, error) {
	if p == nil || p.state == nil {
		return outbox.JobID{}, ErrTransactionRequired
	}
	if err := ctx.Err(); err != nil {
		return outbox.JobID{}, err
	}
	tx, _ := ctx.Value(bindingKey{p.state}).(*sql.Tx)
	if tx == nil || p.state.getTx(ctx) != tx {
		return outbox.JobID{}, ErrTransactionRequired
	}
	return p.putter.Put(ctx, name, payload, availableAt)
}

type borrowedPool struct{ pool *sql.DB }

func (p borrowedPool) DB() *sql.DB { return p.pool }
func (borrowedPool) Close() error  { return nil }
