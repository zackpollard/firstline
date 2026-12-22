package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestMonitorSettingsOverTheAPI(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(t.Context()))
		var made CreatedMonitor
		c.request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"Backup","kind":"heartbeat","slug":"backup","config":{"schedule":"0 3 * * *","timezone":"Europe/London","ignoreUnfinished":true}}`, 200, &made)
		if m := made.Monitor; m.Slug != "backup" || m.IntervalSeconds != 0 || m.Config.HeartbeatGrace != 3600 || !m.NextRunAt.Equal(time.Date(2026, 12, 21, 4, 0, 0, 0, time.UTC)) {
			t.Fatalf("%+v", m)
		}
		path := "/monitors/" + made.Monitor.ID
		var m domain.Monitor
		// A client that knows neither leaves them alone.
		c.request(t, domain.RoleAdmin, "PUT", path, `{"name":"Backup","kind":"heartbeat","config":{},"intervalSeconds":60}`, 200, &m)
		if m.Slug != "backup" || m.CountsUnfinished() || m.IntervalSeconds != 60 {
			t.Errorf("%+v", m)
		}
		c.request(t, domain.RoleAdmin, "PUT", path, `{"name":"Backup","kind":"heartbeat","slug":"","config":{"ignoreUnfinished":false},"intervalSeconds":60}`, 200, &m)
		if m.Slug != "" || !m.CountsUnfinished() {
			t.Errorf("%+v", m)
		}
		var problem struct{ Errors []struct{ Location string } }
		c.request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"B","kind":"heartbeat","config":{}}`, 422, &problem)
		if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.intervalSeconds" {
			t.Error(problem)
		}
		c.request(t, domain.RoleAdmin, "PUT", path, `{"name":"Backup","kind":"heartbeat","slug":"b","config":{},"intervalSeconds":60}`, 200, nil)
		var clash struct{ Detail string }
		c.request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"B","kind":"heartbeat","slug":"b","config":{},"intervalSeconds":60}`, 409, &clash)
		if !strings.Contains(clash.Detail, "slug") {
			t.Error(clash)
		}
		c.request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"Router","kind":"ping","config":{"hostname":"192.0.2.1"},"intervalSeconds":60}`, 200, nil)
	})
}

func TestAMonitorFromARunnerOverTheAPI(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(ctx))
		r := domain.Runner{Name: "attic", PublicKey: "key"}
		must(t, db.CreateRunner(ctx, &r))
		body := func(more string) string {
			return `{"name":"NAS","kind":"tcp","config":{"address":"nas:22"},"intervalSeconds":60` + more + `}`
		}
		var problem struct{ Errors []struct{ Location string } }
		c.request(t, domain.RoleAdmin, "POST", "/monitors", body(`,"runnerId":"rnr_none"`), 422, &problem)
		if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.runnerId" {
			t.Error(problem)
		}
		var made CreatedMonitor
		c.request(t, domain.RoleAdmin, "POST", "/monitors", body(`,"runnerId":"`+r.ID+`"`), 200, &made)
		path := "/monitors/" + made.Monitor.ID
		for _, tc := range []struct {
			more string
			kept bool
		}{{"", true}, {`,"runnerId":""`, false}} {
			var m domain.Monitor
			c.request(t, domain.RoleAdmin, "PUT", path, body(tc.more), 200, &m)
			if (m.RunnerID != nil) != tc.kept {
				t.Errorf("%s: %+v", tc.more, m)
			}
		}
		c.request(t, domain.RoleAdmin, "PUT", path, body(`,"runnerId":"`+r.ID+`"`), 200, nil)
		var away struct{ Detail string }
		c.request(t, domain.RoleResponder, "POST", path+"/run", "", 409, &away)
		if !strings.Contains(away.Detail, "attic isn't connected") {
			t.Error(away)
		}
	})
}

func TestMonitorHistory(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(ctx))
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer server.Close()
		var web, backup CreatedMonitor
		c.request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"Web","kind":"http","config":{"url":"`+server.URL+`"},"intervalSeconds":60}`, 200, &web)
		c.request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"Backup","kind":"heartbeat","config":{},"intervalSeconds":60}`, 200, &backup)
		c.request(t, domain.RoleResponder, "POST", "/monitors/"+web.Monitor.ID+"/run", "", 200, nil)
		clk.Advance(48 * time.Hour)
		c.request(t, domain.RoleResponder, "POST", "/monitors/"+web.Monitor.ID+"/run", "", 200, nil)
		certificate := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: web.Monitor.CertificateKey(), Name: "Certificate of Web"}
		must(t, db.CreateCheck(ctx, &certificate))
		for _, checkID := range []string{web.Monitor.CheckID, certificate.ID} {
			i := domain.Incident{Title: "x", Status: domain.IncidentInvestigating}
			must(t, db.CreateIncident(ctx, &i))
			must(t, db.JoinIncidentCheck(ctx, i.ID, checkID))
		}

		var h MonitorHistory
		c.request(t, domain.RoleViewer, "GET", "/monitors/"+web.Monitor.ID+"/history", "", 200, &h)
		if len(h.Hours) != 2 || h.Hours[0].Runs != 1 || h.Hours[0].AverageMS == nil || h.Runs == nil || len(h.Runs) != 0 || len(h.Incidents) != 2 || h.Uptime.Day == nil || *h.Uptime.Day != 100 {
			t.Errorf("%+v", h)
		}
		c.request(t, domain.RoleViewer, "GET", "/monitors/"+web.Monitor.ID+"/history?days=1", "", 200, &h)
		if len(h.Hours) != 1 {
			t.Errorf("%+v", h.Hours)
		}

		w := httptest.NewRecorder()
		c.Monitors.(*monitor.Service).Handler().ServeHTTP(w, httptest.NewRequest("POST", strings.TrimPrefix(backup.URL, "https://fl.example")+"/2", strings.NewReader("disk full")))
		c.request(t, domain.RoleViewer, "GET", "/monitors/"+backup.Monitor.ID+"/history", "", 200, &h)
		if w.Code != 200 || len(h.Runs) != 1 || h.Runs[0].State != domain.JobFailed || *h.Runs[0].ExitCode != 2 || h.Runs[0].Output != "disk full" || len(h.Incidents) != 0 {
			t.Errorf("%d %+v", w.Code, h)
		}
		c.request(t, domain.RoleViewer, "GET", "/monitors/mon_gone/history", "", 404, nil)
		c.request(t, "", "GET", "/monitors/"+web.Monitor.ID+"/history", "", 401, nil)
	})
}

func TestThePingKeyIsShownOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		var key domain.PingKey
		c.request(t, domain.RoleViewer, "GET", "/ping-key", "", 200, &key)
		if key != (domain.PingKey{}) {
			t.Fatal(key)
		}
		var made NewPingKey
		c.request(t, domain.RoleResponder, "PUT", "/ping-key", `{}`, 403, nil)
		c.request(t, domain.RoleAdmin, "PUT", "/ping-key", `{}`, 200, &made)
		if len(made.Key) < 20 {
			t.Fatal(made)
		}
		c.request(t, domain.RoleViewer, "GET", "/ping-key", "", 200, &key)
		if key.Hint == "" || !strings.HasSuffix(made.Key, strings.TrimPrefix(key.Hint, "…")) || strings.Contains(key.Hint, made.Key) {
			t.Error(key)
		}
		c.request(t, domain.RoleAdmin, "PUT", "/ping-key", `{"key":"0123456789abcdef"}`, 200, &made)
		if made.Key != "0123456789abcdef" {
			t.Error(made)
		}
		var problem struct{ Errors []struct{ Location string } }
		c.request(t, domain.RoleAdmin, "PUT", "/ping-key", `{"key":"short"}`, 422, &problem)
		if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.key" {
			t.Error(problem)
		}
		must(t, db.PutPingKey(t.Context(), "fedcba9876543210", true))
		c.request(t, domain.RoleAdmin, "PUT", "/ping-key", `{}`, 409, nil)
	})
}
