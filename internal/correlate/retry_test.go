package correlate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestFailedGroupsDoNotStopOthers(t *testing.T) {
	each(t, func(f *fixture) {
		for _, name := range []string{"A", "B", "C", "D"} {
			f.fire(name, f.component(name))
		}
		a, b := errors.New("first failure"), errors.New("second failure")
		var log bytes.Buffer
		f.deps.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
		f.calls.fail = func(string, string) error {
			switch len(f.calls.calls) {
			case 1:
				return a
			case 2:
				return fmt.Errorf("another writer: %w", domain.ErrConflict)
			case 3:
				return b
			}
			return nil
		}
		f.clk.Advance(time.Minute)
		_, err := New(f.deps).Tick(f.ctx)
		if !errors.Is(err, a) || !errors.Is(err, b) || errors.Is(err, domain.ErrConflict) ||
			!strings.Contains(log.String(), "level=DEBUG") || f.projections != 1 {
			f.t.Fatal(err, log.String())
		}
		if got := f.only(domain.IncidentTriggered); got.Title != "D is down" {
			f.t.Fatal(got)
		}
		f.calls.fail = nil
		f.tick(0)
		f.list(4)
	})
}

func TestReopenAndAttachAreAtomic(t *testing.T) {
	for _, method := range []string{"reopen", "attach"} {
		t.Run(method, func(t *testing.T) {
			each(t, func(f *fixture) {
				c, inc := f.recovered()
				f.tick(5 * time.Minute)
				f.observe(&c, domain.CheckFiring)
				f.calls.fail = func(call, id string) error {
					if call == method && id == inc.ID {
						return domain.ErrConflict
					}
					return nil
				}
				f.tick(0)
				f.only(domain.IncidentResolved)
				if f.check(c.ID).IncidentID != nil {
					f.t.Fatal("link survived rollback")
				}
				f.calls.fail = nil
				f.tick(0)
				f.only(domain.IncidentInvestigating)
			})
		})
	}
}

func TestClearConflictDefersWholeGroup(t *testing.T) {
	each(t, func(f *fixture) {
		c := f.fire("web", f.component("Photos"))
		f.tick(time.Minute)
		f.observe(&c, domain.CheckOK)
		other := f.fire("database", *c.ComponentID)
		f.calls.fail = func(method, id string) error { return domain.ErrConflict }
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
		if len(f.calls.calls) != 2 || f.check(other.ID).IncidentID != nil {
			f.t.Fatal(f.calls.calls)
		}
		f.calls.fail = nil
		f.tick(0)
		f.only(domain.IncidentInvestigating)
		if f.check(other.ID).IncidentID == nil {
			f.t.Fatal("missing attachment")
		}
	})
}

func TestResolveConflictRetriedFromState(t *testing.T) {
	each(t, func(f *fixture) {
		c, inc := f.recovered()
		f.calls.fail = func(method, id string) error { return domain.ErrConflict }
		f.tick(5 * time.Minute)
		got := f.only(domain.IncidentMonitoring)
		if got.Version != inc.Version || f.check(c.ID).IncidentID == nil {
			f.t.Fatal(got)
		}
		f.calls.fail = nil
		f.tick(0)
		f.only(domain.IncidentResolved)
	})
}

func TestMuteWhileAnotherGroupCommits(t *testing.T) {
	each(t, func(f *fixture) {
		f.fire("A", f.component("Mail"))
		c := f.fire("B", f.component("Photos"))
		f.calls.afterOpen = func() {
			c.Muted = true
			f.must(f.db.ConfigureCheck(f.ctx, &c))
		}
		f.tick(time.Minute)
		f.only(domain.IncidentTriggered)
		if f.check(c.ID).IncidentID != nil {
			f.t.Fatal("attached a muted check")
		}
	})
}

type failedProjection struct{ err error }

func (p failedProjection) Recompute(context.Context, ...string) error { return p.err }

func TestRestartAfterOpenBeforeProjection(t *testing.T) {
	each(t, func(f *fixture) {
		f.fire("web", f.component("Photos"))
		f.clk.Advance(time.Minute)
		failure := errors.New("projection unavailable")
		bad := f.deps
		bad.Projector = failedProjection{failure}
		if _, err := New(bad).Tick(f.ctx); !errors.Is(err, failure) {
			f.t.Fatal(err)
		}
		inc := f.only(domain.IncidentTriggered)
		f.tick(0)
		if got := f.only(domain.IncidentTriggered); got.ID != inc.ID || len(f.calls.calls) != 1 || f.projections != 1 {
			f.t.Fatal(got, f.calls.calls, f.projections)
		}
	})
}
