# GoUploads SQL Outbox wiring

This package uses the published Outbox MySQL and SQLite v0.17.0 backends.
It uses the host's existing SQL pool and does not open or close it. The
existing GoUploads PostgreSQL path is independent of this package.

Before accepting uploads, run `Migrate(ctx, driver, pool)` from the host's
serialized migration role. This is a new baseline for the fixed GoUploads
Outbox namespace, not an upgrade for existing standalone Outbox tables.
It leaves Laravel's `jobs`, `failed_jobs` and migration ledger alone.
The baseline implements the upstream end-state schema, including exact
capability names and deduplication keys; MySQL requires 8.0.17 or later.
The one unprefixed MySQL index name is table-scoped and required by
Outbox's query hint. SQLite indexes are database-wide and are all prefixed.
Do not run migration concurrently with another migration process or worker.

Construct `New(driver, pool)` without migration side effects. Start the
`Worker` only after registering GoUploads jobs, and use `Producer` for
upload enqueue. Begin the file write transaction on the same pool and pass
the context returned from `BindTx` through the file write and enqueue.
An absent or mismatched binding fails before inserting a job. Commit or
roll back in the transaction owner. A transaction from another pool is
not a valid binding, even when its DSN is identical.

For SQLite, use a file-backed database with immediate write transactions,
WAL, an appropriate busy timeout, and deliberate synchronous settings.
Do not use the in-memory single-connection fixture pattern for durable jobs.
