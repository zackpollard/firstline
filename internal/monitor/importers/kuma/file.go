package kuma

import (
	"cmp"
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
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

const (
	tagLimit = 10 * importers.MostEntries
	// recordLimit is how many bytes one record can have, whatever it says about itself.
	recordLimit = 1 << 20
)

var (
	errNotKuma = integration.Invalid("file", "This isn't Uptime Kuma's kuma.db.")
	errTooMany = integration.Invalid("file", "It has more than %d monitors, or far too many tags or far too much text.", importers.MostEntries)
	errDamaged = integration.Invalid("file", "Firstline couldn't read all of it. It can be damaged, or copied while Uptime Kuma was writing to it. Make a small copy, as the first step says.")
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
	file := &reader{conn, importers.MostText}
	tables, err := file.query(ctx, 4, `SELECT name FROM sqlite_schema WHERE type = 'table' AND rootpage > 0 AND name IN ('monitor', 'tag', 'monitor_tag')`)
	if err != nil || len(tables) != 3 {
		return nil, errNotKuma
	}
	columns, err := file.query(ctx, 1000, `SELECT name FROM pragma_table_info('monitor')`)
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
	// Sorting and joining are done here. SQLite would first hold everything, in memory or in files
	// of its own, and a small copy has no index to do it with.
	cells, err := file.query(ctx, importers.MostEntries, `SELECT `+strings.Join(parts, ", ")+` FROM monitor`)
	if err != nil {
		return nil, err
	}
	rows, index := make([]row, len(cells)), map[string]int{}
	for i, values := range cells {
		rows[i].cells = map[string]string{}
		for n, name := range names {
			rows[i].cells[name] = values[n]
		}
	}
	slices.SortStableFunc(rows, func(a, b row) int { return cmp.Compare(a.number("id"), b.number("id")) })
	for i, m := range rows {
		index[m.text("id")] = i
	}
	tags, err := file.query(ctx, tagLimit, `SELECT CAST(id AS TEXT), SUBSTR(name, 1, 200) FROM tag`)
	if err != nil {
		return nil, err
	}
	called := map[string]string{}
	for _, t := range tags {
		called[t[0]] = t[1]
	}
	links, err := file.query(ctx, tagLimit, `SELECT CAST(monitor_id AS TEXT), CAST(tag_id AS TEXT), SUBSTR(value, 1, 200) FROM monitor_tag`)
	if err != nil {
		return nil, err
	}
	for _, l := range links {
		i, known := index[l[0]]
		tag, named := called[l[1]]
		if !known || !named {
			continue
		}
		if l[2] != "" {
			tag += "=" + l[2]
		}
		if file.left -= len(tag); file.left < 0 { // one tag can be on every monitor
			return nil, errTooMany
		}
		rows[i].tags = append(rows[i].tags, tag)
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

// reader counts what's read of a file. Many records in it can be the same few bytes.
type reader struct {
	*sql.Conn
	left int // how many bytes of text there can still be
}

// query returns every value as text, with nothing for NULL.
func (r *reader) query(ctx context.Context, limit int, text string) ([][]string, error) {
	rows, err := r.QueryContext(ctx, text+" LIMIT ?", limit+1)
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
			r.left -= len(v.String)
		}
		if r.left < 0 {
			return nil, errTooMany
		}
		out = append(out, line)
	}
	if rows.Err() != nil {
		return nil, errDamaged
	}
	return out, nil
}
