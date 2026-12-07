package tablenames

import (
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func TestTableLayouts(t *testing.T) {
	empty := ""
	custom := "project_"
	for _, tt := range []struct {
		name string
		opts Options
		jobs string
		tus  string
	}{
		{"default", Options{}, "gouploads_jobs", "gouploads_tus_sessions"},
		{"legacy without prefix", Options{Prefix: &empty}, "jobs", "tus_sessions"},
		{"prefix with override", Options{Prefix: &custom, Overrides: Names{TUSSessions: "uploads_in_progress"}}, "project_jobs", "uploads_in_progress"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			n, err := Resolve(tt.opts)
			if err != nil {
				t.Fatal(err)
			}
			if n.Jobs != tt.jobs || n.TUSSessions != tt.tus || n.FileMigrations == n.OutboxMigrations {
				t.Fatalf("unexpected layout: %+v", n)
			}
			src := fstest.MapFS{"01.sql": &fstest.MapFile{Data: []byte("CREATE TABLE gouploads_jobs (id int); CREATE INDEX gouploads_tus_expiry_idx ON gouploads_tus_sessions (expires_at);")}}
			for _, dialect := range []string{"mysql", "sqlite"} {
				rendered, err := fs.ReadFile(n.MigrationFS(src, dialect), "01.sql")
				if err != nil || !strings.Contains(string(rendered), "CREATE TABLE "+Quote(dialect, tt.jobs)) ||
					!strings.Contains(string(rendered), "ON "+Quote(dialect, tt.tus)) {
					t.Fatalf("%s migration mismatch: %s (%v)", dialect, rendered, err)
				}
			}
		})
	}
}

func TestRejectInvalidAndDuplicateIdentifiers(t *testing.T) {
	for _, o := range []Options{
		{Overrides: Names{Jobs: "invalid-name"}},
		{Overrides: Names{Jobs: "schema.jobs"}},
		{Overrides: Names{Jobs: "gouploads_files"}},
		{Overrides: Names{Jobs: strings.Repeat("a", 64)}},
		{Overrides: Names{OutboxMigrations: "gouploads_schema_versions"}},
	} {
		if _, err := Resolve(o); err == nil {
			t.Fatalf("accepted invalid layout %+v", o)
		}
	}
}
