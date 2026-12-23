package store_test

import (
	"maps"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func host(t *testing.T, s *store.Store, name string) domain.Runner {
	t.Helper()
	r := domain.Runner{Name: name, PublicKey: "key of " + name}
	must(t, s.CreateRunner(ctx, &r))
	return r
}

func TestTheLastAbsenceOfARunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		r := host(t, s, "attic")
		link := func() domain.RunnerLink {
			t.Helper()
			links, err := s.RunnerLinks(ctx)
			must(t, err)
			return links[r.ID]
		}
		connect := func() {
			t.Helper()
			_, err := s.ConnectRunner(ctx, "rep_1", r)
			must(t, err)
		}
		if v := link(); v.Name != "attic" || !v.Away(clk.Now()) || v.GapFrom != nil {
			t.Errorf("before it was ever here: %+v", v)
		}
		connect()
		if v := link(); v.Away(clk.Now()) || v.GapFrom != nil || v.GapUntil != nil {
			t.Errorf("its first connection ends no absence: %+v", v)
		}
		clk.Advance(59 * time.Second)
		connect()
		if v := link(); v.GapFrom != nil {
			t.Errorf("a short break counts: %+v", v)
		}
		from := clk.Now()
		clk.Advance(time.Hour)
		connect()
		back := clk.Now()
		if v := link(); v.GapFrom == nil || !v.GapFrom.Equal(from) || !v.GapUntil.Equal(back) {
			t.Errorf("%+v", v)
		}
		clk.Advance(10 * time.Second)
		connect()
		if v := link(); !v.GapFrom.Equal(from) || !v.GapUntil.Equal(back) {
			t.Errorf("a short break replaced it: %+v", v)
		}
		must(t, s.RevokeRunner(ctx, r.ID))
		if v := link(); !v.Revoked {
			t.Errorf("%+v", v)
		}
	})
}

// The check for its connection needs a minute to fire. From then on it says why nobody looks.
func TestTheTimeThatARunnerIsAwayIsLeftOut(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		r := host(t, s, "attic")
		m := monitored(t, s, "photos", domain.MonitorHTTP)
		m.RunnerID = &r.ID
		must(t, s.UpdateMonitor(ctx, m))
		connect := func() {
			t.Helper()
			_, err := s.ConnectRunner(ctx, "rep_1", r)
			must(t, err)
		}
		unchecked := func(since *time.Time) {
			t.Helper()
			m.UncheckedSince = since
			if ok, err := s.FinishMonitor(ctx, m, m.NextRunAt); err != nil || !ok {
				t.Fatal(ok, err)
			}
		}
		counts := func(want time.Duration) {
			t.Helper()
			saved, err := s.Monitor(ctx, m.ID)
			must(t, err)
			if got := saved.UncheckedFor(clk.Now()); got != want {
				t.Errorf("counts %s, want %s", got, want)
			}
			for since, listed := range map[time.Duration]int{want: 1, want + time.Second: 0} {
				if list, err := s.UncheckedMonitors(ctx, clk.Now().Add(-since)); err != nil || len(list) != listed {
					t.Errorf("%d are unchecked for %s: %v", len(list), since, err)
				}
			}
		}
		unchecked(new(clk.Now()))
		clk.Advance(time.Hour)
		connect() // for the first time
		counts(0)
		clk.Advance(2 * time.Minute)
		connect() // which it was missed for from the first minute on
		counts(time.Minute)
		connect()
		counts(time.Minute)
		clk.Advance(59 * time.Second)
		connect()
		clk.Advance(time.Hour)
		connect()
		counts(2*time.Minute + 59*time.Second)
		must(t, s.UpdateMonitor(ctx, m)) // still from the same runner
		counts(2*time.Minute + 59*time.Second)

		unchecked(nil) // somebody looked
		clk.Advance(time.Hour)
		unchecked(new(clk.Now())) // and only noticed now that it's away
		clk.Advance(time.Hour)
		connect()
		counts(0)
		m.Enabled = false
		must(t, s.UpdateMonitor(ctx, m))
		m.Enabled = true
		must(t, s.UpdateMonitor(ctx, m))
		unchecked(new(clk.Now()))
		counts(0)
	})
}

func TestTheRunnerThatAMonitorNeeds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		r, other := host(t, s, "attic"), host(t, s, "cellar")
		c := domain.Component{Slug: "photos", Name: "Photos", RunnerID: &r.ID}
		must(t, s.PutComponent(ctx, &c))
		add := func(name string, kind domain.MonitorKind, runnerID *string, edit func(*domain.Monitor)) {
			t.Helper()
			m := monitored(t, s, name, kind)
			check, err := s.Check(ctx, m.CheckID)
			must(t, err)
			check.ComponentID = &c.ID
			must(t, s.ConfigureCheck(ctx, &check))
			m.RunnerID = runnerID
			if edit != nil {
				edit(&m)
			}
			must(t, s.UpdateMonitor(ctx, m))
		}
		add("job", domain.MonitorHeartbeat, nil, nil)
		add("from-here", domain.MonitorHTTP, nil, nil) // where its component runs doesn't matter
		add("from-there", domain.MonitorHTTP, &other.ID, nil)
		add("off", domain.MonitorHTTP, &other.ID, func(m *domain.Monitor) { m.Enabled = false })
		got, err := s.MonitorRunners(ctx)
		must(t, err)
		if want := map[string]string{"mon_job": r.ID, "mon_from-there": other.ID}; !maps.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		due, err := s.DueOnRunners(ctx, []string{r.ID, other.ID}, clk.Now())
		must(t, err)
		if len(due) != 1 || due[0].Name != "from-there" {
			t.Errorf("%+v", due)
		}
		here, _, err := s.ScheduledMonitors(ctx, clk.Now())
		must(t, err)
		if len(here) != 1 || here[0].Name != "from-here" {
			t.Errorf("%+v", here)
		}
	})
}

func TestLateProbes(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		start := clk.Now()
		add := func(name string, kind domain.MonitorKind, every time.Duration, runnerID *string) domain.Monitor {
			t.Helper()
			m := monitored(t, s, name, kind)
			m.IntervalSeconds, m.NextRunAt, m.RunnerID = int64(every.Seconds()), start, runnerID
			must(t, s.UpdateMonitor(ctx, m))
			return m
		}
		late := func(after time.Duration, want bool) {
			t.Helper()
			clk.Set(start.Add(after))
			got, err := s.ProbesLate(ctx, clk.Now())
			must(t, err)
			if got != want {
				t.Errorf("late after %s: %v", after, got)
			}
		}
		r := host(t, s, "attic")
		add("job", domain.MonitorHeartbeat, time.Minute, nil)
		add("away", domain.MonitorHTTP, time.Minute, &r.ID)
		late(time.Hour, false)
		at, err := s.ConnectRunner(ctx, "rep_1", r)
		must(t, err)
		late(time.Hour+4*time.Minute, false) // back, and catching up
		clk.Set(start.Add(time.Hour + 6*time.Minute))
		must(t, s.TouchRunner(ctx, r.ID, "rep_1", at))
		late(time.Hour+6*time.Minute, true)
		must(t, s.RevokeRunner(ctx, r.ID))
		late(time.Hour+6*time.Minute, false)

		slow := add("slow", domain.MonitorTCP, 31*24*time.Hour, nil)
		quick := add("quick", domain.MonitorHTTP, 10*time.Second, nil)
		late(5*time.Minute, false)
		late(5*time.Minute+time.Second, true)
		must(t, s.DeleteMonitor(ctx, quick))
		late(3*31*24*time.Hour, false)
		late(3*31*24*time.Hour+time.Second, true)

		stopped := func(want bool) {
			t.Helper()
			got, err := s.ProbesStopped(ctx, clk.Now().Add(-10*time.Minute))
			must(t, err)
			if got != want {
				t.Errorf("stopped at %s: %v", clk.Now(), got)
			}
		}
		stopped(false)
		clk.Advance(10 * time.Minute)
		stopped(true)
		other := add("other", domain.MonitorHTTP, time.Minute, nil)
		before := other.NextRunAt
		other.LastRunAt, other.NextRunAt = new(clk.Now()), clk.Now().Add(time.Minute)
		other.UpdatedAt = slow.UpdatedAt
		ok, err := s.FinishMonitor(ctx, other, before)
		must(t, err)
		if !ok {
			t.Fatal("not stored")
		}
		stopped(false) // it's behind, but gets somewhere
	})
}
