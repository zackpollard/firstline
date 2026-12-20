package status

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.UptimeService = (*Service)(nil)

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func service(db *store.Store, clk *clock.Fake) *Service {
	return New(Deps{Store: db, Publisher: bus.New(db, slog.Default()), Clock: clk, Settings: vault.New(db, nil, nil)})
}

func component(t *testing.T, db *store.Store, name string, up ...string) domain.Component {
	t.Helper()
	c := domain.Component{Name: name, Slug: name, DependsOn: up}
	require(t, db.PutComponent(t.Context(), &c))
	return c
}

func expect(t *testing.T, db *store.Store, id string, status domain.ComponentStatus) {
	t.Helper()
	c, err := db.Component(t.Context(), id)
	require(t, err)
	if c.Status != status {
		t.Fatalf("%s is %s, want %s", c.Name, c.Status, status)
	}
}

func TestDueChecks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		if s.Name() != "status" {
			t.Fatal(s.Name())
		}
		for _, e := range []string{core.EventCheckChanged, core.EventIncidentOpened, core.EventIncidentUpdated, core.EventIncidentResolved, core.EventIncidentReopened, core.EventMaintenance, core.EventComponentsChanged, core.EventSettingsChanged} {
			if !slices.Contains(s.Wakes(), e) {
				t.Error(e)
			}
		}
		p := component(t, db, "photos")
		a := component(t, db, "accounts")
		src := domain.Source{Name: "Webhook", Kind: domain.SourceWebhook}
		require(t, db.CreateSource(ctx, &src, "hash"))
		require(t, db.PutSetting(ctx, "correlation", map[string]int{"graceSeconds": 90}, false))
		window := domain.Maintenance{Status: domain.MaintenanceScheduled, StartsAt: clk.Now().Add(2 * time.Minute), EndsAt: clk.Now().Add(3 * time.Minute), ComponentIDs: []string{p.ID}}
		require(t, db.PutMaintenance(ctx, &window))
		inc := domain.Incident{Status: domain.IncidentResolved, ResolvedAt: new(clk.Now())}
		require(t, db.CreateIncident(ctx, &inc))
		for _, v := range []domain.Check{
			{Name: "slow", Impact: new(domain.ImpactDegraded), ReportedImpact: domain.ImpactOutage, GraceSeconds: new(int64(10))},
			{Name: "down", ReportedImpact: domain.ImpactOutage},
			{Name: "muted", Muted: true, GraceSeconds: new(int64(0))},
			{Name: "none", ReportedImpact: domain.ImpactNone, GraceSeconds: new(int64(0))},
			{Name: "suppressed", SuppressedBy: &window.ID, GraceSeconds: new(int64(0))},
			{Name: "recent", LastIncidentID: &inc.ID, ComponentID: &a.ID},
		} {
			v.State, v.SourceID, v.ExternalKey = domain.CheckFiring, src.ID, v.Name
			if v.ComponentID == nil {
				v.ComponentID = &p.ID
			}
			require(t, db.CreateCheck(ctx, &v))
		}
		tick := func(at time.Time, want domain.ComponentStatus, next time.Time) {
			t.Helper()
			clk.Set(at)
			got, err := service(db, clk).Tick(ctx)
			require(t, err)
			if !got.Equal(next) {
				t.Fatalf("next %v want %v", got, next)
			}
			expect(t, db, p.ID, want)
		}
		require(t, s.Recompute(ctx, p.ID))
		expect(t, db, a.ID, domain.StatusOperational)
		start := clk.Now()
		tick(start, domain.StatusOperational, start.Add(10*time.Second))
		expect(t, db, a.ID, domain.StatusOutage)
		tick(start.Add(10*time.Second), domain.StatusDegraded, start.Add(90*time.Second))
		tick(start.Add(90*time.Second), domain.StatusOutage, window.StartsAt)
		tick(start.Add(90*time.Second), domain.StatusOutage, window.StartsAt)
		events, err := db.EventsAfter(ctx, 0, 100)
		require(t, err)
		if len(events) != 3 {
			t.Fatal(events)
		}
		for i, e := range events {
			var data map[string]domain.ComponentStatus
			require(t, json.Unmarshal(e.Data, &data))
			if e.Type != core.EventComponentStatus || e.IncidentID != "" || len(data) != 2 {
				t.Fatal(e)
			}
			if i == 2 && (e.ObjectID != p.ID || data["from"] != domain.StatusDegraded || data["to"] != domain.StatusOutage) {
				t.Fatal(e, data)
			}
		}
		spans, err := db.StatusIntervals(ctx, start, clk.Now().Add(time.Minute), p.ID)
		require(t, err)
		if len(spans) != 3 || !spans[0].EndedAt.Equal(spans[1].StartedAt) || !spans[1].EndedAt.Equal(spans[2].StartedAt) || spans[2].EndedAt != nil {
			t.Fatal(spans)
		}
	})
}

func TestStatusPrecedence(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		host := component(t, db, "host")
		app := component(t, db, "app", host.ID)
		p := component(t, db, "photos", app.ID)
		mail := component(t, db, "mail")
		inc := domain.Incident{Status: domain.IncidentInvestigating, Components: []domain.IncidentComponent{
			{ComponentID: p.ID, Impact: domain.ImpactNone, ManualImpact: new(domain.ImpactOutage), AddedAt: clk.Now()},
			{ComponentID: mail.ID, Impact: domain.ImpactOutage, AddedAt: clk.Now()},
		}}
		require(t, db.CreateIncident(ctx, &inc))
		require(t, s.Recompute(ctx))
		expect(t, db, p.ID, domain.StatusOutage)
		expect(t, db, mail.ID, domain.StatusOperational)
		expect(t, db, host.ID, domain.StatusOperational)
		w := domain.Maintenance{Status: domain.MaintenanceActive, StartsAt: clk.Now(), EndsAt: clk.Now().Add(time.Minute), ComponentIDs: []string{host.ID}}
		require(t, db.PutMaintenance(ctx, &w))
		next, err := s.Tick(ctx)
		require(t, err)
		if !next.Equal(w.EndsAt) {
			t.Fatal(next)
		}
		expect(t, db, p.ID, domain.StatusMaintenance)
		expect(t, db, mail.ID, domain.StatusOperational)
		p.OverrideStatus = new(domain.StatusOperational)
		require(t, db.PutComponent(ctx, &p))
		require(t, s.Recompute(ctx, p.ID))
		expect(t, db, p.ID, domain.StatusOperational)
		p.OverrideStatus = nil
		require(t, db.PutComponent(ctx, &p))
		clk.Advance(time.Minute)
		require(t, s.Recompute(ctx))
		expect(t, db, p.ID, domain.StatusOutage)
		inc.Components[0].RecoveredAt = new(clk.Now())
		require(t, db.UpdateIncident(ctx, &inc))
		require(t, s.Recompute(ctx))
		expect(t, db, p.ID, domain.StatusOperational)
		inc.Components[0].RecoveredAt = nil
		inc.Status = domain.IncidentResolved
		require(t, db.UpdateIncident(ctx, &inc))
		require(t, s.Recompute(ctx))
		expect(t, db, p.ID, domain.StatusOperational)
	})
}

type failedPublisher struct{}

func (failedPublisher) Publish(context.Context, string, string, string, any) error {
	return errors.New("outbox failed")
}

func TestStatusRollback(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		p := component(t, db, "photos")
		clk.Advance(time.Second)
		p.OverrideStatus = new(domain.StatusOutage)
		require(t, db.PutComponent(ctx, &p))
		s := service(db, clk)
		s.d.Publisher = failedPublisher{}
		if err := s.Recompute(ctx); err == nil {
			t.Fatal("outbox error lost")
		}
		expect(t, db, p.ID, domain.StatusOperational)
		spans, err := db.StatusIntervals(ctx, p.CreatedAt, clk.Now().Add(time.Hour), p.ID)
		require(t, err)
		if len(spans) != 1 || spans[0].EndedAt != nil {
			t.Fatal(spans)
		}
		for range 2 {
			_, err := service(db, clk).Tick(ctx)
			require(t, err)
		}
		seq, err := db.LastEventSeq(ctx)
		require(t, err)
		if seq != 1 {
			t.Fatal(seq)
		}
		expect(t, db, p.ID, domain.StatusOutage)
	})
}
