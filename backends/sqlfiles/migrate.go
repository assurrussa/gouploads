package sqlfiles

import (
	"context"
	"embed"
	"errors"
	"io/fs"

	"github.com/pressly/goose/v3"
)

//go:embed migrations/mysql/*.sql migrations/sqlite/*.sql
var migrations embed.FS

// Migrate explicitly applies only GoUploads file migrations to the pool.
func (s *Store) Migrate(ctx context.Context) error {
	if _, err := s.active(ctx); !errors.Is(err, errTransactionRequired) {
		return errors.New("sqlfiles: run migrations outside the upload transaction")
	}
	scripts, err := fs.Sub(migrations, "migrations/"+s.dialect)
	if err != nil {
		return err
	}
	dialect := goose.DialectMySQL
	if s.dialect == SQLite {
		dialect = goose.DialectSQLite3
	}
	p, err := goose.NewProvider(dialect, s.pool, s.tables.MigrationFS(scripts, s.dialect), goose.WithTableName(s.tables.FileMigrations), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}
