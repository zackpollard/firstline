package incident

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestMaintenanceReconciliation(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		m := NewMaintenance(f.d)
		if m.Name() != "maintenance" || !slices.Contains(m.Wakes(), core.EventMaintenance) {
			t.Fatal(m.Wakes())
		}
		host := f.component(t, "Host", false)
		app := f.component(t, "App", false, host.ID)
		p := f.component(t, "Photos", true, app.ID)
		mail := f.component(t, "Mail", true)
		w, err := m.Schedule(ctx, user, domain.Maintenance{Title: "Upgrade", Public: true, StartsAt: clk.Now().Add(time.Hour), EndsAt: clk.Now().Add(2 * time.Hour), ComponentIDs: []string{host.ID}})
		require(t, err)
		if w.Status != domain.MaintenanceScheduled || w.CreatedBy != user.ID || w.StartedAt != nil {
			t.Fatal(w)
		}
		tick := func(want time.Time) {
			t.Helper()
			next, err := NewMaintenance(f.d).Tick(ctx)
			require(t, err)
			if !next.Equal(want) {
				t.Fatalf("next %v want %v", next, want)
			}
		}
		updates := func(n int) []domain.Update {
			t.Helper()
			u, err := db.MaintenanceUpdates(ctx, w.ID)
			require(t, err)
			if len(u) != n {
				t.Fatalf("want %d updates, got %+v", n, u)
			}
			return u
		}
		tick(w.StartsAt)
		updates(0)
		f.status(t, p.ID, domain.StatusOperational)
		clk.Set(w.StartsAt)
		tick(w.EndsAt)
		tick(w.EndsAt)
		f.status(t, host.ID, domain.StatusMaintenance)
		f.status(t, p.ID, domain.StatusMaintenance)
		f.status(t, mail.ID, domain.StatusOperational)
		if u := updates(1)[0]; u.Status != "active" || u.Actor != domain.System {
			t.Fatal(u)
		}
		current, err := db.Maintenance(ctx, w.ID)
		require(t, err)
		if current.StartedAt == nil || !current.StartedAt.Equal(clk.Now()) {
			t.Fatal(current)
		}
		for _, mutate := range []func(*domain.Maintenance){
			func(v *domain.Maintenance) { v.StartsAt = v.StartsAt.Add(time.Minute) },
			func(v *domain.Maintenance) { v.Public = false },
			func(v *domain.Maintenance) { v.ComponentIDs = []string{app.ID} },
		} {
			bad := current
			mutate(&bad)
			if _, err := m.Edit(ctx, user, bad); !errors.Is(err, domain.ErrConflict) {
				t.Fatal(err)
			}
		}
		current.EndsAt = current.EndsAt.Add(time.Hour)
		current.Title = "Upgrade extended"
		edited, err := m.Edit(ctx, user, current)
		require(t, err)
		if edited.Status != domain.MaintenanceActive || edited.Title != current.Title || edited.StartedAt == nil {
			t.Fatal(edited)
		}
		clk.Set(w.EndsAt)
		tick(edited.EndsAt)
		f.status(t, p.ID, domain.StatusMaintenance)
		_, err = m.PostUpdate(ctx, agent, w.ID, "Host is offline")
		invalid(t, err)
		u, err := m.PostUpdate(ctx, user, w.ID, "More time needed.")
		require(t, err)
		_, err = f.EditUpdate(ctx, token, u.ID, "Host is offline")
		invalid(t, err)
		u, err = f.EditUpdate(ctx, user, u.ID, "We need another hour.")
		require(t, err)
		if u.EditedAt == nil || u.Body != "We need another hour." {
			t.Fatal(u)
		}
		clk.Set(edited.EndsAt)
		tick(time.Time{})
		tick(time.Time{})
		if updates(3)[0].Status != "completed" {
			t.Fatal("no completion update")
		}
		f.status(t, p.ID, domain.StatusOperational)
		current, err = db.Maintenance(ctx, w.ID)
		require(t, err)
		if current.Status != domain.MaintenanceCompleted || current.CompletedAt == nil || !current.CompletedAt.Equal(clk.Now()) {
			t.Fatal(current)
		}
		if _, err := m.Edit(ctx, user, current); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		if _, err := m.Complete(ctx, user, w.ID); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
	})
}

func TestMaintenanceActions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		ctx := f.ctx
		m := NewMaintenance(f.d)
		p := f.component(t, "Photos", true)
		in := domain.Maintenance{Title: "Upgrade", StartsAt: clk.Now().Add(time.Hour), EndsAt: clk.Now().Add(2 * time.Hour), ComponentIDs: []string{p.ID}}
		for _, mutate := range []func(*domain.Maintenance){
			func(v *domain.Maintenance) { v.Title = " " },
			func(v *domain.Maintenance) { v.ComponentIDs = nil },
			func(v *domain.Maintenance) { v.ComponentIDs = []string{p.ID, p.ID} },
			func(v *domain.Maintenance) { v.StartsAt = v.EndsAt },
			func(v *domain.Maintenance) { v.StartsAt = time.Time{} },
			func(v *domain.Maintenance) { v.StartsAt = clk.Now().Add(-time.Hour); v.EndsAt = clk.Now() },
		} {
			bad := in
			mutate(&bad)
			_, err := m.Schedule(ctx, user, bad)
			invalid(t, err)
		}
		bad := in
		bad.ComponentIDs = []string{"missing"}
		if _, err := m.Schedule(ctx, user, bad); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		bad = in
		bad.Title, bad.Public = "Upgrade 10.0.0.1", true
		_, err := m.Schedule(ctx, token, bad)
		invalid(t, err)
		w, err := m.Schedule(ctx, user, in)
		require(t, err)
		if _, err = m.Complete(ctx, user, w.ID); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		w, err = m.Cancel(ctx, user, w.ID)
		require(t, err)
		if w.Status != domain.MaintenanceCancelled || w.CompletedAt == nil {
			t.Fatal(w)
		}
		if _, err = m.StartNow(ctx, user, w.ID, nil); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		w, err = m.Schedule(ctx, user, in)
		require(t, err)
		w, err = m.StartNow(ctx, user, w.ID, nil)
		require(t, err)
		if w.Status != domain.MaintenanceActive || !w.StartedAt.Equal(clk.Now()) {
			t.Fatal(w)
		}
		f.status(t, p.ID, domain.StatusMaintenance)
		if _, err = m.PostUpdate(ctx, user, w.ID, "Update"); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		w, err = m.Complete(ctx, user, w.ID)
		require(t, err)
		if w.Status != domain.MaintenanceCompleted {
			t.Fatal(w)
		}
		u, err := db.MaintenanceUpdates(ctx, w.ID)
		require(t, err)
		if len(u) != 0 {
			t.Fatal(u)
		}
		in.StartsAt = clk.Now().Add(-time.Minute)
		w, err = m.Schedule(ctx, user, in)
		require(t, err)
		if w.Status != domain.MaintenanceActive || !w.StartedAt.Equal(clk.Now()) {
			t.Fatal(w)
		}
	})
}

func TestMaintenanceStartedEarlyCanEndEarly(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		m := NewMaintenance(f.d)
		p := f.component(t, "Photos", true)
		w, err := m.Schedule(f.ctx, user, domain.Maintenance{Title: "Upgrade", ComponentIDs: []string{p.ID}, StartsAt: clk.Now().Add(time.Hour), EndsAt: clk.Now().Add(2 * time.Hour)})
		require(t, err)
		_, err = m.StartNow(f.ctx, user, w.ID, nil)
		require(t, err)
		started, err := db.Maintenance(f.ctx, w.ID)
		require(t, err)
		if !started.StartsAt.Equal(clk.Now()) || !started.EndsAt.Equal(clk.Now().Add(time.Hour)) || started.Status != domain.MaintenanceActive {
			t.Fatal(started)
		}
		started.EndsAt = clk.Now().Add(30 * time.Minute)
		_, err = m.Edit(f.ctx, user, started)
		require(t, err)
		clk.Advance(30 * time.Minute)
		_, err = m.Tick(f.ctx)
		require(t, err)
		f.status(t, p.ID, domain.StatusOperational)
	})
}

type failedProjection struct{}

func (failedProjection) Recompute(context.Context, ...string) error {
	return errors.New("projection failed")
}

func TestMaintenanceMissedWindowAndRollback(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		w, err := NewMaintenance(f.d).Schedule(f.ctx, user, domain.Maintenance{Title: "Upgrade", Public: true, ComponentIDs: []string{p.ID}, StartsAt: clk.Now().Add(time.Minute), EndsAt: clk.Now().Add(time.Hour)})
		require(t, err)
		clk.Advance(2 * time.Hour)
		broken := f.d
		broken.Projector = failedProjection{}
		if _, err := NewMaintenance(broken).Tick(f.ctx); err == nil {
			t.Fatal("expected projection failure")
		}
		saved, err := db.Maintenance(f.ctx, w.ID)
		require(t, err)
		if saved.Status != domain.MaintenanceScheduled {
			t.Fatal(saved)
		}
		for range 2 {
			next, err := NewMaintenance(f.d).Tick(f.ctx)
			require(t, err)
			if !next.IsZero() {
				t.Fatal(next)
			}
		}
		u, err := db.MaintenanceUpdates(f.ctx, w.ID)
		require(t, err)
		if len(u) != 2 || u[0].Status != "completed" || u[1].Status != "active" {
			t.Fatal(u)
		}
		f.status(t, p.ID, domain.StatusOperational)
	})
}

func TestConcurrentMaintenanceTicks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		p := f.component(t, "Photos", true)
		w, err := NewMaintenance(f.d).Schedule(f.ctx, user, domain.Maintenance{Title: "Upgrade", Public: true, ComponentIDs: []string{p.ID}, StartsAt: clk.Now().Add(time.Minute), EndsAt: clk.Now().Add(time.Hour)})
		require(t, err)
		for index, at := range []time.Time{w.StartsAt, w.EndsAt} {
			clk.Set(at)
			done := make(chan error, 2)
			for range 2 {
				go func() { _, err := NewMaintenance(f.d).Tick(f.ctx); done <- err }()
			}
			require(t, <-done)
			require(t, <-done)
			updates, err := db.MaintenanceUpdates(f.ctx, w.ID)
			require(t, err)
			if len(updates) != index+1 {
				t.Fatal(updates)
			}
		}
	})
}

func TestManualStartSurvivesRestart(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		f := setup(t, db, clk)
		component := f.component(t, "Photos", true)
		for _, custom := range []bool{false, true} {
			now := clk.Now()
			start := now.Add(24 * time.Hour)
			m := NewMaintenance(f.d)
			w, err := m.Schedule(f.ctx, user, domain.Maintenance{
				Title: "Upgrade", Public: true, ComponentIDs: []string{component.ID},
				StartsAt: start, EndsAt: start.Add(2 * time.Hour),
			})
			require(t, err)
			want := now.Add(2 * time.Hour)
			var end *time.Time
			if custom {
				want = now.Add(30 * time.Minute)
				end = &want
			}
			_, err = m.StartNow(f.ctx, user, w.ID, end)
			require(t, err)
			next, err := NewMaintenance(f.d).Tick(f.ctx)
			require(t, err)
			if !next.Equal(want) {
				t.Fatalf("next %v, want %v", next, want)
			}
			clk.Set(want)
			for range 2 {
				_, err = NewMaintenance(f.d).Tick(f.ctx)
				require(t, err)
			}
			f.status(t, component.ID, domain.StatusOperational)
			updates, err := db.MaintenanceUpdates(f.ctx, w.ID)
			require(t, err)
			if len(updates) != 2 || updates[0].Status != "completed" || updates[1].Status != "active" {
				t.Fatal(updates)
			}
		}
	})
}
