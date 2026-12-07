-- +goose Up
CREATE TABLE gouploads_files (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id BIGINT,
  manager_id BIGINT,
  object_type TEXT NOT NULL,
  object_id BIGINT,
  original_filename VARCHAR(255) NOT NULL,
  filename VARCHAR(255) NOT NULL,
  folder_path VARCHAR(255) NOT NULL,
  provider VARCHAR(50),
  size BIGINT NOT NULL,
  mime_type VARCHAR(100) NOT NULL,
  moderate SMALLINT NOT NULL,
  block_cause VARCHAR(255),
  name VARCHAR(255) NOT NULL,
  description VARCHAR(255),
  file_type SMALLINT NOT NULL,
  position INTEGER NOT NULL,
  is_primary BOOLEAN NOT NULL,
  url VARCHAR(500) NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  locale VARCHAR(255),
  data TEXT,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  deleted_at BIGINT,
  published_at BIGINT
);
CREATE INDEX gouploads_files_object_idx ON gouploads_files(object_type,object_id,deleted_at);
CREATE INDEX gouploads_files_list_idx ON gouploads_files(deleted_at,created_at,id);

CREATE TABLE gouploads_primary_locks (
  object_type TEXT NOT NULL,
  object_id BIGINT NOT NULL,
  PRIMARY KEY (object_type,object_id)
);

CREATE TABLE gouploads_finalizations (
  finalization_key TEXT PRIMARY KEY,
  binding_hash CHAR(64) NOT NULL,
  file_id BIGINT CHECK (file_id > 0)
);

CREATE TABLE gouploads_file_deletions (
  file_id BIGINT PRIMARY KEY,
  payload TEXT NOT NULL,
  completed_at BIGINT
);
CREATE TABLE gouploads_writer (id INT PRIMARY KEY CHECK (id=1));
INSERT INTO gouploads_writer(id) VALUES (1);
CREATE UNIQUE INDEX gouploads_files_primary_idx ON gouploads_files(object_type,object_id)
  WHERE is_primary AND deleted_at IS NULL AND object_id IS NOT NULL;
