package store_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// A job with a short grace that sends its start would otherwise fire after the upgrade for taking
// as long as it always has.
func TestHeartbeatsFromBeforeTheUpgradeIgnoreLongRuns(t *testing.T) {
	upgraded(t, `
 INSERT INTO sources(id,kind,name,token_hash,created_at,updated_at) VALUES('src_builtin','builtin','Built-in monitors','',1,1);
 INSERT INTO checks(id,source_id,external_key,name,state_since,last_seen_at,created_at) VALUES('c1','src_builtin','m1','',1,1,1),('c2','src_builtin','m2','',1,1,1),('c3','src_builtin','m3','',1,1,1);
 INSERT INTO monitors(id,kind,name,check_id,config,interval_seconds,next_run_at,created_at,updated_at) VALUES
  ('m1','heartbeat','Backup','c1','{"heartbeatGraceSeconds":600}',86400,1,1,1),('m2','heartbeat','Sync','c2','{}',3600,1,1,1),
  ('m3','http','Web','c3','{"url":"https://example.org","certDaysLeft":7}',60,1,1,1);`, func(t *testing.T, s *store.Store) {
		for monitorID, grace := range map[string]int64{"m1": 600, "m2": 0} {
			m, err := s.Monitor(ctx, monitorID)
			must(t, err)
			if m.CountsUnfinished() || m.Config.HeartbeatGrace != grace || m.Slug != "" {
				t.Errorf("%+v", m)
			}
		}
		m, err := s.Monitor(ctx, "m3")
		must(t, err)
		if m.Config.IgnoreUnfinished != nil || m.Config.URL != "https://example.org" || m.WatchesCertificate() {
			t.Errorf("%+v", m)
		}
	})
}

func monitored(t *testing.T, s *store.Store, name string, kind domain.MonitorKind) domain.Monitor {
	t.Helper()
	must(t, s.EnsureBuiltinSource(ctx))
	c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_" + name, Name: name}
	must(t, s.CreateCheck(ctx, &c))
	m := domain.Monitor{ID: c.ExternalKey, Kind: kind, Name: name, CheckID: c.ID, Enabled: true, IntervalSeconds: 60}
	must(t, s.CreateMonitor(ctx, m, nil))
	return m
}

func TestReportsFindTheirRun(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		m := monitored(t, s, "backup", domain.MonitorHeartbeat)
		start := func(rid string) {
			t.Helper()
			clk.Advance(time.Minute)
			must(t, s.AddMonitorRun(ctx, m.ID, domain.MonitorRun{RID: rid, State: domain.JobRunning, StartedAt: new(clk.Now())}))
		}
		finds := func(rid, want string) domain.MonitorRun {
			t.Helper()
			v, err := s.OpenMonitorRun(ctx, m.ID, rid)
			if want == "none" && errors.Is(err, domain.ErrNotFound) {
				return v
			}
			must(t, err)
			if v.RID != want {
				t.Fatalf("a report of %q found %q", rid, v.RID)
			}
			return v
		}
		finish := func(v domain.MonitorRun) {
			t.Helper()
			v.State, v.EndedAt = domain.JobOK, new(clk.Now())
			must(t, s.SaveMonitorRun(ctx, v))
		}
		finds("", "none")
		start("a")
		start("b")
		finds("a", "a")
		finds("b", "b")
		finds("c", "none")
		finds("", "b") // the job sent its ID only at the start
		start("")
		finish(finds("", ""))
		// The run of an ID can end late, but one without an ID only takes what's still going.
		gaveUp, err := s.GiveUpMonitorRun(ctx, finds("a", "a").ID, domain.JobUnfinished)
		must(t, err)
		again, err := s.GiveUpMonitorRun(ctx, finds("a", "a").ID, domain.JobUnfinished)
		must(t, err)
		if !gaveUp || again {
			t.Error("gave up", gaveUp, "and again", again)
		}
		finish(finds("b", "b"))
		finds("", "none")
		finish(finds("a", "a"))
		finds("a", "none")

		// Another start says that the one before won't end.
		start("a")
		start("a")
		runs, err := s.MonitorRuns(ctx, m.ID, 2)
		must(t, err)
		if runs[0].State != domain.JobRunning || runs[1].State != domain.JobUnfinished {
			t.Errorf("%+v", runs)
		}
	})
}

func TestTheNewestRunsAreKept(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		m, other := monitored(t, s, "backup", domain.MonitorHeartbeat), monitored(t, s, "sync", domain.MonitorHeartbeat)
		must(t, s.AddMonitorRun(ctx, other.ID, domain.MonitorRun{State: domain.JobOK, EndedAt: new(clk.Now())}))
		for n := range 55 {
			must(t, s.AddMonitorRun(ctx, m.ID, domain.MonitorRun{State: domain.JobOK, EndedAt: new(clk.Now()), ExitCode: new(0), Output: fmt.Sprint(n)}))
		}
		runs, err := s.MonitorRuns(ctx, m.ID, 100)
		must(t, err)
		if len(runs) != 50 || runs[0].Output != "54" || runs[49].Output != "5" || *runs[0].ExitCode != 0 {
			t.Error(len(runs), runs[0], runs[len(runs)-1])
		}
		if runs, err := s.MonitorRuns(ctx, other.ID, 100); err != nil || len(runs) != 1 {
			t.Error("another heartbeat's run is gone:", runs, err)
		}
	})
}

func TestProbesAddUpByTheHour(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		m := monitored(t, s, "web", domain.MonitorHTTP)
		began := clk.Now()
		for _, took := range []*int64{nil, new(int64(30)), new(int64(10)), nil, new(int64(23))} {
			must(t, s.AddProbe(ctx, m.ID, clk.Now(), took))
			clk.Advance(14 * time.Minute)
		}
		must(t, s.AddProbe(ctx, m.ID, clk.Now(), nil))
		hours, err := s.MonitorHours(ctx, m.ID, began)
		must(t, err)
		if len(hours) != 2 {
			t.Fatal(hours)
		}
		if h := hours[0]; !h.Hour.Equal(began) || h.Runs != 5 || h.Failures != 2 || *h.LowMS != 10 || *h.AverageMS != 21 || *h.HighMS != 30 {
			t.Errorf("%+v", h)
		}
		if h := hours[1]; !h.Hour.Equal(began.Add(time.Hour)) || h.Runs != 1 || h.Failures != 1 || h.LowMS != nil || h.AverageMS != nil || h.HighMS != nil {
			t.Errorf("%+v", h)
		}
		n, err := s.PruneMonitorHours(ctx, began.Add(time.Hour))
		must(t, err)
		if hours, err := s.MonitorHours(ctx, m.ID, began); n != 1 || err != nil || len(hours) != 1 {
			t.Error(n, hours, err)
		}
	})
}

func TestMonitorUptime(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec) {
		m := monitored(t, s, "web", domain.MonitorHTTP)
		n := 0
		becomes := func(state domain.CheckState) {
			t.Helper()
			if state == domain.CheckUnknown {
				must(t, s.MarkCheckUnknown(ctx, m.CheckID, clk.Now()))
				return
			}
			n++
			_, err := s.InsertAlert(ctx, &domain.Alert{SourceID: domain.BuiltinSourceID, CheckID: m.CheckID, IdempotencyKey: fmt.Sprint(n), State: state, OccurredAt: clk.Now()})
			must(t, err)
			c, err := s.Check(ctx, m.CheckID)
			must(t, err)
			c.State, c.StateSince = state, clk.Now()
			must(t, s.ObserveCheck(ctx, &c))
		}
		wants := func(day, month, year float64, since time.Time) {
			t.Helper()
			u, err := s.MonitorUptime(ctx, m)
			must(t, err)
			for name, v := range map[string]struct {
				got  *float64
				want float64
			}{"day": {u.Day, day}, "month": {u.Month, month}, "year": {u.Year, year}} {
				if v.got == nil && v.want >= 0 || v.got != nil && (*v.got < v.want-0.001 || *v.got > v.want+0.001) {
					t.Errorf("%s: got %v, want %v", name, v.got, v.want)
				}
			}
			if u.Since == nil || !u.Since.Equal(since) {
				t.Errorf("known since %v, want %v", u.Since, since)
			}
		}
		if u, err := s.MonitorUptime(ctx, m); err != nil || u != (domain.MonitorUptime{}) {
			t.Fatal(u, err)
		}
		const day = 24 * time.Hour
		start := clk.Now()
		becomes(domain.CheckOK)
		clk.Advance(30 * day)
		becomes(domain.CheckFiring)
		clk.Advance(10 * day)
		becomes(domain.CheckOK)
		clk.Advance(9 * day)
		becomes(domain.CheckUnknown) // it's switched off for 100 days
		clk.Advance(100 * day)
		wants(-1, -1, 39.0/49*100, start)
		becomes(domain.CheckOK)
		clk.Advance(day)
		wants(100, 100, 40.0/50*100, start)

		// Nobody can look for three days while it's down. It's still down then, but nobody knows.
		becomes(domain.CheckFiring)
		clk.Advance(day)
		c, err := s.Check(ctx, m.CheckID)
		must(t, err)
		for range 3 {
			_, err = s.LogUnknown(ctx, c, "attic isn't connected", clk.Now())
			must(t, err)
			clk.Advance(day)
		}
		wants(-1, 50, 40.0/51*100, start)
		becomes(domain.CheckFiring)
		clk.Advance(day)
		wants(0, 100.0/3, 40.0/52*100, start)
		becomes(domain.CheckOK)

		// A year later, what came before no longer counts, but it still says how the year began.
		clk.Advance(400 * day)
		becomes(domain.CheckFiring)
		clk.Advance(12 * time.Hour)
		year := clk.Now().AddDate(-1, 0, 0)
		wants(50, 29.5/30*100, 364.5/365*100, year)
		_, err = s.PruneAlerts(ctx, clk.Now(), clk.Now().AddDate(0, 0, -390))
		must(t, err)
		wants(50, 29.5/30*100, 364.5/365*100, year)
		alerts, err := s.Alerts(ctx, 10, m.CheckID)
		must(t, err)
		if len(alerts) != 2 {
			t.Error("kept", alerts)
		}

		// An older version forgot what it logged long ago, and never logged that a check was switched off.
		exec(`DELETE FROM alerts`)
		wants(0, 0, 0, clk.Now().Add(-12*time.Hour))
	})
}

func TestPruningAlertsOfOtherSources(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		src := &domain.Source{Kind: "kuma", Name: "Kuma"}
		must(t, s.CreateSource(ctx, src, "hash"))
		c := domain.Check{SourceID: src.ID, ExternalKey: "1", Name: "Web"}
		must(t, s.CreateCheck(ctx, &c))
		_, err := s.InsertAlert(ctx, &domain.Alert{SourceID: src.ID, CheckID: c.ID, IdempotencyKey: "a", State: domain.CheckOK, OccurredAt: clk.Now()})
		must(t, err)
		must(t, s.MarkCheckUnknown(ctx, c.ID, clk.Now())) // which only a monitor's check logs
		clk.Advance(time.Hour)
		n, err := s.PruneAlerts(ctx, clk.Now(), clk.Now().AddDate(-1, 0, 0))
		must(t, err)
		if left, err := s.Alerts(ctx, 10, c.ID); n != 1 || err != nil || len(left) != 0 {
			t.Error(n, left, err)
		}

		// While it fires, one alert still says when we last heard so. It may tell of an earlier time.
		c.State = domain.CheckFiring
		must(t, s.ObserveCheckAt(ctx, &c, clk.Now()))
		for _, key := range []string{"b", "c"} {
			clk.Advance(time.Hour)
			_, err := s.InsertAlert(ctx, &domain.Alert{SourceID: src.ID, CheckID: c.ID, IdempotencyKey: key, State: domain.CheckFiring, OccurredAt: clk.Now().Add(-2 * time.Hour)})
			must(t, err)
		}
		heard := clk.Now()
		clk.Advance(time.Hour)
		n, err = s.PruneAlerts(ctx, clk.Now(), clk.Now().AddDate(-1, 0, 0))
		must(t, err)
		if at, err := s.LastFiring(ctx, c); n != 1 || err != nil || !at.Equal(heard) {
			t.Error(n, at, err)
		}
		must(t, s.MarkCheckUnknown(ctx, c.ID, clk.Now()))
		if n, err = s.PruneAlerts(ctx, clk.Now(), clk.Now().AddDate(-1, 0, 0)); n != 1 || err != nil {
			t.Error("kept for a check that doesn't fire", n, err)
		}
	})
}
