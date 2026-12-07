// Package sqluploads provides the original upload runtime on a single MySQL
// or SQLite pool. It owns neither the pool nor the process lifecycle.
package sqluploads

import (
	"context"
	"database/sql"
	"errors"

	"github.com/assurrussa/gologger"
	"github.com/assurrussa/outbox/outbox"

	"github.com/assurrussa/gouploads/backends/internal/tablenames"
	"github.com/assurrussa/gouploads/backends/sqlfiles"
	"github.com/assurrussa/gouploads/backends/sqloutbox"
	"github.com/assurrussa/gouploads/host"
)

// TableOptions configures the MySQL or SQLite names used by migrations and runtime.
type TableOptions = tablenames.Options

// TableNames specifies any individual overrides for a database layout.
type TableNames = tablenames.Names

type Options struct {
	Tables         TableOptions
	Dialect        string
	Pool           *sql.DB
	Storage        host.StorageConfig
	Logger         gologger.Logger
	Events         host.EventPublisher
	LocalStorage   host.Storage
	ContentScanner host.ContentScanner
}

type Runtime struct {
	*host.PersistentOriginalRuntime
	Worker *outbox.Service
}

type transaction struct {
	files  *sqlfiles.Store
	outbox *sqloutbox.Runtime
}

func (t transaction) RunInTx(ctx context.Context, fn func(context.Context) error) error {
	return t.files.RunInTx(ctx, func(ctx context.Context) error {
		raw, err := t.files.Tx(ctx)
		if err != nil {
			return err
		}
		bound, err := t.outbox.BindTx(ctx, raw)
		if err != nil {
			return err
		}
		return fn(bound)
	})
}

// Migrate runs versioned, namespaced migrations explicitly. Retain Laravel's
// separate migration history and serialize invocations through your deploy job.
func Migrate(ctx context.Context, dialect string, pool *sql.DB) error {
	return MigrateWithTables(ctx, dialect, pool, TableOptions{})
}

// MigrateWithTables applies the configured layout. It never renames old tables.
func MigrateWithTables(ctx context.Context, dialect string, pool *sql.DB, opts TableOptions) error {
	names, err := tablenames.Resolve(opts)
	if err != nil {
		return err
	}
	files, err := sqlfiles.NewWithTables(dialect, pool, names)
	if err != nil {
		return err
	}
	if err := names.GuardMigration(ctx, dialect, pool); err != nil {
		return err
	}
	if err := files.Migrate(ctx); err != nil {
		return err
	}
	return sqloutbox.MigrateWithTables(ctx, dialect, pool, names)
}

// New prepares the runtime and registers its worker handlers.
// Workers are started separately after Migrate, and are never started here.
func New(opts Options) (*Runtime, error) {
	names, err := tablenames.Resolve(opts.Tables)
	if err != nil {
		return nil, err
	}
	files, err := sqlfiles.NewWithTables(opts.Dialect, opts.Pool, names)
	if err != nil {
		return nil, err
	}
	jobs, err := sqloutbox.NewWithTables(opts.Dialect, opts.Pool, names)
	if err != nil {
		return nil, err
	}
	var tusStore host.TusStore
	if opts.Storage.Driver == host.StorageDriverS3 {
		tusStore, err = host.NewSQLTusStoreWithTables(opts.Storage, opts.Dialect, opts.Pool, files, names.TUSSessions, names.Finalizations)
		if err != nil {
			return nil, err
		}
	}
	r, err := host.NewOriginalRuntimeWithPersistence(opts.Storage, host.OriginalPersistence{
		Files: files, Transaction: transaction{files, jobs}, Outbox: jobs.Producer,
		TusStore: tusStore, Logger: opts.Logger, Events: opts.Events, Storage: opts.LocalStorage, ContentScanner: opts.ContentScanner,
	})
	if err != nil {
		return nil, err
	}
	if err := jobs.Worker.RegisterJobs(r.Jobs...); err != nil {
		return nil, err
	}
	return &Runtime{PersistentOriginalRuntime: r, Worker: jobs.Worker}, nil
}

// NewWithHostTransaction reuses the versioned file repository and associates
// the host's transaction with its Outbox producer. This mode is for local TUS
// staging; the existing SQL S3 session store requires a raw transaction.
func NewWithHostTransaction(opts Options, reader host.SQLReader, runner host.SQLTransaction, producer host.UploadOutbox) (*Runtime, error) {
	if opts.Storage.Driver == host.StorageDriverS3 {
		return nil, errors.New("external SQL transactions require local TUS staging")
	}
	names, err := tablenames.Resolve(opts.Tables)
	if err != nil {
		return nil, err
	}
	files, err := sqlfiles.NewExternal(opts.Dialect, opts.Pool, names, reader, runner)
	if err != nil {
		return nil, err
	}
	queue, err := sqloutbox.NewWithTables(opts.Dialect, opts.Pool, names)
	if err != nil {
		return nil, err
	}
	r, err := host.NewOriginalRuntimeWithPersistence(opts.Storage, host.OriginalPersistence{
		Files: files, Transaction: files, Outbox: producer, Logger: opts.Logger,
		Events: opts.Events, Storage: opts.LocalStorage, ContentScanner: opts.ContentScanner,
	})
	if err != nil {
		return nil, err
	}
	if err := queue.Worker.RegisterJobs(r.Jobs...); err != nil {
		return nil, err
	}
	return &Runtime{PersistentOriginalRuntime: r, Worker: queue.Worker}, nil
}
