// Package store is the only package that speaks SQL. It runs on SQLite and
// Postgres with one set of queries: write them with ? placeholders and stick to
// what both dialects support.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // registers the pgx driver
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

type dialect int

const (
	dialectSQLite dialect = iota
	dialectPostgres
)

// Store is the database. Its methods join the transaction in the context when
// there is one, so services can compose them inside Tx.
type Store struct {
	db      *sql.DB
	dialect dialect
	clock   clock.Clock
	writing chan struct{} // holds one token while somebody writes to SQLite; nil for Postgres
}

// Open connects to a database URL: sqlite:///path/to/file.db or postgres://...
func Open(ctx context.Context, databaseURL string, clk clock.Clock) (*Store, error) {
	s := &Store{clock: clk}
	switch {
	case strings.HasPrefix(databaseURL, "postgres://"), strings.HasPrefix(databaseURL, "postgresql://"):
		db, err := sql.Open("pgx", databaseURL)
		if err != nil {
			return nil, fmt.Errorf("open postgres: %w", err)
		}
		db.SetMaxOpenConns(20)
		db.SetMaxIdleConns(5)
		db.SetConnMaxLifetime(30 * time.Minute)
		s.db, s.dialect = db, dialectPostgres
	case strings.HasPrefix(databaseURL, "sqlite://"):
		path := strings.TrimPrefix(databaseURL, "sqlite://")
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
		// SQLite would let everyone read a file it creates. Its journals copy the mode.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // the operator names the file
		if err != nil {
			return nil, fmt.Errorf("create database: %w", err)
		}
		f.Close()
		// Immediate transactions take the write lock up front, so two writers
		// queue on busy_timeout instead of failing halfway through.
		q := url.Values{"_txlock": {"immediate"}, "_pragma": {
			"busy_timeout(10000)", "journal_mode(WAL)", "synchronous(NORMAL)", "foreign_keys(1)",
		}}
		db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		db.SetMaxOpenConns(8)
		s.writing = make(chan struct{}, 1)
		s.db, s.dialect = db, dialectSQLite
	default:
		return nil, domain.Invalid("database", "must start with sqlite:// or postgres://")
	}
	if err := s.db.PingContext(ctx); err != nil {
		s.db.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// Replicated reports whether several processes can share this database.
func (s *Store) Replicated() bool { return s.dialect == dialectPostgres }

// Migrate brings the schema up to date. Concurrent replicas take turns.
func (s *Store) Migrate(ctx context.Context) error {
	if s.dialect == dialectPostgres {
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock(4602541)`); err != nil {
			return fmt.Errorf("lock for migration: %w", err)
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(4602541)`)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at BIGINT NOT NULL)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}
	names, err := fs.Glob(migrationFiles, "migrations/*.sql")
	if err != nil {
		return err
	}
	sort.Strings(names)
	var current int
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return err
	}
	newest := 0
	for _, name := range names {
		version, err := strconv.Atoi(strings.SplitN(filepath.Base(name), "_", 2)[0])
		if err != nil {
			return fmt.Errorf("migration %s has no number: %w", name, err)
		}
		newest = version
		if version <= current {
			continue
		}
		body, err := migrationFiles.ReadFile(name)
		if err != nil {
			return err
		}
		serial := "INTEGER PRIMARY KEY AUTOINCREMENT"
		if s.dialect == dialectPostgres {
			serial = "BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
		}
		err = s.Tx(ctx, func(ctx context.Context) error {
			if _, err := s.q(ctx).ExecContext(ctx, strings.ReplaceAll(string(body), "{{serial}}", serial)); err != nil {
				return err
			}
			if step := steps[version]; step != nil {
				if err := step(s, ctx); err != nil {
					return err
				}
			}
			_, err := s.exec(ctx, `INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, version, ms(s.clock.Now()))
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
	}
	if current > newest {
		return fmt.Errorf("the database is at schema %d but this version only knows %d; run a newer Firstline", current, newest)
	}
	return nil
}

type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type txKey struct{}

type txState struct {
	tx     *sql.Tx
	events []domain.Event
	after  []func()
}

// turn waits until this writer may go. SQLite has one writer at a time and lets
// whoever asks at the right moment go next, so on a slow disk somebody can lose every
// time. A channel hands out turns in the order they were asked for.
func (s *Store) turn(ctx context.Context) (done func(), err error) {
	if s.writing == nil {
		return func() {}, nil
	}
	select {
	case s.writing <- struct{}{}:
		return sync.OnceFunc(func() { <-s.writing }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(30 * time.Second):
		return nil, errors.New("the database has been busy for 30 seconds")
	}
}

// turnFor is turn for a statement on its own. Reads and statements inside a
// transaction need none.
func (s *Store) turnFor(ctx context.Context, query string) (done func(), err error) {
	if strings.HasPrefix(strings.TrimSpace(query), "SELECT") {
		return func() {}, nil
	}
	if _, inside := ctx.Value(txKey{}).(*txState); inside {
		return func() {}, nil
	}
	return s.turn(ctx)
}

// Tx runs fn in a transaction carried by the context. Inside fn, use only the
// context fn was given. A nested Tx joins the outer one.
func (s *Store) Tx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txKey{}).(*txState); ok {
		return fn(ctx)
	}
	done, err := s.turn(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer done()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	state := &txState{tx: tx}
	defer tx.Rollback()
	ctx = context.WithValue(ctx, txKey{}, state)
	if err := fn(ctx); err != nil {
		return err
	}
	if err := s.flushEvents(ctx, state); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	done() // before the hooks, which may write
	for _, f := range state.after {
		f()
	}
	return nil
}

// View runs fn on one unchanging view of the database, so that what it reads fits
// together whatever others write meanwhile. fn must only read.
func (s *Store) View(ctx context.Context, fn func(ctx context.Context) error) error {
	options := &sql.TxOptions{ReadOnly: true}
	if s.Replicated() {
		options.Isolation = sql.LevelRepeatableRead
	}
	tx, err := s.db.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	return fn(context.WithValue(ctx, txKey{}, &txState{tx: tx}))
}

// RetryTx is like Tx, but retries an outermost Postgres transaction up to three
// times after a deadlock or serialization failure. fn must not change anything
// outside the database. Use AfterCommit for effects that must happen once.
func (s *Store) RetryTx(ctx context.Context, fn func(context.Context) error) error {
	if !s.Replicated() || ctx.Value(txKey{}) != nil {
		return s.Tx(ctx, fn)
	}
	for retries := 0; ; retries++ {
		err := s.Tx(ctx, fn)
		pg, ok := errors.AsType[*pgconn.PgError](err)
		if retries == 3 || !ok || pg.Code != "40P01" && pg.Code != "40001" {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5*time.Millisecond + rand.N(20*time.Millisecond)): //nolint:gosec // retry jitter
		}
	}
}

// AfterCommit runs f once the surrounding transaction commits, or now if there is none.
func (s *Store) AfterCommit(ctx context.Context, f func()) {
	if state, ok := ctx.Value(txKey{}).(*txState); ok {
		state.after = append(state.after, f)
		return
	}
	f()
}

func (s *Store) q(ctx context.Context) querier {
	if state, ok := ctx.Value(txKey{}).(*txState); ok {
		return state.tx
	}
	return s.db
}

// rebind turns ? into $1, $2 for Postgres. Queries never contain a literal ?.
func (s *Store) rebind(query string) string {
	if s.dialect == dialectSQLite {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (s *Store) exec(ctx context.Context, query string, args ...any) (int64, error) {
	done, err := s.turnFor(ctx, query)
	if err != nil {
		return 0, err
	}
	defer done()
	res, err := s.q(ctx).ExecContext(ctx, s.rebind(query), args...)
	if err != nil {
		return 0, translate(err)
	}
	return res.RowsAffected()
}

// execOne is exec for a statement that must change exactly one row.
func (s *Store) execOne(ctx context.Context, query string, args ...any) error {
	n, err := s.exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.ErrNotFound
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

// all collects every row.
func all[T any](ctx context.Context, s *Store, scan func(scanner) (T, error), query string, args ...any) ([]T, error) {
	done, err := s.turnFor(ctx, query)
	if err != nil {
		return nil, err
	}
	defer done()
	rows, err := s.q(ctx).QueryContext(ctx, s.rebind(query), args...)
	if err != nil {
		return nil, translate(err)
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// one returns a single row or ErrNotFound.
func one[T any](ctx context.Context, s *Store, scan func(scanner) (T, error), query string, args ...any) (T, error) {
	done, err := s.turnFor(ctx, query)
	if err != nil {
		var none T
		return none, err
	}
	defer done()
	v, err := scan(s.q(ctx).QueryRowContext(ctx, s.rebind(query), args...))
	// Postgres can't hold a null character or broken UTF-8, so no row has such a key.
	pg, refused := errors.AsType[*pgconn.PgError](err)
	if errors.Is(err, sql.ErrNoRows) || refused && pg.Code == "22021" {
		return v, domain.ErrNotFound
	}
	return v, err
}

// taken explains a clash over something people choose, by the name Postgres gives the constraint.
var taken = map[string]string{
	"users_email_key":              "An account already uses this email address.",
	"sources_name_key":             "A source already has this name.",
	"monitors_name_key":            "A monitor already has this name.",
	"monitors_slug_key":            "A heartbeat already uses this slug.",
	"runners_name_key":             "A runner already has this name.",
	"component_groups_slug_key":    "A component group already uses this slug.",
	"components_slug_key":          "A component already uses this slug.",
	"rotas_slug_key":               "A rota already uses this slug.",
	"escalation_policies_slug_key": "An escalation policy already uses this slug.",
	"runbooks_slug_key":            "A runbook already uses this slug.",
	"mcp_servers_slug_key":         "A tool server already uses this slug.",
	"passkeys_credential_key":      "Firstline has this passkey already.",
}

func duplicate(constraint, detail string) error {
	if reason, ok := taken[constraint]; ok {
		return domain.Conflict("%s", reason)
	}
	return fmt.Errorf("%w: %s", domain.ErrConflict, detail)
}

// translate turns constraint violations into domain errors.
func translate(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		switch pg.Code {
		case "23505":
			return duplicate(pg.ConstraintName, pg.ConstraintName)
		case "23503":
			return fmt.Errorf("%w: %s", domain.ErrNotFound, pg.ConstraintName)
		}
	}
	var lite *sqlite.Error
	if errors.As(err, &lite) {
		switch lite.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			// It ends in "UNIQUE constraint failed: components.slug (2067)".
			_, column, _ := strings.Cut(lite.Error(), "UNIQUE constraint failed: ")
			column, _, _ = strings.Cut(column, " ")
			return duplicate(strings.Replace(column, ".", "_", 1)+"_key", lite.Error())
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return fmt.Errorf("%w: a referenced object doesn't exist", domain.ErrNotFound)
		}
	}
	return err
}

// Column conversions ----------------------------------------------------------

func ms(t time.Time) int64 { return t.UnixMilli() }

func msPtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

// timeCol scans a BIGINT of unix milliseconds.
type timeCol struct{ t *time.Time }

func (c timeCol) Scan(src any) error {
	v, ok := src.(int64)
	if !ok {
		return fmt.Errorf("expected milliseconds, got %T", src)
	}
	*c.t = time.UnixMilli(v).UTC()
	return nil
}

type timePtrCol struct{ t **time.Time }

func (c timePtrCol) Scan(src any) error {
	if src == nil {
		*c.t = nil
		return nil
	}
	v, ok := src.(int64)
	if !ok {
		return fmt.Errorf("expected milliseconds, got %T", src)
	}
	t := time.UnixMilli(v).UTC()
	*c.t = &t
	return nil
}

// jsonCol scans a TEXT column holding JSON into v.
type jsonCol struct{ v any }

func (c jsonCol) Scan(src any) error {
	switch data := src.(type) {
	case nil:
		return nil
	case string:
		return json.Unmarshal([]byte(data), c.v)
	case []byte:
		return json.Unmarshal(data, c.v)
	default:
		return fmt.Errorf("expected JSON text, got %T", src)
	}
}

// asJSON encodes v for a TEXT column. Nil slices and maps become [] and {}.
func asJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("store: %T doesn't encode: %v", v, err)) // only our own types get here
	}
	if string(b) == "null" {
		switch v.(type) {
		case map[string]string, map[string]any:
			return "{}"
		case *domain.ChangeSettings:
			return "null"
		case json.RawMessage:
			return "{}"
		default:
			return "[]"
		}
	}
	return string(b)
}

// in expands to (?, ?, ...) and the arguments for it. An empty list matches nothing.
func in[T any](values []T) (string, []any) {
	if len(values) == 0 {
		return "(NULL)", nil
	}
	args := make([]any, len(values))
	for i, v := range values {
		args[i] = v
	}
	return "(" + strings.TrimSuffix(strings.Repeat("?,", len(values)), ",") + ")", args
}
