package host

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"

	logger "github.com/assurrussa/gologger"
	"github.com/assurrussa/outbox/outbox"

	"github.com/assurrussa/gouploads/domain/files/model"
	"github.com/assurrussa/gouploads/domain/files/service/tusupload"
)

// TransactionRunner scopes writes to one database transaction. Nested
// operations in the same context must join that transaction.
type TransactionRunner interface {
	RunInTx(ctx context.Context, f func(context.Context) error) error
}

// DeletionPlan freezes the artifacts and events before the file is hidden.
type DeletionPlan = model.DeletionPlan

// ErrFileNotFound is returned when a mutation requires a live file.
var ErrFileNotFound = model.ErrFileNotFound

// OriginalFilePersistence is the persistence contract for original uploads.
// GetByID and GetByIDForUpdate return a zero File and nil error for a missing
// or deleted file; workers use this to acknowledge obsolete jobs. Only
// GetByIDForUpdate locks a row, and the caller holds its transaction.
// DeleteByID is a soft delete. SetPrimary verifies the existing object binding
// (ErrObjectBindingMismatch on mismatch) and must never rebind a file. Primary
// operations serialize writes for the same object and enforce uniqueness.
//
// FinalizeUpload atomically binds the key, file and outbox job in one
// transaction and stores a tombstone that survives file deletion. A replay with
// the same binding returns the existing live file; a different binding returns
// ErrFinalizationConflict and a deleted file returns ErrFinalizationGone.
// Never invoke create on a replay, conflict or stale session.
type OriginalFilePersistence interface {
	FileRepository
	Create(ctx context.Context, file File) (int64, error)
	GetByIDForUpdate(ctx context.Context, id int64) (File, error)
	Update(ctx context.Context, id int64, file File) error
	DeleteByID(ctx context.Context, id int64) error
	ClearPrimary(ctx context.Context, objectType string, objectID, excludeID int64) error
	SetPrimary(ctx context.Context, id int64, objectType string, objectID int64) error
	FinalizeUpload(ctx context.Context, key, binding string, requireSession bool,
		create func(context.Context) (File, error)) (File, error)
	GetDeletionPlanForUpdate(ctx context.Context, id int64) (DeletionPlan, bool, error)
	SaveDeletionPlan(ctx context.Context, plan DeletionPlan) error
	CompleteDeletionPlan(ctx context.Context, id int64) error
}

// OriginalPersistence is an application-owned bundle. Files, Transaction and
// Outbox must share the same database and context-scoped transaction. If a
// caller supplies TusStore, its durable handoff and cleanup must agree with
// Files on session ownership, finalization keys and fencing.
type OriginalPersistence struct {
	Files          OriginalFilePersistence
	Transaction    TransactionRunner
	Outbox         UploadOutbox
	TusStore       TusStore
	Logger         logger.Logger
	Events         EventPublisher
	Storage        Storage
	ContentScanner ContentScanner
}

// PersistentOriginalRuntime uses the same uploader, finalizer and job handlers
// as the PostgreSQL runtime without exposing a PostgreSQL client or repository
// in its construction contract.
type PersistentOriginalRuntime struct {
	Uploader  *UploadService
	Files     OriginalFilePersistence
	Storage   Storage
	TusStore  TusStore
	Finalizer *FinalizeOriginalCommand
	Jobs      []outbox.Job
}

var _ OriginalFilePersistence = (*FileRepo)(nil)

// NewOriginalRuntimeWithPersistence never starts workers, runs migrations or
// owns supplied clients. When TusStore is omitted, local storage uses the
// existing disk-backed TUS spool; S3 requires a supplied durable TUS store.
func NewOriginalRuntimeWithPersistence(cfg StorageConfig, deps OriginalPersistence) (*PersistentOriginalRuntime, error) {
	cfg, err := normalizeOriginalProcessing(cfg)
	if err != nil {
		return nil, err
	}
	if deps.TusStore != nil && nilRuntimeDependency(deps.TusStore) {
		return nil, errors.New("original runtime TUS store must not be typed nil")
	}
	if cfg.Driver == StorageDriverS3 && deps.TusStore == nil {
		return nil, errors.New("original runtime with custom persistence requires a durable S3 TUS store")
	}
	return buildOriginalRuntime(cfg, deps, func(cfg StorageConfig) (TusStore, error) {
		if deps.TusStore != nil {
			return deps.TusStore, nil
		}
		return tusupload.NewFileStore(filepath.Join(cfg.Local.Root, "tmp", "tus"))
	})
}

// SQLSessionTransactions is the database/sql transaction boundary for fenced
// S3 TUS reservation, finalization and cleanup on MySQL and SQLite.
type SQLSessionTransactions = tusupload.SQLSessionTransactions

// NewSQLTusStore builds TUS state with the provided SQL transaction runner.
// The caller must migrate the SQL session schema and use the same row lock to
// serialize application handoff with cleanup before accepting uploads.
func NewSQLTusStore(cfg StorageConfig, dialect string, pool *sql.DB, tx SQLSessionTransactions) (TusStore, error) {
	return tusupload.BuildDurableStoreWithSQL(cfg, dialect, pool, tx)
}

// NewSQLTusStoreWithTables uses explicitly named MySQL or SQLite tables.
// The transaction runner, upload persistence and migrations must all use these same names.
// NewSQLTusStore retains the default names.
func NewSQLTusStoreWithTables(
	cfg StorageConfig, dialect string, pool *sql.DB, tx SQLSessionTransactions, sessions, finalizations string,
) (TusStore, error) {
	return tusupload.BuildDurableStoreWithSQLTables(cfg, dialect, pool, tx, sessions, finalizations)
}
