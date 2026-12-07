-- Baseline composed from Outbox MySQL v0.17.0 migrations 00001–00006.
-- See ../LICENSE.outbox.
-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE IF NOT EXISTS gouploads_jobs (
    id CHAR(36) NOT NULL,
    queue VARCHAR(255) NOT NULL,
    name VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,
    payload LONGTEXT NOT NULL,
    attempts INT NOT NULL,
    reserved_at DATETIME(6) NULL,
    available_at DATETIME(6) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    schema_version INT NOT NULL DEFAULT 1,
    lease_token CHAR(36) NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    deduplication_key VARBINARY(512) NULL,
    PRIMARY KEY (id),
    INDEX gouploads_jobs_queue_index (queue),
    INDEX gouploads_jobs_available_at_index (available_at),
    INDEX gouploads_jobs_reserved_at_index (reserved_at),
    -- Outbox v0.17.0 uses FORCE INDEX by this exact name. Index names
    -- in MySQL are scoped per table, so this does not conflict with jobs.
    INDEX jobs_capability_claim_index (name, schema_version, available_at, created_at, id, reserved_at),
    UNIQUE INDEX gouploads_jobs_deduplication_key_unique (deduplication_key),
    CONSTRAINT gouploads_jobs_schema_version_positive CHECK (schema_version > 0)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS gouploads_jobs_failed (
    id CHAR(36) NOT NULL,
    job_id CHAR(36) NOT NULL,
    connection TEXT NOT NULL,
    queue VARCHAR(255) NOT NULL,
    name VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NOT NULL,
    payload LONGTEXT NOT NULL,
    reason TEXT NOT NULL,
    exception TEXT NOT NULL,
    failed_at DATETIME(6) NOT NULL,
    created_at DATETIME(6) NOT NULL,
    schema_version INT NOT NULL DEFAULT 1,
    PRIMARY KEY (id),
    UNIQUE KEY gouploads_jobs_failed_job_id_unique (job_id),
    INDEX gouploads_jobs_failed_queue_index (queue),
    CONSTRAINT gouploads_jobs_failed_schema_version_positive CHECK (schema_version > 0)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS gouploads_outbox_idempotency_keys (
    deduplication_key VARBINARY(512) NOT NULL,
    job_id CHAR(36) NOT NULL,
    fingerprint CHAR(64) CHARACTER SET ascii NOT NULL,
    created_at DATETIME(6) NOT NULL,
    PRIMARY KEY (deduplication_key),
    UNIQUE KEY gouploads_outbox_idempotency_job_id_unique (job_id),
    INDEX gouploads_outbox_idempotency_created_at_index (created_at)
) ENGINE=InnoDB;
