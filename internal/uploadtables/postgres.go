package uploadtables

import (
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
)

// PostgresNames selects GoUploads tables and the Outbox names used by
// read-only diagnostics on the PostgreSQL runtime.
type PostgresNames struct {
	Files, Sessions, Finalizations, Deletions, JobAssociations string
	Jobs, FailedJobs                                           string
}

var (
	defaults = PostgresNames{
		"files", "upload_sessions", "upload_finalizations", "file_deletions", "file_job_associations", "jobs", "jobs_failed",
	}
	pgToken = regexp.MustCompile(`\b(files|upload_sessions|` +
		`upload_finalizations|file_deletions|file_job_associations|jobs|jobs_failed)\b`)
)

func PrefixPostgres(prefix string, n PostgresNames) (PostgresNames, error) {
	current := []*string{&n.Files, &n.Sessions, &n.Finalizations, &n.Deletions, &n.JobAssociations, &n.Jobs, &n.FailedJobs}
	names := []string{
		defaults.Files, defaults.Sessions, defaults.Finalizations, defaults.Deletions,
		defaults.JobAssociations, defaults.Jobs, defaults.FailedJobs,
	}
	for i, value := range current {
		if *value == "" {
			*value = prefix + names[i]
		}
	}
	return ResolvePostgres(n)
}

func ResolvePostgres(names PostgresNames) (PostgresNames, error) {
	current := []*string{
		&names.Files, &names.Sessions, &names.Finalizations, &names.Deletions, &names.JobAssociations, &names.Jobs, &names.FailedJobs,
	}
	historical := []string{
		defaults.Files, defaults.Sessions, defaults.Finalizations, defaults.Deletions,
		defaults.JobAssociations, defaults.Jobs, defaults.FailedJobs,
	}
	seen := map[string]bool{
		"c": true, "links": true, "evidence": true, "requested": true, "f": true, "d": true, "j": true, "l": true, "t": true,
	}
	for i, name := range current {
		if *name == "" {
			*name = historical[i]
		}
		if err := Validate(*name); err != nil {
			return PostgresNames{}, err
		}
		if seen[*name] {
			return PostgresNames{}, fmt.Errorf("duplicate or reserved GoUploads table name %q", *name)
		}
		seen[*name] = true
	}
	return names, nil
}

func (n PostgresNames) SQL(statement string) string {
	if n == defaults || n == (PostgresNames{}) {
		return statement
	}
	return pgToken.ReplaceAllStringFunc(statement, func(token string) string {
		var name string
		switch token {
		case "files":
			name = n.Files
		case "upload_sessions":
			name = n.Sessions
		case "upload_finalizations":
			name = n.Finalizations
		case "file_deletions":
			name = n.Deletions
		case "file_job_associations":
			name = n.JobAssociations
		case "jobs":
			name = n.Jobs
		default:
			name = n.FailedJobs
		}
		return pgx.Identifier{name}.Sanitize()
	})
}

// FinalizationLockKey is shared by file handoff and TUS cleanup. Keep the
// historical key for the historical table so rolling upgrades still serialize.
func (n PostgresNames) FinalizationLockKey(key string) string {
	if n.Finalizations == "" || n.Finalizations == defaults.Finalizations {
		return "gouploads:finalize:" + key
	}
	return "gouploads:finalize:table:" + n.Finalizations + ":" + key
}

func (n PostgresNames) PrimaryLockKey(objectType string, objectID int64) string {
	if n.Files == "" || n.Files == defaults.Files {
		return fmt.Sprintf("gouploads:primary:%s:%d", objectType, objectID)
	}
	return fmt.Sprintf("gouploads:primary:table:%s:%s:%d", n.Files, objectType, objectID)
}
