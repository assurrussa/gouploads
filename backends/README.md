# Optional GoUploads SQL backends

This submodule adds MySQL 8.4 and SQLite runtime composition, without
upgrading the Outbox selected by GoUploads core consumers on PostgreSQL.
The database pool remains application-owned. Pass the Laravel writer pool
for a MySQL or SQLite application to keep both in the same database; do not
pass an active Laravel/Eloquent transaction.

The supported runtime import is
`github.com/assurrussa/gouploads/backends/sqluploads`; other backend packages
are implementation details. Run `make externalconsumer-backends-local` from
the repository root to verify a separate consumer.

1. Run `sqluploads.Migrate` explicitly from the serialized migration job.
   The file/TUS and Outbox migration histories are separate from the
   application. GoUploads and its Outbox use `gouploads_*` tables, never the
   Laravel queue's `jobs` and `failed_jobs`.
2. Construct `sqluploads.New(sqluploads.Options{Dialect: dialect, Pool: pool,
   Storage: storage})`. Configure local storage or S3 as in GoUploads.
3. Use the runtime's uploader, files, and TUS store with the normal host
   handler. Keep the application's object authorization policy.
4. Start `Worker.Run(ctx)` explicitly; stop the worker before closing the pool.
   Schedule protocol cleanup using the existing GoUploads cleanup contract.
   Initialization does not start a worker or cleanup loop.

Uploads and finalizer enqueue are atomic. SQLite deployments use a
file-backed database, WAL and nonzero busy timeout. Keep SQLite worker
concurrency small: the existing finalizer holds the write transaction
through the storage copy. This is single-database/project compatibility,
not a multi-host SQLite or network-filesystem guarantee.

The PostgreSQL path continues to use `host.NewOriginalRuntime` and the
original schema. For a new installation sharing a PostgreSQL database with
Laravel, use the existing runtime on a separate schema/search path so the
two queue schemas do not collide. Do not move an existing database or
change its search path without an explicit migration plan.

## MySQL and SQLite table names

Use the same layout for seeding or migrations and at runtime. Leaving the
configuration unset retains the existing `gouploads_` layout:

```go
prefix := "media_"
tables := sqluploads.TableOptions{
    Prefix: &prefix,
    Overrides: sqluploads.TableNames{TUSSessions: "video_upload_sessions"},
}
if err := sqluploads.MigrateWithTables(ctx, dialect, pool, tables); err != nil {
    return err
}
runtime, err := sqluploads.New(sqluploads.Options{
    Dialect: dialect, Pool: pool, Storage: storage, Tables: tables,
})
```

Set `prefix := ""` only when intentionally targeting unprefixed tables. In a
shared database ensure no configured name, especially `jobs`, belongs to
Laravel or another queue system. Use portable SQL identifiers and ordinary
(non-reserved) names for migration ledgers. Set a distinct migration ledger for
each independent layout. The migration ledger is bound to that layout, so
changing names under a previously used ledger is rejected. Configuration does not rename tables or migrate
existing data between layouts; plan such a move separately.

The existing PostgreSQL runtime continues to support a separate schema and does
not adopt these MySQL/SQLite identifier options.
