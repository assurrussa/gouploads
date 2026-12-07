package tablenames

import (
	"context"
	"database/sql"
	"fmt"
)

// GuardMigration prevents a new configured layout from adopting tables of
// another application. Existing versioned layouts remain restartable.
func (n Names) GuardMigration(ctx context.Context, dialect string, pool *sql.DB) error {
	if pool == nil {
		return fmt.Errorf("GoUploads table migration requires a database pool")
	}
	var q string
	files := []string{n.Files, n.PrimaryLocks, n.Finalizations, n.FileDeletions, n.TUSSessions}
	switch dialect {
	case "mysql":
		q = "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?)"
	case "sqlite":
		q = "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name=? COLLATE NOCASE)"
		files = append(files, n.Writer)
	default:
		return fmt.Errorf("unsupported GoUploads SQL dialect %q", dialect)
	}
	for _, group := range []struct {
		ledger string
		tables []string
	}{
		{n.FileMigrations, files},
		{n.OutboxMigrations, []string{n.Jobs, n.FailedJobs, n.Idempotency}},
	} {
		var exists bool
		if err := pool.QueryRowContext(ctx, q, group.ledger).Scan(&exists); err != nil {
			return err
		}
		if exists {
			continue
		}
		for _, table := range group.tables {
			if err := pool.QueryRowContext(ctx, q, table).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("GoUploads table %q already exists without its migration ledger %q; choose another name or migrate explicitly", table, group.ledger)
			}
		}
	}
	return nil
}
