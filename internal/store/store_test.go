package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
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

func component(t *testing.T, s *store.Store, slug string, deps ...string) domain.Component {
	t.Helper()
	c := domain.Component{Slug: slug, Name: slug, Public: true, DependsOn: deps}
	must(t, s.PutComponent(ctx, &c))
	return c
}

func TestMigrateTwice(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) { must(t, s.Migrate(ctx)) })
}

func TestTxRollsBackAndRunsAfterCommitOnlyOnCommit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ran := 0
		boom := errors.New("boom")
		err := s.Tx(ctx, func(ctx context.Context) error {
			s.AfterCommit(ctx, func() { ran++ })
			return errors.Join(s.PutSetting(ctx, "k", 1, false), boom)
		})
		if !errors.Is(err, boom) || ran != 0 {
			t.Fatalf("err=%v ran=%d", err, ran)
		}
		if v, _, err := s.Setting(ctx, "k"); err != nil || v != nil {
			t.Fatalf("setting survived a rollback: %s %v", v, err)
		}
		must(t, s.Tx(ctx, func(ctx context.Context) error {
			return s.Tx(ctx, func(ctx context.Context) error {
				s.AfterCommit(ctx, func() { ran++ })
				return s.PutSetting(ctx, "k", 1, false)
			})
		}))
		if ran != 1 {
			t.Fatalf("after-commit ran %d times", ran)
		}
	})
}

func TestEventsAreReadInOrderUnderConcurrentWriters(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		const writers, each = 8, 15
		var wg sync.WaitGroup
		for w := range writers {
			wg.Go(func() {
				for i := range each {
					if err := s.AppendEvent(ctx, domain.Event{Type: "t", ObjectID: fmt.Sprintf("%d-%d", w, i)}); err != nil {
						t.Error(err)
					}
				}
			})
		}
		seen, last := 0, int64(0)
		deadline := time.Now().Add(20 * time.Second)
		for seen < writers*each && time.Now().Before(deadline) {
			batch, err := s.EventsAfter(ctx, last, 50)
			must(t, err)
			for _, e := range batch {
				last = e.Seq
				seen++
			}
		}
		wg.Wait()
		if seen != writers*each {
			t.Fatalf("a polling reader saw %d of %d events", seen, writers*each)
		}
	})
}

func TestLeaseHasOneHolder(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		term, held, err := s.AcquireLease(ctx, "leader", "a", 15*time.Second)
		must(t, err)
		if !held || term != 1 {
			t.Fatalf("held=%v term=%d", held, term)
		}
		if _, held, err = s.AcquireLease(ctx, "leader", "b", 15*time.Second); err != nil || held {
			t.Fatalf("b took a live lease: %v", err)
		}
		clk.Advance(10 * time.Second)
		if term, held, _ = s.AcquireLease(ctx, "leader", "a", 15*time.Second); !held || term != 1 {
			t.Fatalf("renewal: held=%v term=%d", held, term)
		}
		clk.Advance(16 * time.Second)
		if term, held, _ = s.AcquireLease(ctx, "leader", "b", 15*time.Second); !held || term != 2 {
			t.Fatalf("takeover: held=%v term=%d", held, term)
		}
		must(t, s.ReleaseLease(ctx, "leader", "b"))
		clk.Advance(time.Millisecond)
		if holder, _ := s.LeaseHolder(ctx, "leader"); holder != "" {
			t.Fatalf("released lease is held by %q", holder)
		}
		if term, held, _ = s.AcquireLease(ctx, "leader", "a", 15*time.Second); !held || term != 3 {
			t.Fatalf("after release: held=%v term=%d", held, term)
		}
	})
}

func TestComponentStatusHistory(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		host := component(t, s, "host")
		c := component(t, s, "photos", host.ID)
		start := clk.Now()
		at := clk.Advance(time.Minute)
		changed, err := s.SetComponentStatus(ctx, c.ID, domain.StatusOutage, at)
		must(t, err)
		if !changed {
			t.Fatal("no change reported")
		}
		if changed, _ = s.SetComponentStatus(ctx, c.ID, domain.StatusOutage, clk.Advance(time.Minute)); changed {
			t.Fatal("the same status reported a change")
		}
		// Editing the definition must not disturb the projected status.
		c.Name = "Photos"
		must(t, s.PutComponent(ctx, &c))
		got, err := s.Component(ctx, c.ID)
		must(t, err)
		if got.Status != domain.StatusOutage || !got.StatusSince.Equal(at) || got.Name != "Photos" || len(got.DependsOn) != 1 || got.DependsOn[0] != host.ID {
			t.Fatalf("%+v", got)
		}
		iv, err := s.StatusIntervals(ctx, start, clk.Now(), c.ID)
		must(t, err)
		if len(iv) != 2 || iv[0].Status != domain.StatusOperational || !iv[0].EndedAt.Equal(at) || iv[1].EndedAt != nil {
			t.Fatalf("%+v", iv)
		}
	})
}

func TestChecksAndRepeatedAlerts(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		src := domain.Source{Kind: domain.SourceKuma, Name: "kuma", Enabled: true}
		must(t, s.CreateSource(ctx, &src, "hash"))
		c := domain.Check{SourceID: src.ID, ExternalKey: "1", Name: "Photos"}
		must(t, s.CreateCheck(ctx, &c))
		first := clk.Advance(time.Minute)
		outage := domain.ImpactDegraded
		c.State, c.StateSince, c.BadSince, c.Summary, c.Labels, c.ReportedImpact = domain.CheckFiring, first, &first, "down", map[string]string{"a": "b"}, outage
		must(t, s.ObserveCheck(ctx, &c))
		got, err := s.CheckByKey(ctx, src.ID, "1")
		must(t, err)
		if !got.StateSince.Equal(first) || !got.BadSince.Equal(first) || got.Summary != "down" || got.Labels["a"] != "b" || got.EffectiveImpact() != outage || got.Impact != nil {
			t.Fatalf("%+v", got)
		}
		a := domain.Alert{SourceID: src.ID, CheckID: c.ID, IdempotencyKey: "k", State: domain.CheckFiring, Title: "t", OccurredAt: first}
		if ok, err := s.InsertAlert(ctx, &a); err != nil || !ok {
			t.Fatalf("%v %v", ok, err)
		}
		b := a
		b.ID = ""
		if ok, err := s.InsertAlert(ctx, &b); err != nil || ok {
			t.Fatalf("a repeated alert was stored: %v", err)
		}
		if last, err := s.LatestAlert(ctx, c.ID); err != nil || last.IdempotencyKey != "k" {
			t.Fatalf("%+v %v", last, err)
		}
		one, two := domain.Incident{Title: "1", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor}, domain.Incident{Title: "2", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor}
		must(t, s.CreateIncident(ctx, &one))
		must(t, s.CreateIncident(ctx, &two))
		must(t, s.LinkCheck(ctx, c.ID, one.ID))
		must(t, s.LinkCheck(ctx, c.ID, one.ID))
		must(t, s.JoinIncidentCheck(ctx, one.ID, c.ID))
		if err := s.LinkCheck(ctx, c.ID, two.ID); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("a second incident took an attached check: %v", err)
		}
		must(t, s.UnlinkChecks(ctx, one.ID))
		links, err := s.IncidentChecks(ctx, one.ID)
		must(t, err)
		if links[0].ClearedAt == nil {
			t.Fatal("resolving must clear the check")
		}
		rejoined := clk.Advance(time.Minute)
		must(t, s.LinkCheck(ctx, c.ID, two.ID))
		must(t, s.JoinIncidentCheck(ctx, one.ID, c.ID))
		if links, _ = s.IncidentChecks(ctx, one.ID); links[0].ClearedAt != nil || !links[0].JoinedAt.Equal(rejoined) {
			t.Fatalf("%+v", links[0])
		}
	})
}

func TestIncidentNumbersAndVersions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := component(t, s, "photos")
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				v := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor,
					Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage, AddedAt: clk.Now()}}}
				if err := s.CreateIncident(ctx, &v); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		list, err := s.Incidents(ctx, store.IncidentFilter{Open: true, ComponentID: c.ID})
		must(t, err)
		if len(list) != 10 || list[0].Number != 10 || list[9].Number != 1 || len(list[0].Components) != 1 {
			t.Fatalf("%d incidents, first %+v", len(list), list[0])
		}
		a, b := list[0], list[0]
		a.Title = "a"
		must(t, s.UpdateIncident(ctx, &a))
		b.Title = "b"
		if err := s.UpdateIncident(ctx, &b); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("a stale write got %v", err)
		}
		a.Title = "100% full_disk"
		must(t, s.UpdateIncident(ctx, &a))
		for search, want := range map[string]int{"100%": 1, "FULL_DISK": 1, "1%f": 0} {
			got, err := s.Incidents(ctx, store.IncidentFilter{Search: search})
			must(t, err)
			if len(got) != want {
				t.Errorf("search %q found %d, want %d", search, len(got), want)
			}
		}
	})
}

func TestTimelineKeepsOrder(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		v := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor}
		must(t, s.CreateIncident(ctx, &v))
		for _, title := range []string{"one", "two", "three"} {
			must(t, s.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: v.ID, Kind: domain.TimelineNote, Actor: domain.System, Title: title, Data: json.RawMessage(`{"n":1}`)}))
		}
		all, err := s.Timeline(ctx, v.ID, 0, 10)
		must(t, err)
		rest, err := s.Timeline(ctx, v.ID, all[0].Seq, 10)
		must(t, err)
		if len(all) != 3 || len(rest) != 2 || rest[0].Title != "two" {
			t.Fatalf("%v %v", all, rest)
		}
	})
}

func TestForeignKeysAndUniqueBecomeDomainErrors(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		component(t, s, "photos")
		dup := domain.Component{Slug: "photos", Name: "Again"}
		if err := s.PutComponent(ctx, &dup); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("duplicate slug: %v", err)
		}
		orphan := domain.Component{Slug: "x", Name: "x", DependsOn: []string{"cmp_missing"}}
		if err := s.PutComponent(ctx, &orphan); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("missing dependency: %v", err)
		}
		if _, err := s.Component(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("missing component: %v", err)
		}
	})
}

func TestMaintenanceRoundTrip(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		c := component(t, s, "photos")
		m := domain.Maintenance{Title: "Upgrade", Status: domain.MaintenanceScheduled, Public: true, ComponentIDs: []string{c.ID}, StartsAt: clk.Now().Add(time.Hour), EndsAt: clk.Now().Add(2 * time.Hour)}
		must(t, s.PutMaintenance(ctx, &m))
		got, err := s.Maintenances(ctx, 10, domain.MaintenanceScheduled, domain.MaintenanceActive)
		must(t, err)
		if len(got) != 1 || len(got[0].ComponentIDs) != 1 || !got[0].StartsAt.Equal(m.StartsAt) {
			t.Fatalf("%+v", got)
		}
		must(t, s.MoveMaintenance(ctx, m.ID, domain.MaintenanceScheduled, domain.MaintenanceActive, clk.Now()))
		if err := s.MoveMaintenance(ctx, m.ID, domain.MaintenanceScheduled, domain.MaintenanceCancelled, clk.Now()); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("a stale move got %v", err)
		}
		m.Title = "Bigger upgrade"
		must(t, s.PutMaintenance(ctx, &m)) // m still says scheduled
		if again, err := s.Maintenance(ctx, m.ID); err != nil || again.Status != domain.MaintenanceActive || again.StartedAt == nil || again.Title != m.Title {
			t.Fatalf("editing undid the start: %+v %v", again, err)
		}
	})
}

func TestCursorsAndEnsuredSecrets(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		if _, ok, err := s.Cursor(ctx, "x"); ok || err != nil {
			t.Fatal(ok, err)
		}
		must(t, s.FailCursor(ctx, "x", "offline"))
		if c, ok, _ := s.Cursor(ctx, "x"); !ok || c.Seq != -1 || c.LastError != "offline" {
			t.Fatalf("%+v", c)
		}
		must(t, s.AdvanceCursor(ctx, "x", 7))
		must(t, s.AdvanceCursor(ctx, "x", 5))
		if c, _, _ := s.Cursor(ctx, "x"); c.Seq != 7 || c.LastError != "" {
			t.Fatalf("%+v", c)
		}
		for _, v := range []string{"first", "second"} {
			if got, err := s.EnsureSealedSecret(ctx, "k", v); err != nil || got != "first" {
				t.Fatalf("%q %v", got, err)
			}
		}
	})
}

func TestUserHours(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		u := domain.User{Email: "Ada@Example.com", Name: "Ada", Role: domain.RoleAdmin, Timezone: "Europe/London", Hours: []domain.HoursWindow{{Days: []int{1, 2}, Start: "09:00", End: "17:00"}}}
		must(t, s.PutUser(ctx, &u))
		got, err := s.UserByEmail(ctx, "ada@example.COM")
		must(t, err)
		if got.ID != u.ID || len(got.Hours) != 1 || got.Hours[0].Days[1] != 2 {
			t.Fatalf("%+v", got)
		}
	})
}
