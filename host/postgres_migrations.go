package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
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

var postgresMigrationObject = regexp.MustCompile(
	`\b(?:files_slug_idx|files_documents_user_idx|files_documents_manager_idx|idx_files_created_at|` +
		`idx_files_deleted_at|idx_files_mime_type|idx_files_file_type|files_documents_idx|upload_sessions_expiry_idx|` +
		`upload_finalizations_file_idx|file_deletions_pending_idx|upload_sessions_status_check|upload_sessions_expiry_all_idx|` +
		`files_primary_unique_idx|file_job_associations_lookup)\b`,
)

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
	layout, err := newPostgresMigrationLayout(ctx, pool, resolved, ledger)
	if err != nil {
		return err
	}
	if err := layout.prepare(ctx); err != nil {
		return err
	}
	migrations, err := postgresMigrationsFS(resolved)
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(
		goose.DialectPostgres, pool, migrations, goose.WithTableName(ledger), goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return err
	}
	if _, err := provider.Up(ctx); err != nil {
		return err
	}
	return layout.checkFiles(ctx, true)
}

const legacyPostgresMigrationLedger = "gouploads_schema_versions"

type postgresMigrationLayout struct {
	pool   *sql.DB
	names  PostgresTableNames
	files  []string
	schema string
	ledger string
}

func postgresFileTables(names PostgresTableNames) []string {
	return []string{names.Files, names.Sessions, names.Finalizations, names.Deletions, names.JobAssociations}
}

func (l postgresMigrationLayout) conflicts(name string) bool {
	return slices.Contains(l.files, name) || name == l.names.Jobs || name == l.names.FailedJobs
}

func newPostgresMigrationLayout(
	ctx context.Context, pool *sql.DB, names PostgresTableNames, ledger string,
) (postgresMigrationLayout, error) {
	layout := postgresMigrationLayout{pool: pool, names: names, files: postgresFileTables(names), ledger: ledger}
	if layout.conflicts(ledger) {
		return postgresMigrationLayout{}, errors.New("GoUploads PostgreSQL migration ledger conflicts with a table")
	}
	var schemas int
	err := pool.QueryRowContext(ctx, "select current_schema(), cardinality(current_schemas(false))").
		Scan(&layout.schema, &schemas)
	if err != nil {
		return postgresMigrationLayout{}, err
	}
	if schemas != 1 {
		return postgresMigrationLayout{}, errors.New("GoUploads PostgreSQL layout requires exactly one schema in search_path")
	}
	return layout, nil
}

func (l postgresMigrationLayout) exists(ctx context.Context, name string) (bool, error) {
	var present bool
	err := l.pool.QueryRowContext(ctx,
		"select to_regclass(format('%I.%I', $1::text, $2::text)) is not null", l.schema, name,
	).Scan(&present)
	return present, err
}

func (l postgresMigrationLayout) checkFiles(ctx context.Context, requirePresent bool) error {
	for _, table := range l.files {
		found, err := l.exists(ctx, table)
		if err != nil {
			return err
		}
		if requirePresent && !found {
			return fmt.Errorf("GoUploads PostgreSQL ledger %q does not match table %q", l.ledger, table)
		}
		if !requirePresent && found {
			return fmt.Errorf("GoUploads PostgreSQL table %q already exists without ledger %q", table, l.ledger)
		}
	}
	return nil
}

func (l postgresMigrationLayout) prepare(ctx context.Context) error {
	hasLedger, err := l.exists(ctx, l.ledger)
	if err != nil {
		return err
	}
	legacy, _ := uploadtables.ResolvePostgres(PostgresTableNames{})
	if l.ledger == legacyPostgresMigrationLedger && !slices.Equal(l.files, postgresFileTables(legacy)) {
		return errors.New("custom GoUploads PostgreSQL file names require a separate migration ledger")
	}
	if !hasLedger {
		if err := l.checkFiles(ctx, false); err != nil {
			return err
		}
	}
	if l.ledger == legacyPostgresMigrationLedger {
		return nil
	}
	return l.bindLedger(ctx, hasLedger)
}

func (l postgresMigrationLayout) bindLedger(ctx context.Context, hasLedger bool) error {
	key := sha256.Sum256([]byte(l.ledger))
	name := "gouploads_layout_" + hex.EncodeToString(key[:12])
	if l.conflicts(name) || name == l.ledger {
		return errors.New("GoUploads PostgreSQL layout record conflicts with a table")
	}
	hasMeta, err := l.exists(ctx, name)
	if err != nil {
		return err
	}
	if hasLedger && !hasMeta {
		return fmt.Errorf("GoUploads PostgreSQL ledger %q has no layout record", l.ledger)
	}
	tx, err := l.pool.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	meta := pgx.Identifier{l.schema, name}.Sanitize()
	sum := sha256.Sum256([]byte(strings.Join(l.files, "\x00")))
	want := hex.EncodeToString(sum[:])
	if !hasLedger {
		if err := initPostgresLayoutRecord(ctx, tx, meta, want); err != nil {
			return err
		}
	}
	var got string
	if err := tx.QueryRowContext(ctx, "select layout from "+meta+" where id=1").Scan(&got); err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("GoUploads PostgreSQL ledger %q belongs to a different layout", l.ledger)
	}
	return tx.Commit()
}

// meta is a schema-qualified identifier quoted by pgx.Identifier.Sanitize.
func initPostgresLayoutRecord(ctx context.Context, tx *sql.Tx, meta, signature string) error {
	if _, err := tx.ExecContext(ctx,
		"create table if not exists "+meta+" (id smallint primary key check (id=1), layout text not null)",
	); err != nil {
		return err
	}
	//nolint:gosec // meta is a quoted identifier; the signature is a bound value.
	_, err := tx.ExecContext(ctx, "insert into "+meta+" values (1,$1) on conflict do nothing", signature)
	return err
}
