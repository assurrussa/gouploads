package tablenames

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"

	"github.com/assurrussa/gouploads/internal/uploadtables"
)

const DefaultPrefix = "gouploads_"

type Names struct {
	Files, PrimaryLocks, Finalizations, FileDeletions, Writer, TUSSessions string
	Jobs, FailedJobs, Idempotency, FileMigrations, OutboxMigrations        string
}

// Options configures one database layout. Nil Prefix retains the default;
// an explicit empty prefix selects unprefixed names. Nonempty Overrides
// take precedence, including for the two migration ledgers.
type Options struct {
	Prefix    *string
	Overrides Names
}

var logical = Names{
	Files: "files", PrimaryLocks: "primary_locks", Finalizations: "finalizations",
	FileDeletions: "file_deletions", Writer: "writer", TUSSessions: "tus_sessions",
	Jobs: "jobs", FailedJobs: "jobs_failed", Idempotency: "outbox_idempotency_keys",
	FileMigrations: "schema_versions", OutboxMigrations: "outbox_schema_versions",
}

func fields(n *Names) []*string {
	return []*string{
		&n.Files, &n.PrimaryLocks, &n.Finalizations, &n.FileDeletions, &n.Writer,
		&n.TUSSessions, &n.Jobs, &n.FailedJobs, &n.Idempotency, &n.FileMigrations, &n.OutboxMigrations,
	}
}

func Resolve(opts Options) (Names, error) {
	prefix := DefaultPrefix
	if opts.Prefix != nil {
		prefix = *opts.Prefix
	}
	n := opts.Overrides
	seen := map[string]bool{}
	defaults := fields(&logical)
	for i, name := range fields(&n) {
		if *name == "" {
			*name = prefix + *defaults[i]
		}
		if err := uploadtables.Validate(*name); err != nil {
			return Names{}, err
		}
		if seen[*name] {
			return Names{}, fmt.Errorf("duplicate GoUploads SQL identifier %q", *name)
		}
		seen[*name] = true
	}
	return n, nil
}

func Quote(dialect, name string) string {
	if dialect == "mysql" {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

var migrationIdentifier = regexp.MustCompile(`\bgouploads_[a-z0-9_]+\b`)

// MigrationFS changes only identifiers from bundled, trusted migration files.
// Application data and values never pass through this transformation.
func (n Names) MigrationFS(source fs.FS, dialect string) fs.FS {
	defaults := fields(&logical)
	current := fields(&n)
	replacements := make(map[string]string, len(defaults))
	for i, name := range defaults {
		replacements[DefaultPrefix+*name] = *current[i]
	}
	defaultNames, _ := Resolve(Options{})
	identity := fmt.Sprintf("%+v", n)
	return migrationFS{source: source, rewrite: func(sql []byte) []byte {
		return migrationIdentifier.ReplaceAllFunc(sql, func(token []byte) []byte {
			name := string(token)
			if replacement, ok := replacements[name]; ok {
				return []byte(Quote(dialect, replacement))
			}
			if n == defaultNames {
				return token
			}
			// SQLite index names are database-wide and MySQL identifiers
			// have length limits. Keep generated names stable and short.
			sum := sha256.Sum256([]byte(identity + ":" + name))
			return []byte(fmt.Sprintf("gouploads_idx_%x", sum[:12]))
		})
	}}
}

type migrationFS struct {
	source  fs.FS
	rewrite func([]byte) []byte
}

func (m migrationFS) Open(name string) (fs.File, error) {
	file, err := m.source.Open(name)
	if err != nil || !strings.HasSuffix(name, ".sql") {
		return file, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, err
	}
	return &migrationFile{Reader: bytes.NewReader(m.rewrite(data)), info: info}, nil
}

type migrationFile struct {
	*bytes.Reader
	info fs.FileInfo
}

func (f *migrationFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (*migrationFile) Close() error                 { return nil }
