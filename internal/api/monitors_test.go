package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/monitor"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// kumaFile is a small database like Uptime Kuma's, with a history of more than a megabyte.
func kumaFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "kuma.db")
	db, err := sql.Open("sqlite", path)
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE monitor (id INTEGER PRIMARY KEY, name TEXT, active BOOLEAN, interval INTEGER, url TEXT, type TEXT, hostname TEXT, port INTEGER, keyword TEXT);
		CREATE TABLE tag (id INTEGER PRIMARY KEY, name TEXT); CREATE TABLE monitor_tag (id INTEGER PRIMARY KEY, monitor_id INTEGER, tag_id INTEGER, value TEXT);
		CREATE TABLE heartbeat (id INTEGER PRIMARY KEY, msg BLOB); INSERT INTO heartbeat (msg) VALUES (zeroblob(2000000));
		INSERT INTO monitor VALUES (1, 'Photos', 1, 60, 'https://photos.example/', 'http', NULL, NULL, NULL), (2, 'Backup', 1, 3600, NULL, 'push', NULL, NULL, NULL), (3, 'Queue', 1, 60, NULL, 'mqtt', NULL, NULL, NULL)`)
	must(t, err)
	return path
}

// upload sends a file as a browser does.
func (c console) upload(t *testing.T, role domain.Role, path, file string) *httptest.ResponseRecorder {
	t.Helper()
	f, err := os.Open(file)
	must(t, err)
	defer f.Close()
	ctx := auth.WithPrincipal(t.Context(), &auth.Principal{User: &domain.User{ID: "ada", Role: role}})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1"+path, f)
	req.Header.Set("Content-Type", "application/octet-stream")
	w := httptest.NewRecorder()
	c.mux.ServeHTTP(w, req)
	return w
}

func asBody(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return string(raw)
}

// connection notes until when it may be read.
type connection struct {
	*httptest.ResponseRecorder
	until []time.Time
}

func (c *connection) SetReadDeadline(t time.Time) error { c.until = append(c.until, t); return nil }

// A real kuma.db has gigabytes, which take as long as they take. Somebody who may not upload gets
// no more than a minute.
func TestLargeUploads(t *testing.T) {
	db, clk := storetest.New(t)
	c := newConsole(db, clk)
	send := func(role domain.Role, body io.Reader, size int64) *connection {
		ctx := auth.WithPrincipal(t.Context(), &auth.Principal{User: &domain.User{ID: "ada", Role: role}})
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/monitor-imports/kuma/file", body)
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = size
		w := &connection{ResponseRecorder: httptest.NewRecorder()}
		c.mux.ServeHTTP(w, req)
		return w
	}
	parts := func() io.Reader { return iotest.OneByteReader(strings.NewReader("not a database")) }
	if w := send(domain.RoleViewer, parts(), -1); w.Code != 403 || len(w.until) != 1 {
		t.Error(w.Code, w.until)
	}
	w := send(domain.RoleAdmin, parts(), -1)
	if w.Code != 422 || len(w.until) < 10 || w.until[len(w.until)-1].Before(w.until[0]) || !strings.Contains(w.Body.String(), "isn't Uptime Kuma's") {
		t.Error(w.Code, w.Body, w.until)
	}
	var problem struct {
		Errors []struct{ Location, Message string }
	}
	w = send(domain.RoleAdmin, iotest.ErrReader(errors.New("it was read")), 5<<30)
	must(t, json.Unmarshal(w.Body.Bytes(), &problem))
	if w.Code != 422 || len(problem.Errors) != 1 || problem.Errors[0].Location != "body.file" || !strings.HasPrefix(problem.Errors[0].Message, "It's larger than 4 GB.") {
		t.Error(w.Code, w.Body)
	}
}

func TestConsoleMovesMonitorsIn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(ctx))
		file := kumaFile(t)
		if w := c.upload(t, domain.RoleResponder, "/monitor-imports/kuma/file", file); w.Code != 403 {
			t.Error("a responder can upload:", w.Code)
		}
		if w := c.upload(t, domain.RoleAdmin, "/monitor-imports/abacus/file", file); w.Code != 422 || !strings.Contains(w.Body.String(), `no importer called \"abacus\"`) {
			t.Error(w.Code, w.Body)
		}
		var problem struct {
			Detail string
			Errors []struct{ Location string }
		}
		c.request(t, domain.RoleAdmin, "POST", "/monitor-imports/healthchecks", `{"settings":{"address":"https://hc.example"}}`, 422, &problem)
		if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.settings.key" {
			t.Error(problem)
		}
		before, err := db.LastEventSeq(ctx)
		must(t, err)
		w := c.upload(t, domain.RoleAdmin, "/monitor-imports/kuma/file", file)
		var preview []core.Proposal
		must(t, json.Unmarshal(w.Body.Bytes(), &preview))
		if len(preview) != 3 || preview[0].Monitor == nil || preview[1].Monitor == nil || preview[2].Refused == "" {
			t.Fatalf("%+v", preview)
		}
		if after, err := db.LastEventSeq(ctx); err != nil || after != before {
			t.Error("looking at it tells other consoles about a change")
		}

		// What the preview has goes back as it is.
		chosen := asBody(t, map[string]any{"kind": "kuma", "monitors": []any{preview[0].Monitor, preview[1].Monitor}})
		c.request(t, domain.RoleResponder, "POST", "/monitors/import", chosen, 403, nil)
		var made []core.ImportedMonitor
		c.request(t, domain.RoleAdmin, "POST", "/monitors/import", chosen, 200, &made)
		if len(made) != 2 || !made[0].Monitor.Comparing || made[0].URL != "" || !strings.HasPrefix(made[1].URL, "https://fl.example/hb/") {
			t.Fatalf("%+v", made)
		}
		c.request(t, domain.RoleAdmin, "POST", "/monitors/import", chosen, 422, &problem)
		if problem.Errors[0].Location != "body.monitors[0].name" {
			t.Error(problem)
		}
		var comparing []core.Comparison
		c.request(t, domain.RoleViewer, "GET", "/monitors/comparing", "", 200, &comparing)
		if len(comparing) != 2 || comparing[0].Other != nil {
			t.Errorf("%+v", comparing)
		}

		// One of them is down. Its component only shows that once it counts.
		photos := domain.Component{Slug: "photos", Name: "Photos"}
		must(t, db.PutComponent(ctx, &photos))
		check, err := db.Check(ctx, made[0].Monitor.CheckID)
		must(t, err)
		check.ComponentID, check.GraceSeconds = &photos.ID, new(int64)
		must(t, db.ConfigureCheck(ctx, &check))
		must(t, c.Signals.Record(ctx, domain.BuiltinSourceID, "", []domain.Signal{{ExternalKey: made[0].Monitor.ID, Name: "Photos", State: domain.CheckFiring}}))
		status := func() domain.ComponentStatus {
			t.Helper()
			v, err := db.Component(ctx, photos.ID)
			must(t, err)
			return v.Status
		}
		if got := status(); got != domain.StatusOperational {
			t.Error("a monitor that's only compared changes the status:", got)
		}
		body := asBody(t, map[string]any{"ids": []string{made[0].Monitor.ID, made[1].Monitor.ID}, "muteOld": true})
		c.request(t, domain.RoleResponder, "POST", "/monitors/use", body, 403, nil)
		var used []core.UsedMonitor
		c.request(t, domain.RoleAdmin, "POST", "/monitors/use", body, 200, &used)
		if len(used) != 2 || !used[0].Used || used[1].Used {
			t.Errorf("%+v", used)
		}
		if got := status(); got == domain.StatusOperational {
			t.Error("it counts, and the status doesn't show it")
		}
		var list []domain.Monitor
		c.request(t, domain.RoleViewer, "GET", "/monitors", "", 200, &list)
		if len(list) != 2 || !list[0].Comparing || list[1].Comparing {
			t.Errorf("%+v", list)
		}
		c.request(t, domain.RoleAdmin, "POST", "/monitors/use", `{"ids":["missing"]}`, 404, nil)
	})
}

// An app report goes in through the API like any other monitor, with its settings checked there.
func TestAnAppReportThroughTheAPI(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		must(t, db.EnsureBuiltinSource(t.Context()))
		c := newConsole(db, clk)
		body := `{"kind":"app","name":"Library sign-ins","intervalSeconds":86400,"config":{"request":"library-test-connections","read":{"only":{"isValid":["false"]},"except":{"off":["@any"]},"id":["id"],"text":["validationFailures.errorMessage"],"link":"wikiUrl"},"help":"  Sign in at the provider.\n"}}`
		var made CreatedMonitor
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors", body, 200, &made)
		m := made.Monitor
		if m.Kind != domain.MonitorApp || m.Config.Request != "library-test-connections" || m.Config.Read == nil ||
			m.Config.Read.Only["isValid"][0] != "false" || m.Config.Read.Except["off"][0] != "@any" || m.Config.Read.Text[0] != "validationFailures.errorMessage" ||
			m.Config.Help != "Sign in at the provider." || m.FailuresToFire != 2 || m.TimeoutSeconds != 10 {
			t.Errorf("%+v", m)
		}
		stored, err := db.Monitor(t.Context(), m.ID)
		must(t, err)
		if stored.Config.Request != m.Config.Request || stored.Config.Read == nil || stored.Config.Help != m.Config.Help {
			t.Errorf("stored %+v", stored.Config)
		}
		refuse := func(body, want string) {
			t.Helper()
			ctx := auth.WithPrincipal(t.Context(), &auth.Principal{User: &domain.User{ID: "ada", Role: domain.RoleAdmin}})
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/monitors", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			c.mux.ServeHTTP(w, req)
			if w.Code != 422 || !strings.Contains(w.Body.String(), want) {
				t.Errorf("%.80s: got %d %.200s, want 422 naming %q", body, w.Code, w.Body.String(), want)
			}
		}
		refuse(`{"kind":"app","name":"Bad","intervalSeconds":86400,"config":{"request":"Bad Request","read":{"text":["message"]}}}`, "config.request")
		refuse(`{"kind":"app","name":"Bad","intervalSeconds":60,"config":{"request":"bad-request","read":{"text":["message"]}}}`, "intervalSeconds")
		refuse(`{"kind":"app","name":"Bad","intervalSeconds":86400,"config":{"request":"bad-request"}}`, "config.read.text")
		refuse(`{"kind":"http","name":"Bad","intervalSeconds":60,"config":{"url":"https://example.org/","help":"Sign in."}}`, "config.help")
		refuse(`{"kind":"smoke","name":"Bad","intervalSeconds":60,"config":{}}`, "kind")

		// An app report may take up to 300 seconds; the other kinds stop at 60.
		var long CreatedMonitor
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors",
			`{"kind":"app","name":"Slow app","intervalSeconds":86400,"timeoutSeconds":300,"config":{"request":"library-test-connections","read":{"text":["message"]}}}`,
			200, &long)
		if long.Monitor.TimeoutSeconds != 300 {
			t.Errorf("timeoutSeconds %d, want 300", long.Monitor.TimeoutSeconds)
		}
		refuse(`{"kind":"http","name":"Bad","intervalSeconds":60,"timeoutSeconds":61,"config":{"url":"https://example.org/"}}`, "timeoutSeconds")
		refuse(`{"kind":"app","name":"Bad","intervalSeconds":86400,"timeoutSeconds":301,"config":{"request":"library-test-connections","read":{"text":["message"]}}}`, "timeoutSeconds")
	})
}

// The history of a monitor names the incidents of its problem checks too, found by their key: a
// check that an incident's record kept outlives its row, so the rows can't be asked.
func TestMonitorHistoryNamesProblemCheckIncidents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		c := newConsole(db, clk)
		body := `{"kind":"app","name":"Backup","intervalSeconds":3600,"config":{"request":"status","read":{"id":["id"],"text":["message"]}}}`
		var made CreatedMonitor
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors", body, 200, &made)
		m := made.Monitor

		// A problem check with no row, as one an incident's record kept is.
		k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey("abc"), Name: m.Name + ": Disk full", State: domain.CheckFiring, ReportedImpact: domain.ImpactDegraded, Configured: true}
		must(t, db.CreateCheck(ctx, &k))
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &inc))
		must(t, db.JoinIncidentCheck(ctx, inc.ID, k.ID))

		var out MonitorHistory
		c.request(t, domain.RoleViewer, http.MethodGet, "/monitors/"+m.ID+"/history", "", 200, &out)
		if len(out.Incidents) != 1 || out.Incidents[0].ID != inc.ID {
			t.Errorf("got %+v", out.Incidents)
		}
	})
}

// Creating an app monitor checks the request it names in the same turn as a catalog edit that
// could remove it, so the check and the insert can't be split by a save in between.
func TestCreateMonitorCannotBeSplitFromItsRequestCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		log := slog.New(slog.DiscardHandler)
		reqs := requests.Service{DB: db, Clock: clk, Log: log}
		c := newConsole(db, clk)
		// The console the server runs has the monitors service wired to the requests, so the
		// create checks the request the monitor names.
		c.Monitors = monitor.New(monitor.Deps{Store: db, Sink: c.Signals, Clock: clk, Publisher: c.Publisher, Log: log,
			PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}, DataDir: t.TempDir(), Apps: reqs})

		// The catalog has one request, and no monitor uses it yet.
		_, err := reqs.Save(ctx, domain.System, requests.Settings{}, requests.Catalog{Requests: []requests.Request{
			{Name: "status", Description: "What is wrong", Method: http.MethodGet, URL: "https://status.example/", Class: domain.ClassRead},
		}})
		must(t, err)

		// A catalog edit that removes the request holds the config-apply lock with its work
		// uncommitted, the way the console's save does.
		ready, commit := make(chan struct{}), make(chan struct{})
		edited := make(chan error, 1)
		go func() {
			edited <- db.Tx(ctx, func(ctx context.Context) error {
				if err := db.LockConfigApply(ctx); err != nil {
					return err
				}
				old, err := reqs.Load(ctx)
				if err != nil {
					return err
				}
				next := old.Catalog
				next.Requests = nil
				if _, err := reqs.SaveChecked(ctx, domain.System, old, next); err != nil {
					return err
				}
				close(ready)
				<-commit
				return nil
			})
		}()
		<-ready

		// The create asks for a monitor on that request while the edit is under way.
		type answer struct {
			code int
			body string
		}
		created := make(chan answer, 1)
		go func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(auth.WithPrincipal(ctx, &auth.Principal{User: &domain.User{ID: "ada", Role: domain.RoleAdmin}}),
				http.MethodPost, "/api/v1/monitors", strings.NewReader(`{"name":"Library","kind":"app","intervalSeconds":3600,"config":{"request":"status","read":{"id":["id"],"text":["message"]}}}`))
			req.Header.Set("Content-Type", "application/json")
			c.mux.ServeHTTP(w, req)
			created <- answer{w.Code, w.Body.String()}
		}()

		// Give the create the chance to finish before the edit commits, as it does when
		// nothing makes it wait for the edit's lock.
		var a answer
		select {
		case a = <-created:
		case <-time.After(3 * time.Second):
		}
		close(commit)
		must(t, <-edited)
		if a.code == 0 {
			a = <-created
		}
		// The request is gone, so the create must have been refused: no monitor may be stored
		// naming a request that isn't there.
		if a.code != 422 || !strings.Contains(a.body, "there's no request called status") {
			t.Errorf("create answered %d: %.300s", a.code, a.body)
		}
		left, err := db.Monitors(ctx)
		must(t, err)
		if len(left) != 0 {
			t.Errorf("a monitor was stored without its request: %+v", left)
		}
	})
}

// The problems of a monitor are what an app last said is wrong with itself, in the order the
// store has them: those that aren't over first, then the latest. A viewer may read them.
func TestMonitorProblems(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		c := newConsole(db, clk)
		var made CreatedMonitor
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors",
			`{"kind":"app","name":"Backup","intervalSeconds":3600,"config":{"request":"status","read":{"id":["id"],"text":["message"]}}}`,
			200, &made)
		m := made.Monitor
		at := clk.Now()

		// A check for a problem that counts, one for the row that says how many more there are.
		check := func(key, name string) domain.Check {
			t.Helper()
			k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey(key), Name: name, Configured: true}
			must(t, db.CreateCheck(ctx, &k))
			return k
		}
		firing := check("a", "Backup: Disk full")
		more := check(domain.MoreKey, "Backup: more problems")
		over := check("c", "Backup: Cert soon")
		put := func(p domain.AppProblem) {
			t.Helper()
			must(t, db.PutAppProblem(ctx, m.ID, p))
		}
		put(domain.AppProblem{Key: "a", CheckID: &firing.ID, Text: "Disk full", Link: "https://status.example.org/disk",
			FirstSeenAt: at, LastSeenAt: at.Add(time.Minute), Seen: 2})
		put(domain.AppProblem{Key: "b", Text: "Queue grows", FirstSeenAt: at, LastSeenAt: at.Add(2 * time.Minute), Seen: 1, MutedWithMonitor: true})
		put(domain.AppProblem{Key: "c", CheckID: &over.ID, Text: "Cert soon", FirstSeenAt: at, LastSeenAt: at.Add(3 * time.Minute), OverSince: &at, Seen: 0})
		put(domain.AppProblem{Key: domain.MoreKey, CheckID: &more.ID, Text: "1 more problem than the 2 shown",
			FirstSeenAt: at, LastSeenAt: at.Add(4 * time.Minute), Seen: 2})

		// The raw answer names the fields the console reads, and nothing inside.
		raw := func(role domain.Role, id string, want int) string {
			t.Helper()
			rctx := auth.WithPrincipal(ctx, &auth.Principal{User: &domain.User{ID: "ada", Role: role}})
			req := httptest.NewRequestWithContext(rctx, http.MethodGet, "/api/v1/monitors/"+id+"/problems", nil)
			w := httptest.NewRecorder()
			c.mux.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("GET problems of %s as %s: got %d, want %d: %.200s", id, role, w.Code, want, w.Body.String())
			}
			return w.Body.String()
		}
		body := raw(domain.RoleViewer, m.ID, 200)
		var rows []map[string]any
		must(t, json.Unmarshal([]byte(body), &rows))
		if len(rows) != 4 {
			t.Fatalf("got %d rows: %s", len(rows), body)
		}
		// Not over first, the latest first: the more row, the one seen once, the firing one,
		// then the one that's over.
		wantOrder := []string{domain.MoreKey, "b", "a", "c"}
		for i, key := range wantOrder {
			if rows[i]["key"] != key {
				t.Errorf("row %d has key %v, want %q", i, rows[i]["key"], key)
			}
		}
		for i, row := range rows {
			for name := range row {
				switch name {
				case "key", "checkId", "text", "link", "firstSeenAt", "lastSeenAt", "overSince":
				default:
					t.Errorf("row %d has an unexpected field %q: %s", i, name, body)
				}
			}
		}
		// checkId is null until a problem counts; overSince is null while it's there.
		if rows[1]["checkId"] != nil {
			t.Errorf("a problem that doesn't count yet has a checkId: %v", rows[1]["checkId"])
		}
		if rows[2]["checkId"] != firing.ID {
			t.Errorf("checkId %v, want %q", rows[2]["checkId"], firing.ID)
		}
		if rows[2]["overSince"] != nil || rows[0]["overSince"] != nil {
			t.Errorf("a problem that's there has an overSince: %s", body)
		}
		if rows[3]["overSince"] == nil {
			t.Errorf("the over one lost when it ended: %s", body)
		}
		if rows[2]["text"] != "Disk full" || rows[2]["link"] != "https://status.example.org/disk" {
			t.Errorf("row: %v", rows[2])
		}

		// A responder reads them too, and another kind of monitor has an empty list, not null.
		raw(domain.RoleResponder, m.ID, 200)
		var other CreatedMonitor
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors",
			`{"kind":"http","name":"Web","intervalSeconds":60,"config":{"url":"https://example.org/"}}`, 200, &other)
		if body := strings.TrimSpace(raw(domain.RoleViewer, other.Monitor.ID, 200)); body != "[]" {
			t.Errorf("another kind: got %s, want []", body)
		}
		// No such monitor is a 404, as for the history.
		raw(domain.RoleViewer, "mon_missing", 404)
	})
}

// Trying an app report before it's saved asks once, with settings that aren't saved, and
// answers what came of it: a report, a problem, or why nobody could ask.
func TestTryMonitor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Key") != "hunter2hunter2" {
				t.Error("wrong key", r.Header.Get("X-Key"))
			}
			fmt.Fprint(w, `[{"id":"1","message":"Disk full","wiki":"https://example.org/disk"},{"id":"2","message":"Cert soon"}]`)
		}))
		defer app.Close()
		refused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		}))
		defer refused.Close()
		log := slog.New(slog.DiscardHandler)
		reqs := &requests.Service{DB: db, Secrets: vault.New(db, nil, map[string]string{"key": "hunter2hunter2"}), Clock: clk, Log: log}
		old, err := reqs.Load(ctx)
		must(t, err)
		next := old.Catalog
		host := strings.TrimPrefix(app.URL, "http://")
		next.Secrets = []requests.RequestSecret{
			{Name: "key", Hosts: []string{host}},
			{Name: "absent", Hosts: []string{host}},
		}
		next.Requests = []requests.Request{
			{Name: "status", Description: "What is wrong", Method: http.MethodGet, URL: app.URL, Class: domain.ClassRead,
				Headers: map[string]string{"X-Key": "{{secret.key}}"}},
			{Name: "refused", Description: "What is wrong", Method: http.MethodGet, URL: refused.URL, Class: domain.ClassRead},
			{Name: "nosecret", Description: "What is wrong", Method: http.MethodGet, URL: app.URL, Class: domain.ClassRead,
				Headers: map[string]string{"X-Key": "{{secret.absent}}"}},
		}
		if _, err := reqs.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}
		c := newConsole(db, clk)
		ms := monitor.New(monitor.Deps{Store: db, Sink: c.Signals, Clock: clk, Publisher: c.Publisher, Log: log,
			PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}, DataDir: t.TempDir(), Apps: reqs})
		c.Monitors = ms

		body := `{"kind":"app","intervalSeconds":3600,"config":{"request":"status","read":{"id":["id"],"text":["message"],"link":"wiki"}}}`
		// A viewer and a responder get 403 for trying.
		c.request(t, domain.RoleViewer, http.MethodPost, "/monitors/try", body, 403, nil)
		c.request(t, domain.RoleResponder, http.MethodPost, "/monitors/try", body, 403, nil)

		var problem struct {
			Errors []struct{ Location, Message string }
		}
		// Only an app report can be tried, whatever other kind is named.
		for _, kind := range []string{"http", "smoke"} {
			c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors/try",
				`{"kind":"`+kind+`","name":"Web","intervalSeconds":60,"config":{"url":"https://example.org/"}}`, 422, &problem)
			if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.kind" ||
				!strings.Contains(problem.Errors[0].Message, "only an app report can be tried before it's saved") {
				t.Errorf("kind %s: %+v", kind, problem)
			}
		}
		// The settings are checked as when saving, on the same fields; a name isn't needed.
		for _, tc := range []struct{ body, field string }{
			{`{"kind":"app","intervalSeconds":3600,"config":{"request":"Bad Request","read":{"text":["message"]}}}`, "body.config.request"},
			{`{"kind":"app","intervalSeconds":3600,"config":{"request":"status"}}`, "body.config.read.text"},
			{`{"kind":"app","intervalSeconds":60,"config":{"request":"status","read":{"text":["message"]}}}`, "body.intervalSeconds"},
			{`{"kind":"app","intervalSeconds":3600,"timeoutSeconds":301,"config":{"request":"status","read":{"text":["message"]}}}`, "body.timeoutSeconds"},
			{`{"kind":"app","intervalSeconds":3600,"config":{"request":"missing","read":{"text":["message"]}}}`, "body.config.request"},
		} {
			problem.Errors = nil
			c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors/try", tc.body, 422, &problem)
			if len(problem.Errors) != 1 || problem.Errors[0].Location != tc.field {
				t.Errorf("%.70s: %+v", tc.body, problem)
			}
		}

		// A good try — with no name — answers with the report, and stores nothing.
		before, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		beforeSeq, err := db.LastEventSeq(ctx)
		must(t, err)
		var answer TryMonitorAnswer
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors/try", body, 200, &answer)
		if answer.NotAsked != "" || answer.Problem != "" || answer.Report == nil {
			t.Fatalf("answer: %+v", answer)
		}
		if len(answer.Report.Problems) != 2 || answer.Report.Problems[0].Text != "Disk full" ||
			answer.Report.Problems[0].Link != "https://example.org/disk" || answer.Report.Problems[1].Link != "" ||
			answer.Report.Entries != 2 || answer.Report.LeftOut != 0 || answer.Report.Unread != 0 {
			t.Errorf("report: %+v", answer.Report)
		}
		monitors, err := db.Monitors(ctx)
		must(t, err)
		if len(monitors) != 0 {
			t.Errorf("a monitor was stored: %+v", monitors)
		}
		after, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if len(after) != len(before) {
			t.Errorf("checks went from %d to %d", len(before), len(after))
		}
		// Nothing changed, so no console is told of a change.
		if afterSeq, err := db.LastEventSeq(ctx); err != nil || afterSeq != beforeSeq {
			t.Errorf("a try told open consoles about a change: %d -> %d", beforeSeq, afterSeq)
		}
		// The try and the use of the request's secret are in the audit log, as trying a
		// request records them.
		entries, err := db.Audit(ctx, 0, 100)
		must(t, err)
		var tried, used []domain.AuditEntry
		for _, e := range entries {
			switch e.Action {
			case "monitor.try":
				tried = append(tried, e)
			case "secret.use":
				used = append(used, e)
			}
		}
		if len(tried) != 1 || tried[0].Actor != domain.UserActor("ada") || tried[0].ObjectKind != "monitor" {
			t.Errorf("audit: %+v", entries)
		}
		if len(used) != 1 || used[0].Actor != domain.UserActor("ada") || used[0].ObjectID != "key" {
			t.Errorf("secret use: %+v", entries)
		}

		// A body that carries a check, as creating a monitor does, is accepted, and the
		// check is ignored: a try saves nothing.
		var withCheck TryMonitorAnswer
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors/try",
			`{"kind":"app","intervalSeconds":3600,"check":{"impact":"outage","graceSeconds":60},"config":{"request":"status","read":{"id":["id"],"text":["message"],"link":"wiki"}}}`,
			200, &withCheck)
		if withCheck.NotAsked != "" || withCheck.Problem != "" || withCheck.Report == nil || len(withCheck.Report.Problems) != 2 {
			t.Errorf("answer with a check: %+v", withCheck)
		}
		monitors, err = db.Monitors(ctx)
		must(t, err)
		if len(monitors) != 0 {
			t.Errorf("a try with a check stored a monitor: %+v", monitors)
		}

		// The answer's shape: report is null when there's no answer to read, and a problem
		// carries only its text and link.
		raw := func(body string, want int) string {
			t.Helper()
			rctx := auth.WithPrincipal(ctx, &auth.Principal{User: &domain.User{ID: "ada", Role: domain.RoleAdmin}})
			req := httptest.NewRequestWithContext(rctx, http.MethodPost, "/api/v1/monitors/try", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			c.mux.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("try: got %d, want %d: %.300s", w.Code, want, w.Body.String())
			}
			return w.Body.String()
		}
		rawBody := raw(body, 200)
		var shape map[string]json.RawMessage
		must(t, json.Unmarshal([]byte(rawBody), &shape))
		if _, ok := shape["report"]; !ok {
			t.Errorf("no report field: %s", rawBody)
		}
		var reportShape struct {
			Problems []map[string]json.RawMessage `json:"problems"`
		}
		must(t, json.Unmarshal(shape["report"], &reportShape))
		for name := range reportShape.Problems[0] {
			if name != "text" && name != "link" {
				t.Errorf("a problem has a field %q: %s", name, rawBody)
			}
		}

		// A failed ask is a normal answer: the app refused, and nobody could ask.
		rawBody = raw(`{"kind":"app","intervalSeconds":3600,"config":{"request":"refused","read":{"text":["message"]}}}`, 200)
		must(t, json.Unmarshal([]byte(rawBody), &shape))
		if string(shape["report"]) != "null" {
			t.Errorf("report: %s", shape["report"])
		}
		answer = TryMonitorAnswer{}
		must(t, json.Unmarshal([]byte(rawBody), &answer))
		if answer.Problem != "it answered HTTP 401" || answer.Report != nil || answer.NotAsked != "" {
			t.Errorf("answer: %+v", answer)
		}
		rawBody = raw(`{"kind":"app","intervalSeconds":3600,"config":{"request":"nosecret","read":{"text":["message"]}}}`, 200)
		answer = TryMonitorAnswer{}
		must(t, json.Unmarshal([]byte(rawBody), &answer))
		if !strings.Contains(answer.NotAsked, "could not read secret absent") || answer.Problem != "" || answer.Report != nil {
			t.Errorf("answer: %+v", answer)
		}
	})
}

// The try waits for 60 seconds at most, whatever timeoutSeconds says, and says what the app
// will have once the monitor is saved.
func TestTryMonitorWaitsAtMostAMinute(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(2 * time.Second)
			fmt.Fprint(w, `[]`)
		}))
		defer stall.Close()
		log := slog.New(slog.DiscardHandler)
		reqs := &requests.Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk, Log: log}
		old, err := reqs.Load(ctx)
		must(t, err)
		next := old.Catalog
		next.Requests = []requests.Request{{Name: "status", Description: "What is wrong", Method: http.MethodGet, URL: stall.URL, Class: domain.ClassRead}}
		if _, err := reqs.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}
		c := newConsole(db, clk)
		ms := monitor.New(monitor.Deps{Store: db, Sink: c.Signals, Clock: clk, Publisher: c.Publisher, Log: log,
			PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}, DataDir: t.TempDir(), Apps: reqs})
		ms.TryWait = time.Second // a test doesn't wait out a minute
		c.Monitors = ms

		var answer TryMonitorAnswer
		c.request(t, domain.RoleAdmin, http.MethodPost, "/monitors/try",
			`{"kind":"app","intervalSeconds":3600,"timeoutSeconds":300,"config":{"request":"status","read":{"text":["message"]}}}`,
			200, &answer)
		if answer.Problem != "it didn't answer within 1 seconds. Once it's saved, it has 300" || answer.Report != nil {
			t.Errorf("answer: %+v", answer)
		}
	})
}

// When the browser goes away, the ask is given up.
func TestTryMonitorBrowserGoesAway(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		stall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(2 * time.Second)
			fmt.Fprint(w, `[]`)
		}))
		defer stall.Close()
		log := slog.New(slog.DiscardHandler)
		reqs := &requests.Service{DB: db, Secrets: vault.New(db, nil, nil), Clock: clk, Log: log}
		old, err := reqs.Load(ctx)
		must(t, err)
		next := old.Catalog
		next.Requests = []requests.Request{{Name: "status", Description: "What is wrong", Method: http.MethodGet, URL: stall.URL, Class: domain.ClassRead}}
		if _, err := reqs.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}
		c := newConsole(db, clk)
		c.Monitors = monitor.New(monitor.Deps{Store: db, Sink: c.Signals, Clock: clk, Publisher: c.Publisher, Log: log,
			PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}, DataDir: t.TempDir(), Apps: reqs})

		rctx, cancel := context.WithCancel(auth.WithPrincipal(ctx, &auth.Principal{User: &domain.User{ID: "ada", Role: domain.RoleAdmin}}))
		req := httptest.NewRequestWithContext(rctx, http.MethodPost, "/api/v1/monitors/try",
			strings.NewReader(`{"kind":"app","intervalSeconds":3600,"config":{"request":"status","read":{"text":["message"]}}}`))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			c.mux.ServeHTTP(w, req)
		}()
		time.Sleep(100 * time.Millisecond)
		cancel()
		<-done
		if w.Code != 499 {
			t.Errorf("got %d, want 499: %.200s", w.Code, w.Body.String())
		}
	})
}

// Somebody who starts quietly mutes the monitor, looks at what it finds and mutes what they know about.
// Those are muted already, with the monitor, and have to stay so when the monitor isn't any more.
func TestAMutedProblemStaysMutedAfterItsMonitor(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, db.EnsureBuiltinSource(ctx))
		c := newConsole(db, clk)
		m := domain.Monitor{ID: "mon_library", Kind: domain.MonitorApp, Name: "Library health", Enabled: true, IntervalSeconds: 600, FailuresToFire: 2,
			NextRunAt: clk.Now().Add(time.Hour), Config: domain.MonitorConfig{Request: "library-health"}}
		own := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ID, Name: m.Name, Configured: true}
		must(t, db.CreateCheck(ctx, &own))
		m.CheckID = own.ID
		must(t, db.CreateMonitor(ctx, m, nil))
		problem := func(key, text string) string {
			check := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ProblemKey(key), Name: text, State: domain.CheckFiring, Configured: true}
			must(t, db.CreateCheck(ctx, &check))
			must(t, db.PutAppProblem(ctx, m.ID, domain.AppProblem{Key: key, CheckID: &check.ID, Text: text, FirstSeenAt: clk.Now(), LastSeenAt: clk.Now(), Seen: 2}))
			return check.ID
		}
		known, unknown := problem("9f2c4a71e0b3d585", "Disk full"), problem("b7e19c04d2a8f653", "Tiles missing")
		edit := func(id, change string) {
			c.request(t, domain.RoleAdmin, "PATCH", "/checks", `{"ids":["`+id+`"],"edit":`+change+`}`, 200, nil)
		}
		edit(own.ID, `{"muted":true}`)
		edit(known, `{"muted":true}`)
		edit(unknown, `{"impact":"none"}`) // that's no word about its mute
		edit(own.ID, `{"muted":false}`)
		for id, want := range map[string]bool{known: true, unknown: false} {
			if got, err := db.Check(ctx, id); err != nil || got.Muted != want {
				t.Errorf("%s: muted is %v, want %v (%v)", got.Name, got.Muted, want, err)
			}
		}
	})
}
