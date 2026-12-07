-- +goose Up
CREATE TABLE gouploads_tus_sessions (
    id TEXT PRIMARY KEY NOT NULL,
    finalization_key TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL CHECK (status IN ('active','finalizing','ready','cleaning')),
    lease_owner TEXT,
    lease_until INTEGER,
    revision INTEGER NOT NULL CHECK (revision >= 0),
    expires_at INTEGER NOT NULL,
    object_path TEXT NOT NULL,
    multipart_upload_id TEXT NOT NULL,
    payload TEXT NOT NULL,
    CHECK ((lease_owner IS NULL) = (lease_until IS NULL))
);
CREATE INDEX gouploads_tus_expiry_idx ON gouploads_tus_sessions(expires_at,id);
CREATE INDEX gouploads_tus_object_idx ON gouploads_tus_sessions(object_path);
