// Package sqluploads provides the original upload runtime on a single MySQL
// or SQLite pool. It owns neither the pool nor the process lifecycle.
package sqluploads

import (
	"context"
	"database/sql"

	"github.com/assurrussa/gologger"
	"github.com/assurrussa/outbox/outbox"

	"github.com/assurrussa/gouploads/backends/sqlfiles"
	"github.com/assurrussa/gouploads/backends/sqloutbox"
	"github.com/assurrussa/gouploads/host"
)

type Options struct {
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
	files, err := sqlfiles.New(dialect, pool)
	if err != nil {
		return err
	}
	if err := files.Migrate(ctx); err != nil {
		return err
	}
	return sqloutbox.Migrate(ctx, dialect, pool)
}

// New prepares the runtime and registers its worker handlers.
// Workers are started separately after Migrate, and are never started here.
func New(opts Options) (*Runtime, error) {
	files, err := sqlfiles.New(opts.Dialect, opts.Pool)
	if err != nil {
		return nil, err
	}
	jobs, err := sqloutbox.New(opts.Dialect, opts.Pool)
	if err != nil {
		return nil, err
	}
	var tusStore host.TusStore
	if opts.Storage.Driver == host.StorageDriverS3 {
		tusStore, err = host.NewSQLTusStore(opts.Storage, opts.Dialect, opts.Pool, files)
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
