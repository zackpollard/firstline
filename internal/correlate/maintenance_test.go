package correlate

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (f *fixture) window(duration time.Duration, components ...string) domain.Maintenance {
	f.t.Helper()
	m, err := f.windows.Schedule(f.ctx, operator, domain.Maintenance{Title: "Upgrade", ComponentIDs: components, StartsAt: f.clk.Now(), EndsAt: f.clk.Now().Add(duration)})
	f.must(err)
	return *m
}

func (f *fixture) complete(m domain.Maintenance) {
	f.t.Helper()
	_, err := f.windows.Complete(f.ctx, operator, m.ID)
	f.must(err)
}

func TestMaintenanceEndsWithCheckStillFiring(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		c := f.fire("web", f.component("Photos", f.component("DB", host)))
		m := f.window(time.Hour, host)
		if next := f.tick(time.Minute); !next.Equal(m.EndsAt) {
			f.t.Fatal(next)
		}
		if saved := f.check(c.ID); saved.SuppressedBy == nil || *saved.SuppressedBy != m.ID {
			f.t.Fatal(saved)
		}
		f.tick(0)
		f.list(0)
		f.clk.Set(m.EndsAt)
		_, err := f.windows.Tick(f.ctx)
		f.must(err)
		if next := f.tick(0); !next.Equal(m.EndsAt.Add(time.Minute)) {
			f.t.Fatal(next)
		}
		saved := f.check(c.ID)
		if saved.SuppressedBy != nil || saved.SuppressedUntil == nil || !saved.SuppressedUntil.Equal(m.EndsAt) {
			f.t.Fatal(saved)
		}
		f.tick(time.Minute - time.Millisecond)
		f.list(0)
		f.tick(time.Millisecond)
		f.only(domain.IncidentTriggered)
		events, err := f.db.EventsAfter(f.ctx, 0, 100)
		f.must(err)
		events = slices.DeleteFunc(events, func(e domain.Event) bool { return e.Type != core.EventCheckChanged })
		if len(events) != 2 || events[0].ObjectID != c.ID || events[1].ObjectID != c.ID {
			f.t.Fatal(events)
		}
	})
}

func TestOverlapAndMissedEnd(t *testing.T) {
	each(t, func(f *fixture) {
		host := f.component("atlas")
		web := f.component("Photos", host)
		c := f.fire("web", web)
		quiet := f.fire("host", host)
		short := f.window(2*time.Minute, web)
		long := f.window(10*time.Minute, host)
		if next := f.tick(0); !next.Equal(short.EndsAt) {
			f.t.Fatal(next)
		}
		if by := f.check(c.ID).SuppressedBy; by == nil || *by != long.ID {
			f.t.Fatal(by)
		}
		f.observe(&quiet, domain.CheckOK)
		if next := f.tick(2 * time.Minute); !next.Equal(long.EndsAt) {
			f.t.Fatal(next)
		}
		f.list(0)
		f.clk.Advance(time.Minute)
		f.complete(long)
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
		if saved := f.check(quiet.ID); saved.SuppressedBy != nil || saved.IncidentID != nil {
			f.t.Fatal(saved)
		}
	})
}

func TestEarliestWake(t *testing.T) {
	each(t, func(f *fixture) {
		_, inc := f.recovered()
		m := f.window(2*time.Minute, f.component("atlas"))
		f.fire("other", f.component("Mail"))
		if next := f.tick(0); !next.Equal(f.clk.Now().Add(time.Minute)) {
			f.t.Fatal(next)
		}
		if next := f.tick(time.Minute); !next.Equal(m.EndsAt) {
			f.t.Fatal(next)
		}
		if next := f.tick(time.Minute); !next.Equal(inc.StableSince.Add(5 * time.Minute)) {
			f.t.Fatal(next)
		}
	})
}

type failedPublish struct{ err error }

func (p failedPublish) Publish(context.Context, string, string, string, any) error { return p.err }

func TestSuppressionAndEventCommitTogether(t *testing.T) {
	each(t, func(f *fixture) {
		c := f.fire("web", f.component("Photos"))
		f.window(time.Hour, *c.ComponentID)
		bad := f.deps
		failure := errors.New("outbox unavailable")
		bad.Publisher = failedPublish{failure}
		if _, err := New(bad).Tick(f.ctx); !errors.Is(err, failure) {
			f.t.Fatal(err)
		}
		if f.check(c.ID).SuppressedBy != nil {
			f.t.Fatal("suppression survived rollback")
		}
		f.tick(time.Minute)
		f.list(0)
		if f.check(c.ID).SuppressedBy == nil {
			f.t.Fatal("suppression was lost")
		}
	})
}

// A runner has no component, but its host goes down with the ones that it's there for.
func TestMaintenanceOfASiteCoversItsRunner(t *testing.T) {
	each(t, func(f *fixture) {
		f.must(f.db.EnsureBuiltinSource(f.ctx))
		r := domain.Runner{Name: "attic", PublicKey: "key"}
		f.must(f.db.CreateRunner(f.ctx, &r))
		host := f.component("atlas")
		web, jobs, elsewhere := f.component("Photos", host), f.component("Backups"), f.component("Mail")
		monitor := func(name, component string, m domain.Monitor) {
			f.t.Helper()
			c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_" + name, Name: name, State: domain.CheckOK}
			if component != "" {
				c.ComponentID = &component
			}
			c.Muted = component == ""
			f.must(f.db.CreateCheck(f.ctx, &c))
			m.ID, m.Name, m.CheckID, m.Enabled, m.IntervalSeconds = c.ExternalKey, name, c.ID, true, 60
			f.must(f.db.CreateMonitor(f.ctx, m, nil))
		}
		backups, err := f.db.Component(f.ctx, jobs)
		f.must(err)
		backups.RunnerID = &r.ID
		f.must(f.db.PutComponent(f.ctx, &backups))
		monitor("web", web, domain.Monitor{Kind: domain.MonitorHTTP, RunnerID: &r.ID})
		monitor("backup", jobs, domain.Monitor{Kind: domain.MonitorHeartbeat})
		monitor("mail", elsewhere, domain.Monitor{Kind: domain.MonitorHTTP})
		monitor("nobody cares", "", domain.Monitor{Kind: domain.MonitorHTTP, RunnerID: &r.ID})
		now := f.clk.Now()
		away := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: domain.RunnerLink{ID: r.ID}.CheckKey(), Name: "Connection to attic", ReportedImpact: domain.ImpactDegraded, State: domain.CheckFiring, BadSince: &now}
		f.must(f.db.CreateCheck(f.ctx, &away))

		short := f.window(10*time.Minute, jobs)
		f.window(time.Hour, host)
		f.tick(5 * time.Minute)
		f.list(0)
		if by := f.check(away.ID).SuppressedBy; by == nil || *by != short.ID {
			f.t.Fatal("suppressed by", by)
		}
		f.clk.Set(short.EndsAt) // and from then on, a job could be missed
		_, err = f.windows.Tick(f.ctx)
		f.must(err)
		f.tick(0)
		f.list(0)
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
	})
}

func TestMaintenanceOfHalfASiteDoesNotCoverItsRunner(t *testing.T) {
	each(t, func(f *fixture) {
		f.must(f.db.EnsureBuiltinSource(f.ctx))
		r := domain.Runner{Name: "attic", PublicKey: "key"}
		f.must(f.db.CreateRunner(f.ctx, &r))
		photos := f.component("Photos")
		for name, component := range map[string]*string{"web": &photos, "printer": nil} {
			c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_" + name, Name: name, State: domain.CheckOK, ComponentID: component}
			f.must(f.db.CreateCheck(f.ctx, &c))
			f.must(f.db.CreateMonitor(f.ctx, domain.Monitor{ID: c.ExternalKey, Kind: domain.MonitorHTTP, Name: name, CheckID: c.ID, Enabled: true, IntervalSeconds: 60, RunnerID: &r.ID}, nil))
		}
		now := f.clk.Now()
		away := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: domain.RunnerLink{ID: r.ID}.CheckKey(), Name: "Connection to attic", ReportedImpact: domain.ImpactDegraded, State: domain.CheckFiring, BadSince: &now}
		f.must(f.db.CreateCheck(f.ctx, &away))
		f.window(time.Hour, photos)
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
	})
}

// Monitors that are still compared with another tool's are all muted. The runner's check is there for
// them all the same, and so is the window.
func TestMaintenanceOfASiteWhereEverythingIsMuted(t *testing.T) {
	each(t, func(f *fixture) {
		f.must(f.db.EnsureBuiltinSource(f.ctx))
		r := domain.Runner{Name: "attic", PublicKey: "key"}
		f.must(f.db.CreateRunner(f.ctx, &r))
		photos := f.component("Photos")
		c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_web", Name: "web", State: domain.CheckOK, ComponentID: &photos, Muted: true}
		f.must(f.db.CreateCheck(f.ctx, &c))
		f.must(f.db.CreateMonitor(f.ctx, domain.Monitor{ID: c.ExternalKey, Kind: domain.MonitorHTTP, Name: "web", CheckID: c.ID, Enabled: true, IntervalSeconds: 60, RunnerID: &r.ID}, nil))
		now := f.clk.Now()
		away := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: domain.RunnerLink{ID: r.ID}.CheckKey(), Name: "Connection to attic", ReportedImpact: domain.ImpactDegraded, State: domain.CheckFiring, BadSince: &now}
		f.must(f.db.CreateCheck(f.ctx, &away))
		m := f.window(2*time.Hour, photos)
		f.tick(time.Hour)
		f.list(0)
		f.clk.Set(m.EndsAt)
		_, err := f.windows.Tick(f.ctx)
		f.must(err)
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
	})
}
