package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type console struct {
	*API
	mux *http.ServeMux
}

func newConsole(db *store.Store, clk *clock.Fake) console {
	log := slog.New(slog.DiscardHandler)
	pub, settings := bus.New(db, log), vault.New(db, nil, nil)
	projector := status.New(status.Deps{Store: db, Clock: clk, Publisher: pub, Settings: settings, Log: log})
	d := incident.Deps{Store: db, Clock: clk, Publisher: pub, Settings: settings, Projector: projector, Log: log}
	mux := http.NewServeMux()
	a := New(mux, Deps{Store: db, Clock: clk, Publisher: pub, Settings: settings, Projector: projector, Log: log,
		Incidents: incident.New(d), Maintenance: incident.NewMaintenance(d), Responder: overviewResponder{},
		Signals:  ingest.New(ingest.Deps{Store: db, Clock: clk, Publisher: pub, Settings: settings, Projector: projector, Log: log}),
		Monitors: monitor.New(monitor.Deps{Store: db, Clock: clk, Publisher: pub, Log: log}),
	})
	return console{a, mux}
}

func (c console) request(t *testing.T, role domain.Role, method, path, body string, want int, out any) {
	t.Helper()
	ctx := t.Context()
	if role != "" {
		ctx = auth.WithPrincipal(ctx, &auth.Principal{User: &domain.User{ID: "ada", Role: role}})
	}
	req := httptest.NewRequestWithContext(ctx, method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	c.mux.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: got %d, want %d: %.300s", method, path, w.Code, want, w.Body.String())
	}
	if out != nil {
		must(t, json.Unmarshal(w.Body.Bytes(), out))
	}
}

func TestConsoleCheckRules(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(ctx))
		rules := []domain.CheckRule{{Managed: true, MatchName: "web*", Muted: true}, {MatchName: "old"}}
		must(t, db.ReplaceCheckRules(ctx, rules))
		stored, err := db.CheckRules(ctx)
		must(t, err)
		web := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "web", Name: "Web"}
		mail := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mail", Name: "Mail"}
		must(t, db.CreateCheck(ctx, &web))
		must(t, db.CreateCheck(ctx, &mail))
		clk.Advance(time.Hour)
		for _, body := range []string{
			`[{"id":"` + rules[0].ID + `","matchName":"web*","muted":true},{"matchName":"*","impact":"none"}]`,
			`[{"matchName":"*","impact":"none"},{"id":"` + rules[0].ID + `","matchName":"mail","componentId":"missing"}]`,
			`[{"matchName":"*","impact":"none"}]`,
		} {
			var got []domain.CheckRule
			c.request(t, domain.RoleAdmin, "PUT", "/check-rules", body, 200, &got)
			if len(got) != 2 || !reflect.DeepEqual(got[0], stored[0]) {
				t.Fatal("file rule changed", got)
			}
			if got[1].Managed || got[1].Position != 1 || got[1].MatchName != "*" {
				t.Fatal(got)
			}
			first, err := db.Check(ctx, web.ID)
			must(t, err)
			second, err := db.Check(ctx, mail.ID)
			must(t, err)
			if !first.Muted || first.Impact != nil || second.Muted || second.EffectiveImpact() != domain.ImpactNone {
				t.Fatal(first, second)
			}
		}
		before, err := db.CheckRules(ctx)
		must(t, err)
		c.request(t, domain.RoleAdmin, "PUT", "/check-rules", `[{"componentId":"missing"}]`, 404, nil)
		after, err := db.CheckRules(ctx)
		must(t, err)
		if !reflect.DeepEqual(before, after) {
			t.Fatal("a refused edit replaced the rules", after)
		}
		var got []domain.CheckRule
		c.request(t, domain.RoleAdmin, "PUT", "/check-rules", `[{"id":"`+before[1].ID+`","matchName":"mail"}]`, 200, &got)
		if len(got) != 2 || got[1].ID != before[1].ID || got[1].MatchName != "mail" {
			t.Fatal(got)
		}
		c.request(t, domain.RoleAdmin, "PUT", "/check-rules", "[]", 200, &got)
		if len(got) != 1 || got[0].ID != rules[0].ID {
			t.Fatal(got)
		}
	})
}

func TestConsoleMonitorField(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		var problem struct{ Errors []struct{ Location string } }
		newConsole(db, clk).request(t, domain.RoleAdmin, "POST", "/monitors", `{"name":"Web","kind":"http","config":{},"intervalSeconds":60}`, 422, &problem)
		if len(problem.Errors) != 1 || problem.Errors[0].Location != "body.config.url" {
			t.Fatal(problem)
		}
	})
}

func TestConsoleStartMaintenance(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		component := domain.Component{Slug: "web", Name: "Web"}
		must(t, db.PutComponent(ctx, &component))
		for _, tc := range []struct {
			body     string
			duration time.Duration
		}{
			{"", 2 * time.Hour}, {"{}", 2 * time.Hour}, {`{"endsAt":"2026-12-20T13:30:00+01:00"}`, 30 * time.Minute},
		} {
			start := clk.Now().Add(24 * time.Hour)
			w, err := c.Maintenance.Schedule(ctx, domain.UserActor("ada"), domain.Maintenance{Title: "Upgrade", StartsAt: start, EndsAt: start.Add(2 * time.Hour), ComponentIDs: []string{component.ID}})
			must(t, err)
			path := "/maintenance/" + w.ID + "/start"
			c.request(t, domain.RoleResponder, "POST", path, `{"endsAt":"2026-12-20T12:00:00Z"}`, 422, nil)
			var got domain.Maintenance
			c.request(t, domain.RoleResponder, "POST", path, tc.body, 200, &got)
			if got.Status != domain.MaintenanceActive || !got.StartsAt.Equal(clk.Now()) || !got.EndsAt.Equal(clk.Now().Add(tc.duration)) {
				t.Fatal(got)
			}
			c.request(t, domain.RoleResponder, "POST", path, tc.body, 409, nil)
		}
	})
}

func TestConsoleResolveOnlyReviewedChecks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		c := newConsole(db, clk)
		must(t, db.EnsureBuiltinSource(ctx))
		fire := func(name string) domain.Check {
			check := domain.Check{Name: name, ExternalKey: name, SourceID: domain.BuiltinSourceID, State: domain.CheckFiring}
			must(t, db.CreateCheck(ctx, &check))
			return check
		}
		web := fire("Web")
		i, err := c.Incidents.Open(ctx, domain.System, core.OpenIncident{Title: "Web", Automatic: true, CheckIDs: []string{web.ID}})
		must(t, err)
		path := "/incidents/" + i.ID + "/status"
		body := `{"status":"resolved","clearChecks":["` + web.ID + `"]}`
		mail := fire("Mail")
		_, err = c.Incidents.AttachChecks(ctx, i.ID, []domain.Check{mail}, "")
		must(t, err)
		c.request(t, domain.RoleResponder, "POST", path, `{"status":"resolved","clearFiring":true}`, 422, nil)
		var problem struct{ Detail string }
		c.request(t, domain.RoleResponder, "POST", path, body, 409, &problem)
		if !strings.Contains(problem.Detail, "Mail") || strings.Contains(problem.Detail, "Web") {
			t.Fatal(problem)
		}
		for _, check := range []domain.Check{web, mail} {
			v, err := db.Check(ctx, check.ID)
			must(t, err)
			if v.State != domain.CheckFiring || v.IncidentID == nil {
				t.Fatal(v)
			}
		}
		c.request(t, domain.RoleResponder, "POST", path, `{"status":"resolved","clearChecks":["`+web.ID+`","`+mail.ID+`"]}`, 200, nil)
	})
}
