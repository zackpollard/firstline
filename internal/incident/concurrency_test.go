package incident

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Every tool call writes a note, so a busy incident has many writers at once. Nobody
// who didn't ask for a version may be told about a conflict, however many get in first.
func TestBusyIncidentTurnsNobodyAway(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		i := f.automatic(t)
		notes := make(chan error, 10)
		started := 0
		_, err := f.change(f.ctx, user, i.ID, 0, func(_ context.Context, c *change) error {
			started++
			go func() {
				_, err := f.Note(f.ctx, agent, i.ID, core.TimelineNote{Kind: domain.TimelineTool, Title: "Checked disk space"})
				notes <- err
			}()
			time.Sleep(50 * time.Millisecond) // long enough to commit, if nothing holds it back
			c.record(domain.TimelineNote, "One note", "", nil)
			return nil
		})
		require(t, err)
		for range started {
			require(t, <-notes)
		}
		entries, err := db.Timeline(f.ctx, i.ID, 0, 10)
		require(t, err)
		if len(entries) != 2+started {
			t.Fatal(entries)
		}
	})
}

// A check joins while someone resolves. Resolving has to see it, whoever commits first.
func TestResolveSeesCheckThatJustJoined(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		if !db.Replicated() {
			t.Skip("SQLite transactions don't overlap")
		}
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		check := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		i := f.automatic(t)
		resolved := make(chan error, 1)
		require(t, db.Tx(f.ctx, func(ctx context.Context) error {
			if _, err := f.AttachChecks(ctx, i.ID, []domain.Check{check}, ""); err != nil {
				return err
			}
			go func() {
				_, err := f.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved})
				resolved <- err
			}()
			time.Sleep(100 * time.Millisecond) // it now waits for the incident
			return nil
		}))
		if err := <-resolved; !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Web") {
			t.Fatal(err)
		}
	})
}

// The correlator reopens an incident and attaches checks in one transaction, which
// projects twice. Meanwhile the status ticker goes through every component.
func TestProjectingTwiceDoesNotDeadlock(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		if !db.Replicated() {
			t.Skip("SQLite transactions don't overlap")
		}
		f := setup(t, db, clk)
		first := f.component(t, "Mail", true)
		second := f.component(t, "Photos", true)
		web := f.firing(t, "Web", &second.ID, domain.ImpactOutage)
		i := f.automatic(t, web)
		_, err := f.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{web.ID}})
		require(t, err)
		smtp := f.firing(t, "SMTP", &first.ID, domain.ImpactOutage)
		ticked := make(chan error, 1)
		err = db.Tx(f.ctx, func(ctx context.Context) error {
			if _, err := f.Reopen(ctx, domain.System, i.ID, ""); err != nil {
				return err
			}
			go func() { ticked <- f.d.Projector.Recompute(f.ctx) }()
			time.Sleep(100 * time.Millisecond) // it now waits for us
			_, err := f.AttachChecks(ctx, i.ID, []domain.Check{smtp}, "")
			return err
		})
		require(t, err)
		require(t, <-ticked)
		f.status(t, first.ID, domain.StatusOutage)
	})
}

type countingProjector struct{ calls int }

func (c *countingProjector) Recompute(context.Context, ...string) error {
	c.calls++
	return nil
}

// Projection takes turns across the whole installation, so only what can change a
// component's status may ask for it.
func TestOnlyImpactIsProjected(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		web := f.firing(t, "Web", &p.ID, domain.ImpactDegraded)
		i := f.automatic(t, web)
		count := &countingProjector{}
		d := f.d
		d.Projector = count
		s := New(d)
		_, err := s.Note(f.ctx, agent, i.ID, core.TimelineNote{Kind: domain.TimelineTool, Title: "Checked disk space"})
		require(t, err)
		_, err = s.PostUpdate(f.ctx, user, i.ID, "We found the cause.")
		require(t, err)
		_, err = s.SetOwner(f.ctx, user, i.ID, domain.OwnerUser, user.ID)
		require(t, err)
		_, err = s.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: domain.IncidentIdentified})
		require(t, err)
		if count.calls != 0 {
			t.Fatalf("projected %d times for nothing", count.calls)
		}
		_, err = s.SetComponentImpact(f.ctx, user, i.ID, p.ID, domain.ImpactOutage)
		require(t, err)
		_, err = s.SetStatus(f.ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{web.ID}})
		require(t, err)
		_, err = s.Reopen(f.ctx, user, i.ID, "")
		require(t, err)
		if count.calls != 3 {
			t.Fatalf("projected %d times, want 3", count.calls)
		}
	})
}
