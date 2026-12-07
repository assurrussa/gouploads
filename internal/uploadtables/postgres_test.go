package uploadtables_test

import (
	"testing"

	"github.com/assurrussa/gouploads/internal/uploadtables"
)

func TestPostgresTableNamesAndLockKeys(t *testing.T) {
	legacy, err := uploadtables.PrefixPostgres("", uploadtables.PostgresNames{})
	if err != nil {
		t.Fatal(err)
	}
	if legacy.FinalizationLockKey("id") != "gouploads:finalize:id" ||
		legacy.PrimaryLockKey("product", 4) != "gouploads:primary:product:4" {
		t.Fatal("legacy advisory locks changed")
	}
	custom, err := uploadtables.PrefixPostgres("media_", uploadtables.PostgresNames{Jobs: "custom_jobs"})
	if err != nil {
		t.Fatal(err)
	}
	if custom.Files != "media_files" || custom.Jobs != "custom_jobs" {
		t.Fatal(custom)
	}
	if custom.FinalizationLockKey("id") == legacy.FinalizationLockKey("id") ||
		custom.PrimaryLockKey("product", 4) == legacy.PrimaryLockKey("product", 4) {
		t.Fatal("named table reused the legacy lock")
	}
	want := `select f.id from "media_files" f left join "custom_jobs" j on j.id=f.id`
	if got := custom.SQL("select f.id from files f left join jobs j on j.id=f.id"); got != want {
		t.Fatal(got)
	}
	if _, err := uploadtables.PrefixPostgres("media_", uploadtables.PostgresNames{Files: "links"}); err == nil {
		t.Fatal("accepted shadowing name")
	}
}
