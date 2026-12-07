-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE IF NOT EXISTS gouploads_tus_sessions (
    id VARBINARY(36) PRIMARY KEY,
    finalization_key VARBINARY(36) NOT NULL UNIQUE,
    status VARCHAR(16) NOT NULL CHECK (status IN ('active','finalizing','ready','cleaning')),
    lease_owner VARBINARY(36),
    lease_until BIGINT,
    revision BIGINT NOT NULL CHECK (revision >= 0),
    expires_at BIGINT NOT NULL,
    object_path VARBINARY(1024) NOT NULL,
    multipart_upload_id BLOB NOT NULL,
    payload JSON NOT NULL,
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
    INDEX gouploads_tus_expiry_idx(expires_at,id),
    INDEX gouploads_tus_object_idx(object_path)
) ENGINE=InnoDB;
