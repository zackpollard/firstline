package monitor

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// site is a host with a runner that answers as told.
type site struct {
	t      *testing.T
	db     *store.Store
	runner domain.Runner
	at     time.Time
	asked  atomic.Int32
	here   atomic.Bool // connected to the replica that asks
	answer func(context.Context, domain.Monitor) (domain.ProbeResult, error)
}

func newSite(t *testing.T, db *store.Store, name string) *site {
	t.Helper()
	r := domain.Runner{Name: name, PublicKey: "key of " + name}
	must(t, db.CreateRunner(t.Context(), &r))
	return &site{t: t, db: db, runner: r, answer: func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
		return domain.ProbeResult{LatencyMS: 7}, nil
	}}
}

func (x *site) connect() {
	x.t.Helper()
	var err error
	x.at, err = x.db.ConnectRunner(x.t.Context(), "rep_1", x.runner)
	must(x.t, err)
	x.here.Store(true)
}

func (x *site) touch() {
	x.t.Helper()
	must(x.t, x.db.TouchRunner(x.t.Context(), x.runner.ID, "rep_1", x.at))
}

func (x *site) Connected() []string {
	if x.here.Load() {
		return []string{x.runner.ID}
	}
	return nil
}

func (x *site) Probe(ctx context.Context, m domain.Monitor) (domain.ProbeResult, error) {
	x.asked.Add(1)
	return x.answer(ctx, m)
}

func (x *site) monitor() domain.Monitor {
	m := httpMonitor("http://photos.internal")
	m.RunnerID, m.IntervalSeconds = &x.runner.ID, 60
	return m
}

// round ticks and waits for what that started.
func (r *Remote) round(t *testing.T) {
	t.Helper()
	_, err := r.Tick(t.Context())
	must(t, err)
	timeout := time.After(10 * time.Second)
	for _, slots := range r.slots {
		for range cap(slots) {
			select {
			case slots <- struct{}{}:
			case <-timeout:
				t.Fatal("checks from a runner did not return")
			}
		}
		for range cap(slots) {
			<-slots
		}
	}
}

func TestOneReplicaAsksTheRunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, other := service(t, db, clk), service(t, db, clk)
		x := newSite(t, db, "attic")
		x.connect()
		s.Runners, other.Runners = x, x
		expires := clk.Now().Add(90 * 24 * time.Hour)
		both := make(chan struct{})
		x.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
			<-both
			return domain.ProbeResult{LatencyMS: 7, Certificate: &domain.Certificate{NotBefore: clk.Now(), NotAfter: expires}}, nil
		}
		h := x.monitor()
		h.Config.URL = "https://photos.internal"
		m, _ := add(t, s, h)

		tick(t, s) // the leader leaves it alone
		waitForWorkers(t, s)
		if n := x.asked.Load(); n != 0 {
			t.Fatal("the leader asked", n, "times")
		}

		here, there := NewRemote(s), NewRemote(other)
		var wg sync.WaitGroup
		for _, r := range []*Remote{here, there} {
			wg.Go(func() {
				if _, err := r.Tick(t.Context()); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		close(both)
		here.round(t)
		there.round(t)
		if n := x.asked.Load(); n != 1 {
			t.Error("asked", n, "times")
		}
		checkState(t, db, m.CheckID, domain.CheckOK)
		saved := reload(t, db, m)
		if saved.LastLatencyMS == nil || *saved.LastLatencyMS != 7 || !saved.NextRunAt.Equal(clk.Now().Add(time.Minute)) {
			t.Errorf("%+v", saved)
		}
		if _, err := db.CheckByKey(t.Context(), domain.BuiltinSourceID, m.CertificateKey()); err != nil {
			t.Error("no check for the certificate:", err)
		}
	})
}

func TestARunnerThatDoesNotCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		x := newSite(t, db, "attic")
		x.connect()
		s.Runners = x
		r := NewRemote(s)
		h := x.monitor()
		h.FailuresToFire = 1
		m, _ := add(t, s, h)
		says := func(result domain.ProbeResult) {
			t.Helper()
			x.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) { return result, nil }
			clk.Advance(time.Minute)
			x.touch()
			r.round(t)
		}
		says(domain.ProbeResult{})
		checkState(t, db, m.CheckID, domain.CheckOK)
		before := reload(t, db, m)

		const why = "attic doesn't allow monitors"
		says(domain.ProbeResult{NotChecked: why})
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		saved := reload(t, db, m)
		if saved.LastError != why || saved.Failures != 0 || !saved.LastRunAt.Equal(*before.LastRunAt) || !saved.NextRunAt.Equal(clk.Now().Add(time.Minute)) {
			t.Errorf("%+v", saved)
		}
		if hours, err := db.MonitorHours(t.Context(), m.ID, clk.Now().Add(-time.Hour)); err != nil || len(hours) != 1 || hours[0].Runs != 1 {
			t.Error("it counts as a check:", hours, err)
		}

		// What's down stays down, because nobody saw it come back.
		says(domain.ProbeResult{Problem: "connection refused"})
		checkState(t, db, m.CheckID, domain.CheckFiring)
		says(domain.ProbeResult{NotChecked: why})
		checkState(t, db, m.CheckID, domain.CheckFiring)
		says(domain.ProbeResult{})
		checkState(t, db, m.CheckID, domain.CheckOK)
	})
}

// The next replica that has the runner starts at once, not after the interval.
func TestAConnectionThatBreaksGivesTheCheckBack(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		x := newSite(t, db, "attic")
		x.connect()
		s.Runners = x
		m, _ := add(t, s, x.monitor())
		x.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
			return domain.ProbeResult{}, core.ErrRunnerGone
		}
		r := NewRemote(s)
		r.round(t)
		saved := reload(t, db, m)
		if saved.NextRunAt.After(clk.Now()) || saved.LastRunAt != nil || saved.LastError != "" {
			t.Errorf("%+v", saved)
		}
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		x.here.Store(false)
		r.round(t)
		if len(r.slots) != 0 || x.asked.Load() != 1 {
			t.Error("asked a runner that's gone")
		}
	})
}

func TestMonitorsOfARunnerThatIsAway(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		x := newSite(t, db, "attic")
		x.connect()
		s.Runners = x
		r := NewRemote(s)
		m, _ := add(t, s, x.monitor())
		tick(t, s)
		r.round(t)
		checkState(t, db, m.CheckID, domain.CheckOK)

		x.here.Store(false)
		clk.Advance(59 * time.Second)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(time.Second)
		tick(t, s) // it has led for only a minute
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(time.Minute)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		if why := reload(t, db, m).LastError; why != "attic isn't connected, so nothing checks this" {
			t.Error(why)
		}
		if _, err := s.RunNow(ctx, m.ID); err == nil || !strings.Contains(err.Error(), "attic isn't connected") {
			t.Error("checked it from nowhere:", err)
		}

		x.connect()
		r.round(t) // it was due all the time
		checkState(t, db, m.CheckID, domain.CheckOK)

		must(t, db.RevokeRunner(ctx, x.runner.ID))
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		if why := reload(t, db, m).LastError; !strings.Contains(why, "revoked") {
			t.Error(why)
		}
		must(t, db.DeleteRunner(ctx, x.runner.ID))
		tick(t, s)
		saved := reload(t, db, m)
		if saved.RunnerID == nil || *saved.RunnerID != x.runner.ID || saved.LastError != "The runner that checked this was removed" {
			t.Errorf("%+v", saved)
		}
		if n := x.asked.Load(); n != 2 {
			t.Error("asked", n, "times")
		}
	})
}

func TestARunnerInUseHasACheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		x, idle, gone := newSite(t, db, "attic"), newSite(t, db, "spare"), newSite(t, db, "old")
		s.Runners = x
		m, _ := add(t, s, x.monitor())
		h := gone.monitor()
		h.Name = "Old"
		add(t, s, h)
		gone.connect()
		clk.Advance(time.Hour)
		x.connect()
		idle.connect()
		tick(t, s)
		find := func(of *site) (domain.Check, bool) {
			t.Helper()
			checks, err := db.RunnerChecks(ctx)
			must(t, err)
			c, ok := checks[of.runner.ID+":connection"]
			return c, ok
		}
		c, ok := find(x)
		if !ok || c.Name != "Connection to attic" || c.State != domain.CheckOK || !c.Configured || c.ComponentID != nil || !c.Derived() || c.EffectiveImpact() != domain.ImpactDegraded || c.Labels["runner"] != "attic" {
			t.Fatalf("%+v", c)
		}
		if _, ok := find(idle); ok {
			t.Error("a runner that nothing uses has a check")
		}

		since := clk.Now()
		clk.Advance(3 * time.Minute)
		s.term = nil // a new leader waits for runners to come back
		tick(t, s)
		if c, _ = find(x); c.State != domain.CheckOK {
			t.Errorf("%+v", c)
		}
		clk.Advance(2 * time.Minute)
		tick(t, s)
		if _, ok := find(gone); ok {
			t.Error("a runner that's long gone alerts")
		}
		if c, _ = find(x); c.State != domain.CheckFiring || c.Summary != "attic hasn't been connected since "+since.UTC().Format(timeShown) {
			t.Errorf("%+v", c)
		}
		tick(t, s) // which isn't news
		x.connect()
		tick(t, s)
		if c, _ = find(x); c.State != domain.CheckOK {
			t.Errorf("%+v", c)
		}
		alerts, err := db.Alerts(ctx, 10, c.ID)
		must(t, err)
		if len(alerts) != 3 {
			t.Error("reported", len(alerts), "times")
		}

		// It goes with the last monitor that needs the runner.
		must(t, s.Delete(ctx, domain.System, m.ID))
		tick(t, s)
		if _, ok := find(x); ok {
			t.Error("still there")
		}

		// A heartbeat needs the runner of its component.
		p := domain.Component{Slug: "photos", Name: "Photos", RunnerID: &x.runner.ID}
		must(t, db.PutComponent(ctx, &p))
		_, _, err = s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{ComponentID: &p.ID})
		must(t, err)
		x.touch()
		tick(t, s)
		if c, ok = find(x); !ok {
			t.Fatal("no check for the runner of a job's host")
		}
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &inc))
		must(t, db.JoinIncidentCheck(ctx, inc.ID, c.ID))
		must(t, db.RevokeRunner(ctx, x.runner.ID))
		tick(t, s)
		checkState(t, db, c.ID, domain.CheckUnknown) // an incident's record names it
	})
}

func TestCheckNowAsksTheRunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		x := newSite(t, db, "attic")
		x.connect()
		s.Runners = x
		r := NewRemote(s)
		m, _ := add(t, s, x.monitor())
		r.round(t)
		clk.Advance(10 * time.Second)
		r.round(t)
		if n := x.asked.Load(); n != 1 {
			t.Fatal("asked", n, "times")
		}
		_, err := s.RunNow(t.Context(), m.ID)
		must(t, err)
		if n := x.asked.Load(); n != 1 {
			t.Error("the replica that was asked may not have the runner")
		}
		r.round(t)
		if saved := reload(t, db, m); x.asked.Load() != 2 || !saved.LastRunAt.Equal(clk.Now()) {
			t.Errorf("%+v", saved)
		}
	})
}

func TestMonitorsThatARunnerCannotCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		x := newSite(t, db, "attic")
		for field, edit := range map[string]func(*domain.Monitor){
			"config.headers": func(m *domain.Monitor) { m.Config.Headers = map[string]string{"Accept": "text/html"} },
			"config.method":  func(m *domain.Monitor) { m.Config.Method = "post" },
			"config.resolver": func(m *domain.Monitor) {
				m.Kind, m.Config = domain.MonitorDNS, domain.MonitorConfig{Hostname: "photos.internal"}
			},
			"runnerId":                         func(m *domain.Monitor) { m.Kind, m.Config = domain.MonitorHeartbeat, domain.MonitorConfig{} },
			"runnerId: there's no such runner": func(m *domain.Monitor) { m.RunnerID = new("rnr_none") },
		} {
			m := x.monitor()
			edit(&m)
			if _, _, err := s.Create(ctx, domain.System, m, core.CheckSettings{}); err == nil || !strings.Contains(err.Error(), field) {
				t.Errorf("%s: %v", field, err)
			}
		}

		m, _ := add(t, s, x.monitor())
		m.Name = "Photos"
		kept, err := s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		if kept.RunnerID == nil || *kept.RunnerID != x.runner.ID {
			t.Error("a change that doesn't mention the runner moved the monitor")
		}
		must(t, db.RevokeRunner(ctx, x.runner.ID))
		_, err = s.Update(ctx, domain.System, m, nil, &x.runner.ID) // renaming it still works
		must(t, err)
		moved, err := s.Update(ctx, domain.System, m, nil, new(""))
		must(t, err)
		if moved.RunnerID != nil || reload(t, db, m).RunnerID != nil {
			t.Error("still checked from the runner")
		}
		if _, err := s.Update(ctx, domain.System, m, nil, &x.runner.ID); err == nil {
			t.Error("moved to a runner that was revoked")
		}
	})
}
