package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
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
