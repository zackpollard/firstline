package incident

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestIncidentDaysAcrossRecoveryAndReopen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		p := f.component(t, "Photos", true)
		i, err := f.Open(ctx, user, core.OpenIncident{Title: "Disk failure", Announce: true, Components: []domain.IncidentComponent{{ComponentID: p.ID, Manual: true, Impact: domain.ImpactDegraded}}})
		require(t, err)
		f.updates(t, i.ID, 1)
		impact := func(to domain.Impact) {
			t.Helper()
			var err error
			i, err = f.SetComponentImpact(ctx, user, i.ID, p.ID, to)
			require(t, err)
			if i.SeverityLocked {
				t.Fatal("an automatic increase locked the severity")
			}
		}
		clk.Advance(time.Hour)
		impact(domain.ImpactNone)
		clk.Advance(48 * time.Hour)
		impact(domain.ImpactOutage)
		clk.Advance(time.Hour)
		impact(domain.ImpactNone)
		clk.Advance(time.Hour)
		impact(domain.ImpactDegraded)
		clk.Advance(time.Hour)
		i, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: domain.IncidentResolved})
		require(t, err)
		clk.Advance(48 * time.Hour)
		i, err = f.Reopen(ctx, user, i.ID, "The disk failed again")
		require(t, err)
		f.updates(t, i.ID, 2)
		clk.Advance(time.Hour)
		rows, err := f.d.Projector.(*status.Service).Uptime(ctx, 5, p.ID)
		require(t, err)
		for n, day := range rows[0].Days {
			var want []int64
			if n%2 == 0 {
				want = []int64{i.Number}
			}
			if !slices.Equal(day.IncidentNumber, want) {
				t.Errorf("day %d has incidents %v, want %v", n, day.IncidentNumber, want)
			}
		}
	})
}

func TestOpenStatesAndIdempotence(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		i := f.automatic(t)
		for _, to := range []domain.IncidentStatus{domain.IncidentIdentified, domain.IncidentInvestigating, domain.IncidentTriggered, domain.IncidentMonitoring} {
			var err error
			i, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: to, Reason: "New information"})
			require(t, err)
			if i.Status != to {
				t.Fatal(i)
			}
			again, err := f.SetStatus(ctx, user, i.ID, core.StatusChange{To: to, Reason: "New information"})
			require(t, err)
			if again.Version != i.Version {
				t.Fatal(again)
			}
		}
		i, err := f.ClearChecks(ctx, i.ID, nil)
		require(t, err)
		if i.StableSince == nil || i.Status != domain.IncidentMonitoring {
			t.Fatal(i)
		}
		i, err = f.SetStatus(ctx, domain.System, i.ID, core.StatusChange{To: domain.IncidentResolved, IfVersion: i.Version})
		require(t, err)
		clk.Advance(time.Hour)
		i, err = f.Reopen(ctx, user, i.ID, "Another problem")
		require(t, err)
		if i.StableSince != nil || i.ResolvedAt != nil {
			t.Fatal(i)
		}
		f.updates(t, i.ID, 0)
		_, err = f.Edit(ctx, user, i.ID, core.IncidentEdit{Severity: new(domain.Severity("high"))})
		invalid(t, err)
		_, err = f.SetOwner(ctx, user, i.ID, domain.OwnerUser, "")
		invalid(t, err)
		_, err = f.SetStatus(ctx, user, i.ID, core.StatusChange{To: "finished"})
		invalid(t, err)
		_, err = f.SetComponentImpact(ctx, user, i.ID, "missing", domain.Impact("broken"))
		invalid(t, err)
		if _, err := f.SetComponentImpact(ctx, user, i.ID, "missing", domain.ImpactOutage); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := f.Note(ctx, user, i.ID, core.TimelineNote{Title: "Bad data", Data: map[string]any{"unencodable": make(chan int)}}); err == nil {
			t.Fatal("invalid note accepted")
		}
		got, err := db.Incident(ctx, i.ID)
		require(t, err)
		if got.Version != i.Version {
			t.Fatal(got)
		}
	})
}

func TestCheckCountingAndDeletedChecks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		a := f.firing(t, "A", &p.ID, domain.ImpactOutage)
		b := f.firing(t, "B", &p.ID, domain.ImpactNone)
		c := f.firing(t, "C", &p.ID, domain.ImpactOutage)
		c.Muted = true
		require(t, db.ConfigureCheck(f.ctx, &c))
		f.observe(t, &a, domain.CheckOK)
		unmapped := f.firing(t, "Unmapped", nil, domain.ImpactOutage)
		i := f.automatic(t, unmapped)
		again, err := f.AttachChecks(f.ctx, i.ID, []domain.Check{a, b, c}, "")
		require(t, err)
		if again.Version != i.Version || again.Public || len(again.Components) > 0 {
			t.Fatal(again)
		}
		require(t, db.DeleteCheck(f.ctx, unmapped.ID))
		i, err = f.ClearChecks(f.ctx, i.ID, nil)
		require(t, err)
		if i.StableSince == nil || i.Status != domain.IncidentMonitoring {
			t.Fatal(i)
		}
	})
}

func TestConcurrentAttachments(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		check := f.firing(t, "Web", &p.ID, domain.ImpactOutage)
		i := f.automatic(t)
		done := make(chan error, 2)
		for range 2 {
			go func() { _, err := New(f.d).AttachChecks(f.ctx, i.ID, []domain.Check{check}, ""); done <- err }()
		}
		require(t, <-done)
		require(t, <-done)
		current, err := db.Incident(f.ctx, i.ID)
		require(t, err)
		if current.Version != i.Version+1 || len(current.Components) != 1 || !current.Public {
			t.Fatal(current)
		}
		f.updates(t, i.ID, 1)
		entries, err := db.Timeline(f.ctx, i.ID, 0, 100)
		require(t, err)
		alerts := 0
		for _, e := range entries {
			if e.Kind == domain.TimelineAlert {
				alerts++
			}
		}
		if alerts != 1 {
			t.Fatal(entries)
		}
	})
}
