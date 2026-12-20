package store_test

import (
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestPublicIncidentIndex(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		for _, public := range []bool{true, false, true} {
			v := domain.Incident{Title: "x", Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor, Public: public}
			must(t, s.CreateIncident(ctx, &v))
			clk.Advance(time.Hour)
		}
		got, err := s.PublicIncidentIndex(ctx)
		must(t, err)
		if len(got) != 2 || got[0].Number != 3 || got[1].Number != 1 {
			t.Fatalf("want 3 then 1, got %v", got)
		}
		if !got[0].OpenedAt.Equal(storetest.Start.Add(2 * time.Hour)) {
			t.Fatal(got[0].OpenedAt)
		}
	})
}

func TestLatestPublicIncidents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		open := func(title string, public bool) domain.Incident {
			clk.Advance(time.Minute)
			v := domain.Incident{Title: title, Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor, Public: public}
			must(t, s.CreateIncident(ctx, &v))
			return v
		}
		updated, resolved, reopened := open("updated", true), open("resolved", true), open("reopened", true)
		open("quiet", true)
		hidden := open("hidden", false)

		clk.Advance(time.Minute)
		must(t, s.InsertUpdate(ctx, &domain.Update{IncidentID: &hidden.ID, Status: "investigating", Body: "x"}))
		must(t, s.InsertUpdate(ctx, &domain.Update{IncidentID: &updated.ID, Status: "investigating", Body: "x"}))
		now := clk.Advance(time.Minute)
		resolved.Status, resolved.ResolvedAt = domain.IncidentResolved, &now
		must(t, s.UpdateIncident(ctx, &resolved))
		reopened.ActiveSince = clk.Advance(time.Minute)
		must(t, s.UpdateIncident(ctx, &reopened))

		got, err := s.LatestPublicIncidents(ctx, 3)
		must(t, err)
		var titles []string
		for _, v := range got {
			titles = append(titles, v.Title)
		}
		if want := []string{"reopened", "resolved", "updated"}; !slices.Equal(titles, want) {
			t.Fatalf("got %v, want %v", titles, want)
		}
	})
}

func TestPublicMaintenances(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		photos := domain.Component{Slug: "photos", Name: "Photos", Public: true}
		must(t, s.PutComponent(ctx, &photos))
		put := func(title string, status domain.MaintenanceStatus, public bool, startsIn time.Duration) {
			m := domain.Maintenance{
				Title: title, Status: status, Public: public, ComponentIDs: []string{photos.ID},
				StartsAt: clk.Now().Add(startsIn), EndsAt: clk.Now().Add(startsIn + time.Hour),
			}
			must(t, s.PutMaintenance(ctx, &m))
		}
		put("later", domain.MaintenanceScheduled, true, 2*time.Hour)
		put("sooner", domain.MaintenanceScheduled, true, time.Hour)
		put("internal", domain.MaintenanceScheduled, false, time.Hour)
		put("done", domain.MaintenanceCompleted, true, -time.Hour)

		titles := func(statuses ...domain.MaintenanceStatus) (names []string) {
			found, err := s.PublicMaintenances(ctx, statuses...)
			must(t, err)
			for _, m := range found {
				if len(m.ComponentIDs) != 1 || m.ComponentIDs[0] != photos.ID {
					t.Fatalf("%s has components %v", m.Title, m.ComponentIDs)
				}
				names = append(names, m.Title)
			}
			return names
		}
		if got := titles(domain.MaintenanceScheduled, domain.MaintenanceActive); len(got) != 2 || got[0] != "sooner" || got[1] != "later" {
			t.Fatal(got)
		}
		if got := titles(); len(got) != 3 || got[0] != "done" {
			t.Fatal(got)
		}
	})
}
