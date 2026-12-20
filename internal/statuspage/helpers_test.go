package statuspage

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

var ctx = context.Background()

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// fixture is a status page over a real store, with settings and uptime the test controls.
type fixture struct {
	t        *testing.T
	store    *store.Store
	clock    *clock.Fake
	settings domain.Settings
	broken   atomic.Bool  // makes every page fail to build
	builds   atomic.Int64 // how often settings were read, which is once for each build
	days     map[string][]domain.DayUptime
	noUptime error
	service  *Service
}

func each(t *testing.T, fn func(f *fixture)) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) { fn(newFixture(t, s, clk)) })
}

func newFixture(t *testing.T, s *store.Store, clk *clock.Fake) *fixture {
	f := &fixture{t: t, store: s, clock: clk, settings: domain.DefaultSettings(), days: map[string][]domain.DayUptime{}}
	f.settings.StatusPage.Title = "Example Cloud"
	f.service = New(Deps{
		Store: s, Uptime: f, Settings: f, Clock: clk, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		BaseURL:          &url.URL{Scheme: "https", Host: "status.example.com"},
		SubscribeEnabled: func(context.Context) bool { return true },
	})
	return f
}

func (f *fixture) Settings(context.Context) (domain.Settings, error) {
	f.builds.Add(1)
	if f.broken.Load() {
		return domain.Settings{}, errors.New("the database is gone")
	}
	return f.settings, nil
}

func (f *fixture) Uptime(_ context.Context, days int, ids ...string) ([]domain.Uptime, error) {
	if f.noUptime != nil {
		return nil, f.noUptime
	}
	var out []domain.Uptime
	for _, id := range ids {
		u := domain.Uptime{ComponentID: id, Days: f.days[id]}
		if u.Days == nil {
			u.Days = history(days, nil)
		}
		full := 100.0
		u.Percent = &full
		out = append(out, u)
	}
	return out, nil
}

// history is a run of good days ending today, with some replaced, keyed by how long ago they were.
func history(days int, bad map[int]domain.DayUptime) []domain.DayUptime {
	out := make([]domain.DayUptime, days)
	for i := range out {
		ago := days - 1 - i
		d, ok := bad[ago]
		if !ok {
			d = domain.DayUptime{Worst: domain.StatusOperational, HasData: true}
		}
		d.Date = storetest.Start.AddDate(0, 0, -ago).Format(time.DateOnly)
		out[i] = d
	}
	return out
}

func (f *fixture) component(name string, public bool, status domain.ComponentStatus) domain.Component {
	f.t.Helper()
	return f.put(domain.Component{Name: name, Public: public}, status)
}

func (f *fixture) put(c domain.Component, status domain.ComponentStatus) domain.Component {
	f.t.Helper()
	if c.Slug == "" {
		c.Slug = c.Name
	}
	must(f.t, f.store.PutComponent(ctx, &c))
	_, err := f.store.SetComponentStatus(ctx, c.ID, status, f.clock.Now())
	must(f.t, err)
	c.Status = status
	return c
}

func (f *fixture) incident(v domain.Incident, impact domain.Impact, components ...domain.Component) domain.Incident {
	f.t.Helper()
	if v.Status == "" {
		v.Status = domain.IncidentInvestigating
	}
	if v.Title == "" {
		v.Title = "internal title"
	}
	v.Severity = domain.SeverityMajor
	for _, c := range components {
		v.Components = append(v.Components, domain.IncidentComponent{ComponentID: c.ID, Impact: impact, AddedAt: f.clock.Now()})
	}
	must(f.t, f.store.CreateIncident(ctx, &v))
	return v
}

func (f *fixture) update(v domain.Incident, status domain.IncidentStatus, body string) domain.Update {
	f.t.Helper()
	u := domain.Update{IncidentID: &v.ID, Status: string(status), Body: body, Actor: domain.System}
	must(f.t, f.store.InsertUpdate(ctx, &u))
	return u
}

func (f *fixture) resolve(v domain.Incident) {
	f.t.Helper()
	now := f.clock.Now()
	v.Status, v.ResolvedAt = domain.IncidentResolved, &now
	must(f.t, f.store.UpdateIncident(ctx, &v))
}

func (f *fixture) window(m domain.Maintenance, components ...domain.Component) domain.Maintenance {
	f.t.Helper()
	if m.StartsAt.IsZero() {
		m.StartsAt = f.clock.Now()
	}
	if m.EndsAt.IsZero() {
		m.EndsAt = m.StartsAt.Add(time.Hour)
	}
	for _, c := range components {
		m.ComponentIDs = append(m.ComponentIDs, c.ID)
	}
	must(f.t, f.store.PutMaintenance(ctx, &m))
	return m
}

func (f *fixture) get(path string, header ...string) *httptest.ResponseRecorder {
	return f.request(http.MethodGet, path, header...)
}

func (f *fixture) request(method, path string, header ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	f.service.Handler().ServeHTTP(w, r)
	return w
}

// page returns the body of a page that must exist. It moves the clock on so nothing is cached.
func (f *fixture) page(path string) string {
	f.t.Helper()
	f.clock.Advance(freshFor)
	w := f.get(path)
	if w.Code != http.StatusOK {
		f.t.Fatalf("%s: %d", path, w.Code)
	}
	return w.Body.String()
}
