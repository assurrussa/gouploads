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
changing names under a previously used ledger is rejected. If you override a
table without changing the prefix, also set `FileMigrations` for a file/TUS
table or `OutboxMigrations` for an Outbox table. Configuration does not rename tables or migrate
existing data between layouts; plan such a move separately.

### PostgreSQL

Existing calls to `host.NewOriginalRuntime` and existing schema-based
deployments keep their historical table names. For a new named layout:

1. Resolve a layout with `host.PostgresTablesWithPrefix("gouploads_", overrides)`.
   An empty prefix selects the original names, unless overridden.
2. Apply `host.MigratePostgresTables` with a dedicated file migration ledger.
3. Configure the PostgreSQL Outbox repositories and its separate migration
   ledger with the same jobs / failed-jobs names. That support is introduced
   in [Outbox #51](https://github.com/assurrussa/outbox/pull/51).
4. Construct `host.NewOriginalRuntimeWithPostgresTables` with the same layout.
   Use the same single-schema search path for both migration and runtime pools.

Changing the layout is not a data migration. The optional file-job association producer is not supported in named layouts.
Use an ordinary Outbox producer and worker configured for the same queue names.

`sqluploads.NewWithHostTransaction` joins a MySQL or SQLite host's writer
transaction for original uploads using local TUS staging. Supply the same
writer for reads and for the Outbox producer; keep MySQL at READ COMMITTED.
SQLite obtains the existing writer lock before its file operations. This
does not replace the distributed S3 TUS session engine.
