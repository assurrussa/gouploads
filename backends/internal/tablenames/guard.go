package tablenames

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"slices"
	"strings"
)

type migrationGroup struct {
	ledger string
	tables []string
}

func (n Names) migrationGroups(dialect string) []migrationGroup {
	files := []string{n.Files, n.PrimaryLocks, n.Finalizations, n.FileDeletions, n.TUSSessions}
	if dialect == "sqlite" {
		files = append(files, n.Writer)
	}
	return []migrationGroup{
		{n.FileMigrations, files},
		{n.OutboxMigrations, []string{n.Jobs, n.FailedJobs, n.Idempotency}},
	}
}

// GuardMigration prevents a layout from adopting tables of another
// application or reusing a ledger bound to different table names.
func (n Names) GuardMigration(ctx context.Context, dialect string, pool *sql.DB) error {
	if pool == nil {
		return fmt.Errorf("GoUploads table migration requires a database pool")
	}
	var q string
	switch dialect {
	case "mysql":
		q = "SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema=DATABASE() AND table_name=?)"
	case "sqlite":
		q = "SELECT EXISTS(SELECT 1 FROM main.sqlite_schema WHERE name=? COLLATE NOCASE)"
	default:
		return fmt.Errorf("unsupported GoUploads SQL dialect %q", dialect)
	}
	exists := func(name string) (bool, error) {
		var result bool
		err := pool.QueryRowContext(ctx, q, name).Scan(&result)
		return result, err
	}
	defaults, _ := Resolve(Options{})
	groups := n.migrationGroups(dialect)
	defaultGroups := defaults.migrationGroups(dialect)
	type binding struct {
		group       migrationGroup
		ledgerFound bool
	}
	var bindings []binding
	for i, group := range groups {
		ledger, err := exists(group.ledger)
		if err != nil {
			return err
		}
		if !ledger {
			for _, table := range group.tables {
				found, err := exists(table)
				if err != nil {
					return err
				}
				if found {
					return fmt.Errorf("GoUploads table %q already exists without its migration ledger %q; choose another name or migrate explicitly", table, group.ledger)
				}
			}
		}
		if group.ledger == defaultGroups[i].ledger {
			if !slices.Equal(group.tables, defaultGroups[i].tables) {
				return fmt.Errorf("custom GoUploads tables require a ledger other than %q", group.ledger)
			}
			continue
		}
		bindings = append(bindings, binding{group, ledger})
	}
	for _, b := range bindings {
		if err := n.bindLayout(ctx, dialect, pool, exists, b.group, b.ledgerFound); err != nil {
			return err
		}
	}
	return nil
}

func (n Names) bindLayout(ctx context.Context, dialect string, pool *sql.DB, exists func(string) (bool, error), group migrationGroup, ledger bool) error {
	sum := sha256.Sum256([]byte(group.ledger))
	key := fmt.Sprintf("gouploads_layout_%x", sum[:12])
	for _, name := range fields(&n) {
		if *name == key {
			return fmt.Errorf("GoUploads table %q conflicts with the layout record", key)
		}
	}
	found, err := exists(key)
	if err != nil {
		return err
	}
	if ledger && !found {
		return fmt.Errorf("GoUploads migration ledger %q has no layout record", group.ledger)
	}
	table := Quote(dialect, key)
	fingerprint := sha256.Sum256([]byte(strings.Join(group.tables, "\x00")))
	want := fmt.Sprintf("%x", fingerprint)
	if !ledger {
		if _, err := pool.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+table+
			" (id INTEGER PRIMARY KEY CHECK (id=1), layout CHAR(64) NOT NULL)"); err != nil {
			return err
		}
		insert := "INSERT INTO " + table + " (id,layout) VALUES (1,?) ON CONFLICT(id) DO NOTHING"
		if dialect == "mysql" {
			insert = "INSERT INTO " + table + " (id,layout) VALUES (1,?) ON DUPLICATE KEY UPDATE id=id"
		}
		// Also repairs an interrupted initial MySQL deployment that created
		// the metadata table before creating the ledger or any data table.
		if _, err := pool.ExecContext(ctx, insert, want); err != nil {
			return err
		}
	}
	var current string
	if err := pool.QueryRowContext(ctx, "SELECT layout FROM "+table+" WHERE id=1").Scan(&current); err != nil {
		return err
	}
	if current != want {
		return fmt.Errorf("GoUploads migration ledger %q belongs to a different layout", group.ledger)
	}
	return nil
}
