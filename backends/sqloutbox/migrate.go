package sqloutbox

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"

	"github.com/assurrussa/gouploads/backends/internal/tablenames"
)

// MigrationTable is reserved for GoUploads Outbox schema updates. It does not
// share a ledger with the application or with GoUploads file persistence.
const MigrationTable = "gouploads_outbox_schema_versions"

//go:embed migrations/mysql/*.sql migrations/sqlite/*.sql
var migrations embed.FS

// Migrate upgrades only GoUploads's Outbox tables. Run it once from the
// application's migration role before starting workers, not from runtime
// construction. The deployment must serialize its migration invocations.
func Migrate(ctx context.Context, driver string, pool *sql.DB) error {
	names, err := tablenames.Resolve(tablenames.Options{})
	if err != nil {
		return err
	}
	return MigrateWithTables(ctx, driver, pool, names)
}

func MigrateWithTables(ctx context.Context, driver string, pool *sql.DB, names tablenames.Names) error {
	if pool == nil {
		return errors.New("gouploads outbox migration requires a database pool")
	}
	var dialect goose.Dialect
	switch driver {
	case "mysql":
		dialect = goose.DialectMySQL
	case "sqlite":
		dialect = goose.DialectSQLite3
	default:
		return fmt.Errorf("unsupported gouploads outbox driver %q", driver)
	}
	files, err := fs.Sub(migrations, "migrations/"+driver)
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(dialect, pool, names.MigrationFS(files, driver), goose.WithTableName(names.OutboxMigrations), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("migrate %s gouploads outbox: %w", driver, err)
	}
	return nil
}
