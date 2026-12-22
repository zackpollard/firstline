// Package storetest opens throwaway databases for tests.
package storetest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	return open(t, "sqlite://"+SQLite(t), clk), clk
}

// migrated is an empty SQLite database with the current schema. Running every migration for
// every test took half of the time that the tests did.
var migrated = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "firstline-schema-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "schema.db")
	s, err := store.Open(context.Background(), "sqlite://"+path, clock.NewFake(Start))
	if err != nil {
		return nil, err
	}
	if err := errors.Join(s.Migrate(context.Background()), s.Close()); err != nil {
		return nil, err
	}
	if _, err := os.Stat(path + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("part of the schema is still in the write-ahead log")
	}
	return os.ReadFile(path)
})

// SQLite returns the path of a fresh, migrated database.
func SQLite(t testing.TB) string {
	t.Helper()
	schema, err := migrated()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(path, schema, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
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
	UpgradedSQL(t, version, rows, func(t *testing.T, s *store.Store, clk *clock.Fake, _ *sql.DB) { check(t, s, clk) })
}

// UpgradedSQL is Upgraded for a test that also looks at the tables themselves.
func UpgradedSQL(t *testing.T, version int, rows string, check func(t *testing.T, s *store.Store, clk *clock.Fake, db *sql.DB)) {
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
			check(t, s, clk, db)
		})
	}
}

// Dump reads every table, whatever tables there are, with a line for each row.
func Dump(t testing.TB, db *sql.DB) map[string]string {
	t.Helper()
	read := func(query string) (lines []string, err error) {
		rows, err := db.QueryContext(t.Context(), query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		columns, err := rows.Columns()
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			row, into, line := make([]sql.NullString, len(columns)), make([]any, len(columns)), make([]string, len(columns))
			for i := range row {
				into[i] = &row[i]
			}
			if err := rows.Scan(into...); err != nil {
				return nil, err
			}
			for i, v := range row {
				line[i] = v.String
			}
			lines = append(lines, strings.Join(line, "|"))
		}
		return lines, rows.Err()
	}
	names, err := read(`SELECT name FROM sqlite_master WHERE type = 'table'`)
	if err != nil {
		names, err = read(`SELECT tablename FROM pg_tables WHERE schemaname = 'public'`)
	}
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string]string{}
	for _, name := range names {
		lines, err := read("SELECT * FROM " + name)
		if err != nil {
			t.Fatal(err)
		}
		tables[name] = strings.Join(lines, "\n")
	}
	return tables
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
