package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync/atomic"

	"modernc.org/sqlite"
)

// CountQueriesForTest opens a store's SQLite file again through a driver that counts.
func (s *Store) CountQueriesForTest(path string) *atomic.Int64 {
	c := &countingDriver{dsn: "file:" + path}
	s.db.Close()
	s.db = sql.OpenDB(c)
	return &c.queries
}

type countingDriver struct {
	sqlite  sqlite.Driver
	dsn     string
	queries atomic.Int64
}

func (d *countingDriver) Driver() driver.Driver { return &d.sqlite }
func (d *countingDriver) Connect(context.Context) (driver.Conn, error) {
	conn, err := d.sqlite.Open(d.dsn)
	return countingConn{conn, d}, err
}

type countingConn struct {
	driver.Conn
	d *countingDriver
}

func (c countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.d.queries.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
}
