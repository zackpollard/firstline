package store_test

import (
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
		exec("DELETE FROM schema_migrations")
		mismatch("behind")
		exec("DROP TABLE schema_migrations")
		mismatch("behind")
		exec("CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY)")
	})
}
