-- +goose NO TRANSACTION
-- +goose Up
CREATE TABLE IF NOT EXISTS gouploads_files (
  id BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id BIGINT,
  manager_id BIGINT,
  object_type VARBINARY(255) NOT NULL,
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
  slug VARBINARY(255) NOT NULL UNIQUE,
  locale VARCHAR(255),
  data JSON,
  created_at BIGINT NOT NULL,
  updated_at BIGINT NOT NULL,
  deleted_at BIGINT,
  published_at BIGINT,
  live_primary_object BIGINT GENERATED ALWAYS AS (CASE WHEN is_primary AND deleted_at IS NULL THEN object_id END) STORED,
  UNIQUE (object_type, live_primary_object),
  INDEX gouploads_files_object_idx(object_type,object_id,deleted_at),
  INDEX gouploads_files_list_idx(deleted_at,created_at,id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS gouploads_primary_locks (
  object_type VARBINARY(255) NOT NULL,
  object_id BIGINT NOT NULL,
  PRIMARY KEY (object_type,object_id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS gouploads_finalizations (
  finalization_key VARBINARY(255) PRIMARY KEY,
  binding_hash CHAR(64) NOT NULL,
  file_id BIGINT CHECK (file_id > 0)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS gouploads_file_deletions (
  file_id BIGINT PRIMARY KEY,
  payload JSON NOT NULL,
  completed_at BIGINT
) ENGINE=InnoDB;
