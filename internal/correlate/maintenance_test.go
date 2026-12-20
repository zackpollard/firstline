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
