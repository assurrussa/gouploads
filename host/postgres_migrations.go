package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/pressly/goose/v3"

	"github.com/assurrussa/gouploads/internal/uploadtables"
)

var postgresMigrationObject = regexp.MustCompile(`\b(?:files_slug_idx|files_documents_user_idx|files_documents_manager_idx|idx_files_created_at|idx_files_deleted_at|idx_files_mime_type|idx_files_file_type|files_documents_idx|upload_sessions_expiry_idx|upload_finalizations_file_idx|file_deletions_pending_idx|upload_sessions_status_check|upload_sessions_expiry_all_idx|files_primary_unique_idx|file_job_associations_lookup)\b`)

// postgresMigrationsFS returns the GoUploads file migrations for the supplied
// layout. Apply them with a distinct migration ledger for this layout and use
// the same names when constructing the runtime. The legacy filesystem is
// unchanged; this API doesn't execute migrations or rename existing data.
func postgresMigrationsFS(names PostgresTableNames) (fs.FS, error) {
	resolved, err := uploadtables.ResolvePostgres(names)
	if err != nil {
		return nil, err
	}
	base, err := MigrationsFS()
	if err != nil {
		return nil, err
	}
	legacy, _ := uploadtables.ResolvePostgres(PostgresTableNames{})
	// Outbox names are used only by reads and don't affect file migrations.
	resolved.Jobs, resolved.FailedJobs = legacy.Jobs, legacy.FailedJobs
	if resolved == legacy {
		return base, nil
	}
	return postgresMigrationFS{source: base, names: resolved}, nil
}

type postgresMigrationFS struct {
	source fs.FS
	names  PostgresTableNames
}

func (m postgresMigrationFS) Open(path string) (fs.File, error) {
	f, err := m.source.Open(path)
	if err != nil || !strings.HasSuffix(path, ".sql") {
		return f, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	body, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	sql := string(body)
	// The original upload_sessions table obtains this name implicitly.
	// Explicitly name it before rendering so the subsequent ALTER can use it.
	sql = strings.Replace(sql, "check (status in ('active', 'finalizing', 'ready'))",
		"constraint upload_sessions_status_check check (status in ('active', 'finalizing', 'ready'))", 1)
	sql = postgresMigrationObject.ReplaceAllStringFunc(sql, func(object string) string {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%+v:%s", m.names, object)))
		return fmt.Sprintf("gouploads_obj_%x", sum[:12])
	})
	return &postgresMigrationFile{Reader: bytes.NewReader([]byte(m.names.SQL(sql))), info: info}, nil
}

type postgresMigrationFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *postgresMigrationFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (*postgresMigrationFile) Close() error                 { return nil }

// MigratePostgresTables applies a configured file layout on a pool whose
// search path contains one explicit schema. It does not migrate Outbox tables;
// use the same layout on the runtime and serialize deployments.
func MigratePostgresTables(ctx context.Context, pool *sql.DB, names PostgresTableNames, ledger string) error {
	if pool == nil {
		return errors.New("GoUploads PostgreSQL migrations require a pool")
	}
	if err := uploadtables.Validate(ledger); err != nil {
		return err
	}
	resolved, err := uploadtables.ResolvePostgres(names)
	if err != nil {
		return err
	}
	files := []string{resolved.Files, resolved.Sessions, resolved.Finalizations, resolved.Deletions, resolved.JobAssociations}
	if slices.Contains(files, ledger) || ledger == resolved.Jobs || ledger == resolved.FailedJobs {
		return errors.New("GoUploads PostgreSQL migration ledger conflicts with a table")
	}
	var schema string
	var schemas int
	err = pool.QueryRowContext(ctx, "select current_schema(), cardinality(current_schemas(false))").Scan(&schema, &schemas)
	if err != nil {
		return err
	}
	if schemas != 1 {
		return errors.New("GoUploads PostgreSQL layout requires exactly one schema in search_path")
	}
	exists := func(name string) (bool, error) {
		var present bool
		err := pool.QueryRowContext(ctx, "select to_regclass(format('%I.%I', $1::text, $2::text)) is not null", schema, name).Scan(&present)
		return present, err
	}
	hasLedger, err := exists(ledger)
	if err != nil {
		return err
	}
	legacy, _ := uploadtables.ResolvePostgres(PostgresTableNames{})
	legacyFiles := []string{legacy.Files, legacy.Sessions, legacy.Finalizations, legacy.Deletions, legacy.JobAssociations}
	if ledger == "gouploads_schema_versions" && !slices.Equal(files, legacyFiles) {
		return errors.New("custom GoUploads PostgreSQL file names require a separate migration ledger")
	}
	if !hasLedger {
		for _, table := range files {
			found, err := exists(table)
			if err != nil {
				return err
			}
			if found {
				return fmt.Errorf("GoUploads PostgreSQL table %q already exists without ledger %q", table, ledger)
			}
		}
	}
	if ledger != "gouploads_schema_versions" {
		key := sha256.Sum256([]byte(ledger))
		name := fmt.Sprintf("gouploads_layout_%x", key[:12])
		if slices.Contains(files, name) || name == ledger || name == resolved.Jobs || name == resolved.FailedJobs {
			return errors.New("GoUploads PostgreSQL layout record conflicts with a table")
		}
		hasMeta, err := exists(name)
		if err != nil {
			return err
		}
		if hasLedger && !hasMeta {
			return fmt.Errorf("GoUploads PostgreSQL ledger %q has no layout record", ledger)
		}
		tx, err := pool.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()
		meta := pgx.Identifier{schema, name}.Sanitize()
		sum := sha256.Sum256([]byte(strings.Join(files, "\x00")))
		want := fmt.Sprintf("%x", sum)
		if !hasLedger {
			if _, err := tx.ExecContext(ctx, "create table if not exists "+meta+" (id smallint primary key check (id=1), layout text not null)"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "insert into "+meta+" values (1,$1) on conflict do nothing", want); err != nil {
				return err
			}
		}
		var got string
		if err := tx.QueryRowContext(ctx, "select layout from "+meta+" where id=1").Scan(&got); err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("GoUploads PostgreSQL ledger %q belongs to a different layout", ledger)
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	migrations, err := postgresMigrationsFS(resolved)
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, pool, migrations, goose.WithTableName(ledger), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		return err
	}
	if _, err := provider.Up(ctx); err != nil {
		return err
	}
	for _, table := range files {
		found, err := exists(table)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("GoUploads PostgreSQL ledger %q does not match table %q", ledger, table)
		}
	}
	return nil
}
