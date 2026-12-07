package host

import (
	"errors"

	"github.com/assurrussa/gouploads/domain/files/repositories/filerepo"
	"github.com/assurrussa/gouploads/internal/uploadsql"
)

// SQLExecutor is the SQL method set required from the host's write transaction.
type SQLExecutor = uploadsql.SQLExecutor

// SQLReader resolves reads on the configured connection and its ambient transaction.
type SQLReader = uploadsql.SQLReader

// SQLTransaction uses the host's transaction and propagates its context and errors.
type SQLTransaction = uploadsql.SQLTransaction

// NewPostgresWithHostTransaction prepares the existing PostgreSQL file
// repository on the application's connection. The application supplies its
// actual transaction runner/producer and starts its worker explicitly.
func NewPostgresWithHostTransaction(
	cfg StorageConfig, reader SQLReader, runner SQLTransaction, tables PostgresTableNames, deps OriginalPersistence,
) (*PersistentOriginalRuntime, error) {
	if cfg.Driver == StorageDriverS3 || deps.TusStore != nil {
		return nil, errors.New("external PostgreSQL transactions require local TUS staging")
	}
	if reader == nil || runner == nil {
		return nil, errors.New("host database and transaction runner are required")
	}
	repo, err := filerepo.NewWithHostDatabase(reader, runner, tables)
	if err != nil {
		return nil, err
	}
	deps.Files = repo
	deps.Transaction = repo
	return NewOriginalRuntimeWithPersistence(cfg, deps)
}
