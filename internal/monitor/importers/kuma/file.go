package kuma

import (
	"context"
	"database/sql"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/zackpollard/firstline/internal/integration"
)

const (
	rowLimit = 2000
	tagLimit = 10 * rowLimit
	// recordLimit is how many bytes one record can have, whatever it says about itself.
	recordLimit = 1 << 20
)

var (
	errNotKuma = integration.Invalid("file", "This isn't Uptime Kuma's kuma.db.")
	errTooMany = integration.Invalid("file", "It has more than %d monitors, or far too many tags.", rowLimit)
	errDamaged = integration.Invalid("file", "Firstline couldn't read all of it. Copy it again while Uptime Kuma isn't running.")
)

// wanted are the settings to read, and whether each has to be there. Kuma's first version had
// those already.
var wanted = map[string]bool{
	"id": true, "name": true, "active": true, "interval": true, "url": true, "type": true, "hostname": true, "port": true, "keyword": true,
	"maxretries": false, "retry_interval": false, "timeout": false, "ignore_tls": false, "upside_down": false, "maxredirects": false,
	"accepted_statuscodes_json": false, "expiry_notification": false, "invert_keyword": false, "method": false, "headers": false, "proxy_id": false,
	"cache_bust": false, "ip_family": false, "dns_resolve_type": false, "dns_resolve_server": false, "conditions": false, "parent": false,
}

// present are columns that only matter for whether there's anything in them. What it is stays in
// the file.
var present = map[string]string{"has_body": "body", "has_login": "basic_auth_user"}

// Later versions say how it signs in, and leave an old user name where it was.
const authMethod = "auth_method"

// open reads the monitors. A file that somebody made to cause trouble gets no further than its
// time and these limits: only plain tables count, because a view can run forever, and a computed
// column isn't one that's asked for.
func open(ctx context.Context, path string) ([]row, error) {
	if !isSQLite(path) {
		return nil, errNotKuma
	}
	// Immutable has SQLite leave everything beside the file alone.
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}, "_pragma": {"trusted_schema(0)", "cell_size_check(1)", "query_only(1)"}}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?"+q.Encode())
	if err != nil {
		return nil, errNotKuma
	}
	defer db.Close()
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, errNotKuma
	}
	defer conn.Close()
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_LENGTH, recordLimit); err != nil {
		return nil, errNotKuma
	}
	tables, err := query(ctx, conn, 4, `SELECT name FROM sqlite_schema WHERE type = 'table' AND rootpage > 0 AND name IN ('monitor', 'tag', 'monitor_tag')`)
	if err != nil || len(tables) != 3 {
		return nil, errNotKuma
	}
	columns, err := query(ctx, conn, 1000, `SELECT name FROM pragma_table_info('monitor')`)
	if err != nil {
		return nil, errNotKuma
	}
	has := func(name string) bool {
		return slices.ContainsFunc(columns, func(c []string) bool { return c[0] == name })
	}
	var names, parts []string
	for name, needed := range wanted {
		if has(name) {
			names, parts = append(names, name), append(parts, "SUBSTR(CAST("+name+" AS TEXT), 1, 4001)")
		} else if needed {
			return nil, errNotKuma
		}
	}
	for name, column := range present {
		if name == "has_login" && has(authMethod) {
			column = authMethod
		}
		if has(column) {
			names, parts = append(names, name), append(parts, "CAST(COALESCE("+column+", '') NOT IN ('', 'null') AS TEXT)")
		}
	}
	cells, err := query(ctx, conn, rowLimit, `SELECT `+strings.Join(parts, ", ")+` FROM monitor ORDER BY id`)
	if err != nil {
		return nil, err
	}
	rows, index := make([]row, len(cells)), map[string]int{}
	for i, values := range cells {
		rows[i].cells = map[string]string{}
		for n, name := range names {
			rows[i].cells[name] = values[n]
		}
		index[rows[i].text("id")] = i
	}
	tags, err := query(ctx, conn, tagLimit, `SELECT CAST(l.monitor_id AS TEXT), SUBSTR(t.name, 1, 200), SUBSTR(COALESCE(l.value, ''), 1, 200) FROM monitor_tag l JOIN tag t ON t.id = l.tag_id ORDER BY l.id`)
	if err != nil {
		return nil, err
	}
	for _, t := range tags {
		if i, ok := index[t[0]]; ok {
			tag := t[1]
			if t[2] != "" {
				tag += "=" + t[2]
			}
			rows[i].tags = append(rows[i].tags, tag)
		}
	}
	return rows, nil
}

func isSQLite(path string) bool {
	f, err := os.Open(path) //nolint:gosec // Firstline named it
	if err != nil {
		return false
	}
	defer f.Close()
	begin := make([]byte, 16)
	_, err = io.ReadFull(f, begin)
	return err == nil && string(begin) == "SQLite format 3\x00"
}

// query returns every value as text, with nothing for NULL.
func query(ctx context.Context, conn *sql.Conn, limit int, text string) ([][]string, error) {
	rows, err := conn.QueryContext(ctx, text+" LIMIT ?", limit+1)
	if err != nil {
		return nil, errDamaged
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, errDamaged
	}
	var out [][]string
	for rows.Next() {
		if len(out) == limit {
			return nil, errTooMany
		}
		values, into := make([]sql.NullString, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if rows.Scan(into...) != nil {
			return nil, errDamaged
		}
		line := make([]string, len(columns))
		for i, v := range values {
			line[i] = strings.ToValidUTF8(v.String, "")
		}
		out = append(out, line)
	}
	if rows.Err() != nil {
		return nil, errDamaged
	}
	return out, nil
}
