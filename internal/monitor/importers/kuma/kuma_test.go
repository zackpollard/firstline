package kuma

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/monitor/importers"
)

// The tables of Uptime Kuma 2, from its published migrations, as far as this package cares and
// with the columns that it must not read.
const version2 = `
CREATE TABLE monitor (id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, name VARCHAR(150), active BOOLEAN NOT NULL DEFAULT 1, user_id INTEGER,
	interval INTEGER NOT NULL DEFAULT 20, url TEXT, type VARCHAR(20), weight INTEGER DEFAULT 2000, hostname VARCHAR(255), port INTEGER,
	created_date DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, keyword VARCHAR(255), maxretries INTEGER NOT NULL DEFAULT 0, ignore_tls BOOLEAN NOT NULL DEFAULT 0,
	upside_down BOOLEAN NOT NULL DEFAULT 0, maxredirects INTEGER NOT NULL DEFAULT 10, accepted_statuscodes_json TEXT NOT NULL DEFAULT '["200-299"]',
	dns_resolve_type VARCHAR(5), dns_resolve_server VARCHAR(255), dns_last_result VARCHAR(255), retry_interval INTEGER NOT NULL DEFAULT 0,
	push_token VARCHAR(20) DEFAULT NULL, method TEXT NOT NULL DEFAULT 'GET', body TEXT DEFAULT NULL, headers TEXT DEFAULT NULL,
	basic_auth_user TEXT DEFAULT NULL, basic_auth_pass TEXT DEFAULT NULL, proxy_id INTEGER, expiry_notification BOOLEAN DEFAULT 1,
	auth_method VARCHAR(250), tls_key TEXT, oauth_client_secret TEXT, invert_keyword BOOLEAN NOT NULL DEFAULT 0, parent INTEGER, timeout DOUBLE NOT NULL DEFAULT 0,
	conditions TEXT NOT NULL DEFAULT '[]', cache_bust BOOLEAN NOT NULL DEFAULT 0, ip_family VARCHAR(4) DEFAULT NULL, bearer_token TEXT DEFAULT NULL);
CREATE TABLE tag (id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, name VARCHAR(255) NOT NULL, color VARCHAR(255) NOT NULL, created_date DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE TABLE monitor_tag (id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, monitor_id INTEGER NOT NULL, tag_id INTEGER NOT NULL, value TEXT);
CREATE TABLE user (id INTEGER PRIMARY KEY, username TEXT, password TEXT);
`

// The same for 1.7, the first version with tags.
const version1 = `
CREATE TABLE monitor (id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, name VARCHAR(150), active BOOLEAN DEFAULT 1 NOT NULL, user_id INTEGER,
	interval INTEGER DEFAULT 20 NOT NULL, url TEXT, type VARCHAR(20), weight INTEGER DEFAULT 2000, hostname VARCHAR(255), port INTEGER,
	created_date DATETIME DEFAULT (DATETIME('now')) NOT NULL, keyword VARCHAR(255), maxretries INTEGER NOT NULL DEFAULT 0, ignore_tls BOOLEAN DEFAULT 0 NOT NULL,
	upside_down BOOLEAN DEFAULT 0 NOT NULL, maxredirects INTEGER DEFAULT 10 NOT NULL, accepted_statuscodes_json TEXT DEFAULT '["200-299"]' NOT NULL,
	dns_resolve_type VARCHAR(5), dns_resolve_server VARCHAR(255), basic_auth_user TEXT DEFAULT NULL, basic_auth_pass TEXT DEFAULT NULL);
CREATE TABLE tag (id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, name VARCHAR(255) NOT NULL, color VARCHAR(255) NOT NULL);
CREATE TABLE monitor_tag (id INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT, monitor_id INTEGER NOT NULL, tag_id INTEGER NOT NULL, value TEXT);
`

// made runs statements in a new file.
func made(t *testing.T, statements ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kuma #1?.db") // any name will do
	db, err := sql.Open("sqlite", "file:"+strings.NewReplacer("#", "%23", "?", "%3f").Replace(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range statements {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err, s)
		}
	}
	return path
}

func proposals(t *testing.T, path string) []importers.Proposal {
	t.Helper()
	list, err := read(t.Context(), importers.Request{File: path})
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestMonitors(t *testing.T) {
	never := new(int)
	for _, tc := range []struct {
		name, columns, values string
		want                  importers.Monitor
		changed               []string // how each begins
	}{
		{"a web address", "type, url, interval, maxretries, timeout", "'http', 'https://photos.example/', 60, 2, 48", importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 4, Config: importers.Config{URL: "https://photos.example/", Method: "GET"},
		}, nil},
		{"its details", "type, url, interval, method, ignore_tls, maxredirects, accepted_statuscodes_json", `'http', 'https://nas.example/', 100, 'head', 1, 0, '["200-299","401"]'`, importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 100, TimeoutSeconds: 60, FailuresToFire: 1,
			Config: importers.Config{URL: "https://nas.example/", Method: "HEAD", SkipTLSVerify: true, NoRedirects: true, ExpectStatus: []string{"200-299", "401"}},
		}, []string{"It waits 60 seconds for an answer instead of 80."}},
		{"a certificate that nobody watches", "type, url, interval, expiry_notification", "'http', 'https://a.example/', 20, 0", importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 20, TimeoutSeconds: 16, FailuresToFire: 1, Config: importers.Config{URL: "https://a.example/", Method: "GET", CertWarnDays: never},
		}, nil},
		{"a word", "type, url, interval, keyword", "'keyword', 'http://a.example/', 60, 'Welcome'", importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "http://a.example/", Method: "GET", ExpectBody: "Welcome"},
		}, nil},
		{"many retries", "type, hostname, interval, maxretries, timeout", "'ping', '192.0.2.7', 5, 30, 4", importers.Monitor{
			Kind: importers.Ping, IntervalSeconds: 10, TimeoutSeconds: 4, FailuresToFire: 16, Config: importers.Config{Hostname: "192.0.2.7"},
		}, []string{"It's checked every 10 seconds"}},
		{"retries of three minutes", "type, hostname, interval, maxretries, retry_interval, timeout", "'ping', '192.0.2.7', 60, 3, 60, 4", importers.Monitor{
			Kind: importers.Ping, IntervalSeconds: 60, TimeoutSeconds: 4, FailuresToFire: 5, Config: importers.Config{Hostname: "192.0.2.7"},
		}, nil},
		{"retries that are quick", "type, hostname, interval, maxretries, retry_interval, timeout", "'ping', '192.0.2.7', 60, 1, 20, 4", importers.Monitor{
			Kind: importers.Ping, IntervalSeconds: 60, TimeoutSeconds: 4, FailuresToFire: 2, Config: importers.Config{Hostname: "192.0.2.7"},
		}, nil},
		{"retries that don't fit", "type, hostname, interval, maxretries, retry_interval, timeout", "'ping', '192.0.2.7', 3600, 5, 60, 4", importers.Monitor{
			Kind: importers.Ping, IntervalSeconds: 3600, TimeoutSeconds: 4, FailuresToFire: 2, Config: importers.Config{Hostname: "192.0.2.7"},
		}, []string{"It counts as down about 60 seconds after the first failure instead of 5 minutes."}},
		{"far too many retries", "type, hostname, interval, maxretries, retry_interval, timeout", "'ping', '192.0.2.7', 60, 1000, 60, 4", importers.Monitor{
			Kind: importers.Ping, IntervalSeconds: 60, TimeoutSeconds: 4, FailuresToFire: 20, Config: importers.Config{Hostname: "192.0.2.7"},
		}, []string{"It counts as down about 18 minutes after the first failure instead of 1000 minutes."}},
		{"a port", "type, hostname, port, interval", "'port', '2001:db8::7', 22, 60", importers.Monitor{
			Kind: importers.TCP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{Address: "[2001:db8::7]:22"},
		}, nil},
		{"a name", "type, hostname, port, interval, dns_resolve_type, dns_resolve_server", "'dns', 'a.example', 53, 60, 'MX', '192.0.2.1'", importers.Monitor{
			Kind: importers.DNS, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{Hostname: "a.example", RecordType: "MX", Resolver: "192.0.2.1:53"},
		}, nil},
		{"a name with conditions", "type, hostname, port, interval, dns_resolve_type, dns_resolve_server, conditions", `'dns', 'a.example', 5353, 60, 'A', '192.0.2.1, 192.0.2.2', '[{"type":"expression"}]'`, importers.Monitor{
			Kind: importers.DNS, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{Hostname: "a.example", RecordType: "A", Resolver: "192.0.2.1:5353"},
		}, []string{"It asks only the first", "It has conditions"}},
		{"a job", "type, interval, maxretries, retry_interval, push_token", "'push', 3600, 2, 60, 'private-value'", importers.Monitor{
			Kind: importers.Heartbeat, IntervalSeconds: 3600, FailuresToFire: 1, Config: importers.Config{HeartbeatGrace: 120},
		}, []string{"Its job has to report to a new address"}},
		{"a login", "type, url, interval, auth_method, basic_auth_user, basic_auth_pass, headers", `'http', 'http://a.example/', 60, 'basic', 'ada', 'private-value', '{"Accept":"text/html","Authorization":"private-value"}'`, importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "http://a.example/", Method: "GET", Headers: map[string]string{"Accept": "text/html"}},
		}, []string{"It signs in there"}},
		{"a login in the address", "type, url, interval", "'http', 'http://ada:private-value@a.example/x?y=1', 60", importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "http://a.example/x?y=1", Method: "GET"},
		}, []string{"It signs in there"}},
		{"a login from before", "type, url, interval, basic_auth_user", "'http', 'http://a.example/', 60, 'ada'", importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "http://a.example/", Method: "GET"},
		}, nil},
		{"headers and the rest", "type, url, interval, bearer_token, headers, proxy_id, cache_bust, ip_family", `'http', 'http://a.example/', 60, 'private-value', '{"X-Key":"private-value","X-Retries":3}', 1, 1, 'ipv6'`, importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "http://a.example/", Method: "GET"},
		}, []string{"Some headers stay behind, because they can hold a password or a key: X-Key, X-Retries.", "It goes through a proxy", "It makes each address different", "It only uses IPv6"}},
		{"headers that aren't any", "type, url, interval, headers", `'http', 'http://a.example/', 60, 'X-Key: private-value'`, importers.Monitor{
			Kind: importers.HTTP, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "http://a.example/", Method: "GET"},
		}, []string{"Its headers can't be read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := proposals(t, made(t, version2, fmt.Sprintf(`INSERT INTO monitor (name, %s) VALUES ('Photos', %s)`, tc.columns, tc.values)))
			if len(got) != 1 || got[0].Refused != "" {
				t.Fatalf("%+v", got)
			}
			tc.want.Name, tc.want.Enabled = "Photos", true
			if got[0].Key != "1" || !reflect.DeepEqual(got[0].Monitor, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got[0].Monitor, tc.want)
			}
			if len(got[0].Changed) != len(tc.changed) {
				t.Fatalf("%q", got[0].Changed)
			}
			for i, begin := range tc.changed {
				if !strings.HasPrefix(got[0].Changed[i], begin) {
					t.Errorf("%q", got[0].Changed[i])
				}
			}
			if said, _ := json.Marshal(got); strings.Contains(string(said), "private-value") {
				t.Errorf("it shows a credential: %s", said)
			}
		})
	}
}

func TestRefused(t *testing.T) {
	for _, tc := range []struct{ columns, values, want string }{
		{"type, url, upside_down", "'http', 'http://a.example/', 1", "upside down"},
		{"type, url, keyword, invert_keyword", "'keyword', 'http://a.example/', 'Error', 1", "only looks for one that has to be there"},
		{"type, url, method, body", "'http', 'http://a.example/', 'POST', 'private-value'", "sends something along"},
		{"type, url, accepted_statuscodes_json", "'http', 'http://a.example/', 'private-value'", "status codes"},
		{"type, url", "'json-query', 'http://a.example/'", "a value in JSON"},
		{"type", "'group'", "a group"},
		{"type", "'mqtt'", `Its type is "mqtt"`},
		{"type, hostname, dns_resolve_type", "'dns', 'a.example', 'CAA'", "CAA records"},
		{"type, url", "'http', 'http://a.example/" + strings.Repeat("x", 5000) + "'", "too long"},
	} {
		got := proposals(t, made(t, version2, fmt.Sprintf(`INSERT INTO monitor (name, %s) VALUES ('Photos', %s)`, tc.columns, tc.values)))
		if len(got) != 1 || !strings.Contains(got[0].Refused, tc.want) || strings.Contains(got[0].Refused, "private-value") || got[0].Monitor.Name != "Photos" {
			t.Errorf("%s: %+v", tc.want, got)
		}
	}
}

// A monitor in a group that's paused is paused too, however deep. One group is in itself here.
func TestPausedAndTags(t *testing.T) {
	got := proposals(t, made(t, version2, `INSERT INTO monitor (id, name, type, hostname, active, parent) VALUES
		(1, 'Rack', 'group', NULL, 0, NULL), (2, 'Shelf', 'group', NULL, 1, 1), (3, 'NAS', 'ping', 'nas.example', 1, 2),
		(4, 'Loop', 'group', NULL, 1, 4), (5, '', 'ping', 'b.example', 1, 4), (6, 'Off', 'ping', 'c.example', 0, 99)`,
		`INSERT INTO tag (id, name, color) VALUES (1, 'host', '#fff'), (2, 'home', '#000')`,
		`INSERT INTO monitor_tag (monitor_id, tag_id, value) VALUES (3, 1, 'atlas'), (3, 2, ''), (3, 2, NULL), (77, 2, '')`))
	var on []string
	for _, p := range got {
		if p.Monitor.Enabled {
			on = append(on, p.Monitor.Name)
		}
	}
	if strings.Join(on, ",") != "Loop,Monitor 5" {
		t.Error(on)
	}
	if want := map[string]string{"host": "atlas", "tags": "host=atlas home home"}; !reflect.DeepEqual(got[2].Labels, want) {
		t.Error(got[2].Labels)
	}
	if len(got[2].Changed) != 1 || !strings.Contains(got[2].Changed[0], "paused") {
		t.Error(got[2].Changed)
	}
}

func TestOldVersion(t *testing.T) {
	got := proposals(t, made(t, `PRAGMA journal_mode = WAL`, version1,
		`INSERT INTO monitor (name, type, url, interval, basic_auth_user, basic_auth_pass) VALUES ('Photos', 'http', 'https://a.example/', 60, 'ada', 'private-value')`))
	if len(got) != 1 || got[0].Refused != "" || len(got[0].Changed) != 1 || !strings.HasPrefix(got[0].Changed[0], "It signs in") {
		t.Fatalf("%+v", got)
	}
	// It had no choice about certificates then, and warned of none.
	want := importers.Monitor{Name: "Photos", Kind: importers.HTTP, Enabled: true, IntervalSeconds: 60, TimeoutSeconds: 48, FailuresToFire: 1, Config: importers.Config{URL: "https://a.example/", Method: "GET", CertWarnDays: new(int)}}
	if !reflect.DeepEqual(got[0].Monitor, want) {
		t.Errorf("%+v", got[0].Monitor)
	}
}

// Anybody can have made the file.
func TestOtherFiles(t *testing.T) {
	const forever = `WITH RECURSIVE n(id) AS (SELECT 1 UNION ALL SELECT id + 1 FROM n) SELECT id, 1 AS monitor_id, 1 AS tag_id, '' AS value, '' AS name FROM n`
	rows := func(n int) string {
		return fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) INSERT INTO monitor (name, type) SELECT 'm', 'ping' FROM n`, n)
	}
	for name, tc := range map[string]struct {
		statements []string
		want       string
	}{
		"another program's":      {[]string{`CREATE TABLE photos (id INTEGER)`}, "isn't Uptime Kuma's"},
		"one table missing":      {[]string{version2, `DROP TABLE tag`}, "isn't Uptime Kuma's"},
		"a view that never ends": {[]string{version2, `DROP TABLE monitor_tag`, `CREATE VIEW monitor_tag AS ` + forever}, "isn't Uptime Kuma's"},
		"a computed column":      {[]string{strings.Replace(version2, "url TEXT", "url TEXT AS (hex(zeroblob(500000)))", 1)}, "isn't Uptime Kuma's"},
		"a search index":         {[]string{version2, `DROP TABLE tag`, `CREATE VIRTUAL TABLE tag USING fts5(id, name)`}, "isn't Uptime Kuma's"},
		"too many monitors":      {[]string{version2, rows(rowLimit + 1)}, "more than 2000 monitors"},
		"too many tags": {[]string{version2, rows(1), `INSERT INTO tag (name, color) VALUES ('a', '')`,
			fmt.Sprintf(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) INSERT INTO monitor_tag (monitor_id, tag_id) SELECT 1, 1 FROM n`, tagLimit+1)}, "far too many tags"},
		"a record of 2 MB": {[]string{version2, `INSERT INTO monitor (name, type, body) VALUES ('a', 'http', zeroblob(2000000))`}, "couldn't read all of it"},
	} {
		t.Run(name, func(t *testing.T) {
			path := made(t, tc.statements...)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			list, err := read(ctx, importers.Request{File: path})
			if err == nil || !strings.Contains(err.Error(), tc.want) || ctx.Err() != nil {
				t.Fatal(len(list), err, ctx.Err())
			}
			if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 1 {
				t.Error(left)
			}
		})
	}
	if got := proposals(t, made(t, version2, rows(rowLimit))); len(got) != rowLimit {
		t.Error(len(got))
	}
	if got := proposals(t, made(t, version2)); len(got) != 0 {
		t.Error(got)
	}
}

// It stops when its time is up, and a file cut short is no crash.
func TestDamagedFile(t *testing.T) {
	path := made(t, version2, `INSERT INTO monitor (name, type, url) VALUES ('Photos', 'http', 'http://a.example/`+strings.Repeat("x", 3000)+`')`)
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, whole[:len(whole)-4096], 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(t.Context(), importers.Request{File: path}); err == nil {
		t.Error("it takes half a file for a whole one")
	}
	if err := os.WriteFile(path, whole, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := read(ctx, importers.Request{File: path}); err == nil {
		t.Error("it goes on after its time is up")
	}
}
