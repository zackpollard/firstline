package storetest

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/store"
)

// Exec runs a statement written with ? placeholders, outside any transaction of the
// store. It's for rows whose writers live in another package.
type Exec func(query string, args ...any)

// EachExec is Each for tests that also need to write rows directly.
func EachExec(t *testing.T, fn func(t *testing.T, s *store.Store, clk *clock.Fake, exec Exec)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		clk, path := clock.NewFake(Start), filepath.Join(t.TempDir(), "test.db")
		s := open(t, "sqlite://"+path, clk)
		fn(t, s, clk, direct(t, "sqlite", "file:"+path+"?_pragma=busy_timeout(10000)", false))
	})
	dsn := os.Getenv("FIRSTLINE_TEST_POSTGRES_DSN")
	if dsn == "" {
		return
	}
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		clk, url := clock.NewFake(Start), postgresDatabase(t, dsn)
		s := open(t, url, clk)
		fn(t, s, clk, direct(t, "pgx", url, true))
	})
}

func direct(t testing.TB, driver, dsn string, numbered bool) Exec {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return func(query string, args ...any) {
		t.Helper()
		for i := 1; numbered && strings.Contains(query, "?"); i++ {
			query = strings.Replace(query, "?", fmt.Sprintf("$%d", i), 1)
		}
		if _, err := db.Exec(query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
}
