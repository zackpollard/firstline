package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestCheckSchemaNeverMigrates(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, _ *clock.Fake, exec storetest.Exec) {
		ctx := t.Context()
		if err := s.CheckSchema(ctx); err != nil {
			t.Fatal(err)
		}
		mismatch := func(want string) {
			t.Helper()
			for range 2 {
				if err := s.CheckSchema(ctx); err == nil || !strings.Contains(err.Error(), want) {
					t.Fatal(err)
				}
			}
		}
		exec("INSERT INTO schema_migrations(version,applied_at) VALUES (99999,0)")
		mismatch("ahead")
		if err := s.Migrate(ctx); err == nil || !strings.Contains(err.Error(), "run a newer Firstline") {
			t.Fatal(err)
		}
		exec("DELETE FROM schema_migrations")
		mismatch("behind")
		exec("DROP TABLE schema_migrations")
		mismatch("behind")
		exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY)")
	})
}

// A version that doesn't know the column approves without a passkey, for people who count on being asked. It
// only compares numbers, so nothing else may come with that one, or somebody releases the other part first.
func TestAnOlderVersionCannotSkipThePasskey(t *testing.T) {
	files, err := filepath.Glob("migrations/*.sql")
	must(t, err)
	found := 0
	for _, file := range files {
		text, err := os.ReadFile(file)
		must(t, err)
		if strings.Contains(string(text), "signs_approvals") {
			if found++; strings.Count(string(text), ";") != 1 {
				t.Error(file, "does more than that")
			}
		}
	}
	if found != 1 {
		t.Error(found, "migrations have the column")
	}
}
