-- Baseline composed from Outbox SQLite v0.17.0 migrations 00001–00004.
-- See ../LICENSE.outbox.
-- +goose Up
CREATE TABLE gouploads_jobs (
    id TEXT PRIMARY KEY,
    queue TEXT NOT NULL,
    name TEXT NOT NULL,
    payload TEXT NOT NULL,
    attempts INTEGER NOT NULL,
    reserved_at INTEGER NULL,
    available_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    schema_version INTEGER NOT NULL DEFAULT 1 CHECK (schema_version > 0),
    lease_token TEXT NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    deduplication_key TEXT NULL
);
CREATE INDEX gouploads_jobs_queue_index ON gouploads_jobs (queue);
CREATE INDEX gouploads_jobs_available_at_index ON gouploads_jobs (available_at);
CREATE INDEX gouploads_jobs_reserved_at_index ON gouploads_jobs (reserved_at);
CREATE INDEX gouploads_jobs_capability_claim_index
    ON gouploads_jobs (name, schema_version, available_at, reserved_at);
CREATE UNIQUE INDEX gouploads_jobs_deduplication_key_unique
    ON gouploads_jobs (deduplication_key) WHERE deduplication_key IS NOT NULL;

CREATE TABLE gouploads_jobs_failed (
    id TEXT PRIMARY KEY,
    job_id TEXT NOT NULL UNIQUE,
    connection TEXT NOT NULL,
    queue TEXT NOT NULL,
    name TEXT NOT NULL,
    payload TEXT NOT NULL,
    reason TEXT NOT NULL,
    exception TEXT NOT NULL,
    failed_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    schema_version INTEGER NOT NULL DEFAULT 1 CHECK (schema_version > 0)
);
CREATE INDEX gouploads_jobs_failed_queue_index ON gouploads_jobs_failed (queue);

CREATE TABLE gouploads_outbox_idempotency_keys (
    deduplication_key TEXT PRIMARY KEY,
    job_id TEXT NOT NULL UNIQUE,
    fingerprint TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX gouploads_outbox_idempotency_created_at_index
    ON gouploads_outbox_idempotency_keys (created_at);
