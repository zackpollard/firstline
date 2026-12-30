package correlate

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var operator = domain.UserActor("ada")

type fixture struct {
	t           *testing.T
	ctx         context.Context
	db          *store.Store
	clk         *clock.Fake
	exec        storetest.Exec
	incidents   *incident.Service
	windows     *incident.Maintenance
	status      *status.Service
	ingest      *ingest.Service
	calls       *recorder
	deps        Deps
	source      string
	projections int
}

func each(t *testing.T, test func(*fixture)) {
	t.Helper()
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		log := slog.New(slog.DiscardHandler)
		settings, events := vault.New(db, nil, nil), bus.New(db, log)
		f := &fixture{t: t, ctx: t.Context(), db: db, clk: clk, exec: exec}
		f.status = status.New(status.Deps{Store: db, Publisher: events, Settings: settings, Clock: clk, Log: log})
		deps := incident.Deps{Store: db, Publisher: events, Projector: f.status, Settings: settings, Clock: clk, Log: log}
		f.incidents, f.windows = incident.New(deps), incident.NewMaintenance(deps)
		f.ingest = ingest.New(ingest.Deps{Store: db, Publisher: events, Projector: f.status, Settings: settings, Clock: clk, Log: log})
		f.calls = &recorder{Incidents: f.incidents, db: db}
		f.deps = Deps{Store: db, Incidents: f.calls, Settings: settings, Publisher: events, Projector: f, Clock: clk, Log: log}
		f.source = f.addSource("webhook")
		test(f)
	})
}

// Recompute counts the correlator's own projections, not the incident service's.
func (f *fixture) Recompute(ctx context.Context, ids ...string) error {
	f.projections++
	return f.status.Recompute(ctx, ids...)
}

func (f *fixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) addSource(name string) string {
	s := domain.Source{Kind: "webhook", Enabled: true, Name: name}
	f.must(f.db.CreateSource(f.ctx, &s, name))
	return s.ID
}

func (f *fixture) component(name string, deps ...string) string {
	f.t.Helper()
	c := domain.Component{Name: name, Slug: name, Public: true, DependsOn: deps}
	f.must(f.db.PutComponent(f.ctx, &c))
	return c.ID
}

func (f *fixture) fire(name, component string) domain.Check {
	f.t.Helper()
	now := f.clk.Now()
	c := domain.Check{Name: name, ExternalKey: id.New("key"), SourceID: f.source, State: domain.CheckFiring, BadSince: &now}
	if component != "" {
		c.ComponentID = &component
	}
	f.must(f.db.CreateCheck(f.ctx, &c))
	return c
}

func (f *fixture) observe(c *domain.Check, state domain.CheckState) {
	f.t.Helper()
	now := f.clk.Now()
	if state == domain.CheckFiring && now.Sub(c.StateSince) >= time.Minute {
		c.BadSince = &now
	}
	c.State, c.StateSince = state, now
	f.must(f.db.ObserveCheck(f.ctx, c))
}

func (f *fixture) check(id string) domain.Check {
	f.t.Helper()
	c, err := f.db.Check(f.ctx, id)
	f.must(err)
	return c
}

func (f *fixture) tick(after time.Duration) time.Time {
	f.t.Helper()
	f.clk.Advance(after)
	next, err := New(f.deps).Tick(f.ctx)
	f.must(err)
	return next
}

func (f *fixture) list(count int) []domain.Incident {
	f.t.Helper()
	list, err := f.db.Incidents(f.ctx, store.IncidentFilter{Limit: count + 1})
	f.must(err)
	if len(list) != count {
		f.t.Fatalf("got %d incidents, want %d", len(list), count)
	}
	return list
}

func (f *fixture) only(status domain.IncidentStatus) domain.Incident {
	f.t.Helper()
	inc := f.list(1)[0]
	if inc.Status != status {
		f.t.Fatalf("got %s, want %s", inc.Status, status)
	}
	return inc
}

func (f *fixture) settings(s domain.CorrelationSettings) {
	f.must(f.db.PutSetting(f.ctx, "correlation", s, false))
}

func TestTicker(t *testing.T) {
	e := New(Deps{})
	want := []string{"check.changed", "incident.opened", "incident.updated", "incident.resolved", "incident.merged", "incident.reopened",
		"maintenance.changed", "components.changed", "settings.changed", "run.changed", "question.changed", "toolcall.changed"}
	got := e.Wakes()
	slices.Sort(got)
	slices.Sort(want)
	if e.Name() != "correlate" || !slices.Equal(got, want) {
		t.Fatal(e.Name(), got)
	}
}

func TestDueTimeAndProjection(t *testing.T) {
	each(t, func(f *fixture) {
		c := f.fire("web", f.component("Photos"))
		grace := int64(17)
		c.GraceSeconds = &grace
		f.must(f.db.ConfigureCheck(f.ctx, &c))
		if next := f.tick(0); !next.Equal(f.clk.Now().Add(17 * time.Second)) {
			f.t.Fatal(next)
		}
		f.list(0)
		if next := f.tick(17 * time.Second); !next.IsZero() || f.projections != 2 {
			f.t.Fatal(next, f.projections)
		}
		inc := f.only(domain.IncidentTriggered)
		if inc.Title != "Photos is down" || !inc.Automatic || inc.Severity != domain.SeverityMajor || !inc.Public {
			f.t.Fatal(inc)
		}
		f.tick(0)
		if !slices.Equal(f.calls.calls, []string{"open"}) {
			f.t.Fatal(f.calls.calls)
		}
	})
}

func TestNonCountingChecksNeverOpen(t *testing.T) {
	each(t, func(f *fixture) {
		id := f.component("Photos")
		muted := f.fire("muted", id)
		muted.Muted = true
		f.must(f.db.ConfigureCheck(f.ctx, &muted))
		none := f.fire("no impact", id)
		none.ReportedImpact = domain.ImpactNone
		f.must(f.db.ObserveCheck(f.ctx, &none))
		unknown := f.fire("disabled", id)
		f.must(f.db.MarkCheckUnknown(f.ctx, unknown.ID, f.clk.Now()))
		if next := f.tick(0); !next.IsZero() {
			f.t.Fatal(next)
		}
		f.tick(time.Hour)
		f.list(0)
	})
}

func TestZeroGraceAndResolutionInSameTickAsChange(t *testing.T) {
	each(t, func(f *fixture) {
		s := domain.DefaultSettings().Correlation
		s.GraceSeconds, s.ResolveSeconds = 0, 0
		f.settings(s)
		id := f.component("atlas")
		host, err := f.db.Component(f.ctx, id)
		f.must(err)
		host.Public, host.Critical = false, true
		f.must(f.db.PutComponent(f.ctx, &host))
		c := f.fire("host", id)
		f.tick(0)
		inc := f.only(domain.IncidentTriggered)
		if inc.Public || inc.Severity != domain.SeverityCritical {
			f.t.Fatal(inc)
		}
		f.observe(&c, domain.CheckOK)
		f.tick(0)
		f.only(domain.IncidentResolved)
	})
}

// Problems of one monitor that begin together belong to one incident, and those of two monitors
// don't, because their origin is their monitor.
func TestProblemsOfOneMonitorGroupTogether(t *testing.T) {
	each(t, func(f *fixture) {
		f.must(f.db.EnsureBuiltinSource(f.ctx))
		now := f.clk.Now()
		mk := func(monitorID, key string) domain.Check {
			c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: monitorID + domain.ProblemSuffix + key,
				Name: monitorID + ": " + key, State: domain.CheckFiring, StateSince: now, BadSince: &now,
				ReportedImpact: domain.ImpactDegraded, Configured: true}
			f.must(f.db.CreateCheck(f.ctx, &c))
			return c
		}
		a := mk("mon_1", "aaa")
		b := mk("mon_1", "bbb")
		c := mk("mon_2", "ccc")
		f.tick(0)
		f.list(0) // the grace hasn't passed
		f.tick(61 * time.Second)
		f.list(2)
		ra, rb, rc := f.check(a.ID), f.check(b.ID), f.check(c.ID)
		if ra.IncidentID == nil || rb.IncidentID == nil || rc.IncidentID == nil {
			f.t.Fatalf("%v %v %v", ra.IncidentID, rb.IncidentID, rc.IncidentID)
		}
		if *ra.IncidentID != *rb.IncidentID {
			f.t.Errorf("two problems of one monitor opened %s and %s", *ra.IncidentID, *rb.IncidentID)
		}
		if *ra.IncidentID == *rc.IncidentID {
			f.t.Errorf("two monitors' problems opened one incident %s", *ra.IncidentID)
		}
	})
}
