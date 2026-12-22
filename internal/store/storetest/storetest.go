// Package storetest opens throwaway databases for tests.
package storetest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
)

// Start is the time a fresh test clock shows: a Sunday at noon UTC.
var Start = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

// New returns a migrated SQLite store and the fake clock it uses.
func New(t testing.TB) (*store.Store, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(Start)
	return open(t, "sqlite://"+filepath.Join(t.TempDir(), "test.db"), clk), clk
}

// Each runs fn on SQLite, and on Postgres too when FIRSTLINE_TEST_POSTGRES_DSN is set.
// Every Postgres run gets a database of its own.
func Each(t *testing.T, fn func(t *testing.T, s *store.Store, clk *clock.Fake)) {
	t.Helper()
	t.Run("sqlite", func(t *testing.T) {
		t.Parallel()
		s, clk := New(t)
		fn(t, s, clk)
	})
	dsn := os.Getenv("FIRSTLINE_TEST_POSTGRES_DSN")
	if dsn == "" {
		return
	}
	t.Run("postgres", func(t *testing.T) {
		t.Parallel()
		clk := clock.NewFake(Start)
		fn(t, open(t, postgresDatabase(t, dsn), clk), clk)
	})
}

// Postgres returns the URL of a fresh, migrated database, or skips the test.
func Postgres(t testing.TB) string {
	t.Helper()
	dsn := os.Getenv("FIRSTLINE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("FIRSTLINE_TEST_POSTGRES_DSN is not set")
	}
	return postgresDatabase(t, dsn)
}

// Upgraded opens a database of an earlier version, with these rows, in this one.
func Upgraded(t *testing.T, version int, rows string, check func(t *testing.T, s *store.Store, clk *clock.Fake)) {
	for _, driver := range []string{"sqlite", "pgx"} {
		t.Run(driver, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "old.db")
			dsn, url, serial := path, "sqlite://"+path, "INTEGER PRIMARY KEY AUTOINCREMENT"
			if driver == "pgx" {
				dsn = Postgres(t)
				url, serial = dsn, "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
			}
			files, err := filepath.Glob("../store/migrations/*.sql") // for any package in internal
			if err != nil || len(files) <= version {
				t.Fatal("no migrations", files, err)
			}
			db, err := sql.Open(driver, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var schema strings.Builder
			for _, file := range files[:version] {
				text, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				schema.WriteString(strings.ReplaceAll(string(text), "{{serial}}", serial))
			}
			fmt.Fprintf(&schema, `
 CREATE TABLE schema_migrations(version INTEGER PRIMARY KEY, applied_at BIGINT NOT NULL);
 INSERT INTO schema_migrations VALUES(%d,0);%s`, version, rows)
			if _, err = db.Exec(schema.String()); err != nil {
				t.Fatal(err)
			}
			clk := clock.NewFake(Start)
			s, err := store.Open(t.Context(), url, clk)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if s.CheckSchema(t.Context()) == nil {
				t.Fatal("accepted old schema")
			}
			if err = errors.Join(s.Migrate(t.Context()), s.CheckSchema(t.Context())); err != nil {
				t.Fatal(err)
			}
			check(t, s, clk)
		})
	}
}

func open(t testing.TB, databaseURL string, clk clock.Clock) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, databaseURL, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	return s
}

func postgresDatabase(t testing.TB, dsn string) string {
	t.Helper()
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	name := "fl_" + strings.ToLower(id.New("t")[2:])
	if _, err := admin.Exec(fmt.Sprintf(`CREATE DATABASE %s`, name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		admin.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS %s WITH (FORCE)`, name))
		admin.Close()
	})
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}
