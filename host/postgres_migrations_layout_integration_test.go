//go:build integration

package host_test

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/assurrussa/gouploads/host"
)

func TestPostgresConfiguredMigrationsDoNotBlendLayouts(t *testing.T) {
	dsn := os.Getenv("GOUPLOADS_LAYOUT_PG_DSN")
	if dsn == "" {
		t.Skip("set GOUPLOADS_LAYOUT_PG_DSN to an isolated PostgreSQL test database")
	}
	ctx := t.Context()
	cfg, err := pgx.ParseConfig(dsn)
	require.NoError(t, err)
	admin := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = admin.Close() })
	schema := "gouploads_layout_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quoted := pgx.Identifier{schema}.Sanitize()
	_, err = admin.ExecContext(ctx, "create schema "+quoted)
	require.NoError(t, err)
	t.Cleanup(func() {
		clean, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := admin.ExecContext(clean, "drop schema "+quoted+" cascade")
		require.NoError(t, err)
	})
	cfg.RuntimeParams["search_path"] = schema
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = pool.Close() })
	_, err = pool.ExecContext(ctx, "create table jobs (marker text); insert into jobs values ('host')")
	require.NoError(t, err)
	require.NoError(t, host.MigratePostgresTables(ctx, pool, host.PostgresTableNames{}, "gouploads_schema_versions"))
	tables := host.PostgresTableNames{Files: "media_files", Sessions: "media_sessions", Finalizations: "media_handoffs", Deletions: "media_deletions", JobAssociations: "media_associations", Jobs: "media_jobs", FailedJobs: "media_failed"}
	for range 2 {
		require.NoError(t, host.MigratePostgresTables(ctx, pool, tables, "media_versions"))
	}
	for _, name := range []string{"files", "upload_sessions", tables.Files, tables.Sessions, tables.Finalizations, tables.Deletions, tables.JobAssociations} {
		var found bool
		require.NoError(t, pool.QueryRowContext(ctx, "select to_regclass($1) is not null", name).Scan(&found))
		require.True(t, found, name)
	}
	for _, target := range []string{"files", "missing_files"} {
		changed := tables
		changed.Files = target
		require.ErrorContains(t, host.MigratePostgresTables(ctx, pool, changed, "media_versions"), "different layout")
	}
	var marker string
	require.NoError(t, pool.QueryRowContext(ctx, "select marker from jobs").Scan(&marker))
	require.Equal(t, "host", marker)

	const hostVersion = 20261207171000
	var hostCalls int
	goose.AddNamedMigrationContext("20261207171000_host_only.go", func(context.Context, *sql.Tx) error {
		hostCalls++
		return nil
	}, nil)
	defer goose.ResetGlobalMigrations()
	require.NoError(t, host.MigratePostgresTables(ctx, pool, tables, "media_versions"))
	require.Zero(t, hostCalls, "host callback must not run in GoUploads provider")
	var count int
	require.NoError(t, pool.QueryRowContext(ctx, "select count(*) from media_versions where version_id=$1", hostVersion).Scan(&count))
	require.Zero(t, count, "GoUploads must not track the host version")
	provider, err := goose.NewProvider(goose.DialectPostgres, pool, nil, goose.WithTableName("host_only_versions"))
	require.NoError(t, err)
	_, err = provider.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, hostCalls)
}
