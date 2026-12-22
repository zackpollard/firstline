package monitor

import (
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// nightly is a site whose backup reports at 03:00 and has an hour for that.
type nightly struct {
	*site
	s    *Service
	clk  *clock.Fake
	job  domain.Monitor
	link string
}

func on(day, hour, minute int) time.Time {
	return time.Date(2026, 12, day, hour, minute, 0, 0, time.UTC)
}

func newNightly(t *testing.T, db *store.Store, clk *clock.Fake, edit func(*domain.Monitor)) *nightly {
	t.Helper()
	clk.Set(on(1, 0, 0))
	x := newSite(t, db, "attic")
	p := domain.Component{Slug: "photos", Name: "Photos", RunnerID: &x.runner.ID}
	must(t, db.PutComponent(t.Context(), &p))
	s := service(t, db, clk)
	s.Runners = x
	h := heartbeat()
	h.IntervalSeconds, h.Config = 0, domain.MonitorConfig{Schedule: "0 3 * * *", HeartbeatGrace: 3600}
	if edit != nil {
		edit(&h)
	}
	m, link, err := s.Create(t.Context(), domain.System, h, core.CheckSettings{ComponentID: &p.ID})
	must(t, err)
	x.connect()
	tick(t, s)
	return &nightly{site: x, s: s, clk: clk, job: *m, link: link}
}

// at moves the clock, with the runner connected all the time or cut off.
func (n *nightly) at(when time.Time, connected bool) {
	n.t.Helper()
	n.clk.Set(when)
	if connected {
		n.touch()
	}
	tick(n.t, n.s)
}

func (n *nightly) reports(path string) {
	n.t.Helper()
	ping(n.t, n.s, "GET", n.link+path, 200)
}

func TestACutOffSiteIsNotAMissedJob(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, nil)
		n.at(on(1, 3, 5), true)
		n.reports("")
		n.at(on(2, 2, 0), true)

		// Away from 02:00 to 06:00, so 03:00 couldn't get through.
		n.at(on(2, 4, 0), false)
		checkState(t, db, n.job.CheckID, domain.CheckOK)
		if saved := reload(t, db, n.job); !saved.NextRunAt.Equal(on(2, 4, 0)) || saved.CutOffAt != nil {
			t.Fatalf("decided while the site was still cut off: %+v", saved)
		}
		clk.Set(on(2, 6, 0))
		n.connect()
		tick(t, n.s)
		saved := reload(t, db, n.job)
		if !saved.NextRunAt.Equal(on(3, 4, 0)) || saved.CutOffAt == nil || !saved.CutOffAt.Equal(on(2, 4, 0)) || saved.Failures != 0 {
			t.Fatalf("%+v", saved)
		}
		c, err := db.Check(t.Context(), n.job.CheckID)
		must(t, err)
		if c.State != domain.CheckOK || c.Summary != "The connection to attic was down when this was due. Waiting until 2026-12-03 04:00 UTC" {
			t.Errorf("%+v", c)
		}

		// A job that has really stopped is missed the next time, even if that was cut off too.
		n.at(on(3, 2, 0), true)
		clk.Set(on(3, 5, 0))
		n.connect()
		tick(t, n.s)
		checkState(t, db, n.job.CheckID, domain.CheckFiring)

		// The next report starts afresh.
		n.reports("")
		if saved := reload(t, db, n.job); saved.CutOffAt != nil {
			t.Errorf("%+v", saved)
		}
		n.at(on(4, 2, 0), true)
		clk.Set(on(4, 6, 0))
		n.connect()
		tick(t, n.s)
		checkState(t, db, n.job.CheckID, domain.CheckOK)
	})
}

func TestAbsencesThatExplainNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		run  func(n *nightly)
		want domain.CheckState
	}{
		"connected all night": {func(n *nightly) { n.at(on(2, 4, 0), true) }, domain.CheckFiring},
		"back before the job was due": {func(n *nightly) {
			n.at(on(2, 0, 0), true)
			n.clk.Set(on(2, 2, 0))
			n.connect()
			n.at(on(2, 4, 0), true)
		}, domain.CheckFiring},
		"a job that got through without the runner": {func(n *nightly) {
			n.at(on(1, 12, 0), true)
			n.clk.Set(on(2, 3, 5))
			n.reports("") // the runner has been gone since noon
			n.at(on(3, 4, 0), false)
		}, domain.CheckFiring},
		"a runner that was revoked": {func(n *nightly) {
			n.at(on(2, 2, 0), true)
			must(n.t, n.db.RevokeRunner(n.t.Context(), n.runner.ID))
			n.at(on(2, 4, 0), false)
		}, domain.CheckFiring},
		"cut off as the hour ran out": {func(n *nightly) {
			n.at(on(2, 3, 30), true)
			n.clk.Set(on(2, 5, 0))
			n.connect()
			tick(n.t, n.s)
		}, domain.CheckOK},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				n := newNightly(t, db, clk, nil)
				n.at(on(1, 3, 5), true)
				n.reports("")
				tc.run(n)
				checkState(t, db, n.job.CheckID, tc.want)
			})
		})
	}
}

// A monthly job would otherwise be asked about after another month.
func TestTheWaitAfterACutHasALimit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, func(m *domain.Monitor) { m.Config.Schedule = "0 3 2 * *" })
		n.at(on(1, 3, 5), true)
		n.reports("")
		n.at(on(2, 2, 0), true)
		clk.Set(on(2, 6, 0))
		n.connect()
		tick(t, n.s)
		if saved := reload(t, db, n.job); !saved.NextRunAt.Equal(on(9, 6, 0)) {
			t.Error(saved.NextRunAt)
		}
		n.at(on(9, 6, 0), true)
		checkState(t, db, n.job.CheckID, domain.CheckFiring)
	})
}

func TestIntervalsOfACutOffSite(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, func(m *domain.Monitor) {
			m.IntervalSeconds, m.Config = 3600, domain.MonitorConfig{HeartbeatGrace: 600}
		})
		n.at(on(1, 3, 0), true)
		n.reports("")
		n.at(on(1, 3, 40), true)
		clk.Set(on(1, 4, 10)) // the report was due at 04:00
		n.connect()
		tick(t, n.s)
		if saved := reload(t, db, n.job); !saved.NextRunAt.Equal(on(1, 5, 20)) || saved.CutOffAt == nil {
			t.Errorf("%+v", saved)
		}
		checkState(t, db, n.job.CheckID, domain.CheckOK)
	})
}

func TestARunThatEndedWhileTheSiteWasCutOff(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, nil)
		n.at(on(1, 3, 0), true)
		n.reports("")
		n.at(on(2, 3, 0), true)
		n.reports("/start")
		n.at(on(2, 3, 20), true)
		n.at(on(2, 4, 0), false)
		checkState(t, db, n.job.CheckID, domain.CheckOK)
		if run := runs(t, db, n.job)[0]; run.State != domain.JobUnknown {
			t.Errorf("%+v", run)
		}
		clk.Set(on(2, 6, 0))
		n.connect()
		tick(t, n.s)
		checkState(t, db, n.job.CheckID, domain.CheckOK)

		// This one began when the connection was back.
		n.at(on(2, 7, 0), true)
		n.reports("/start")
		n.at(on(2, 8, 0), true)
		checkState(t, db, n.job.CheckID, domain.CheckFiring)
		c, err := db.Check(t.Context(), n.job.CheckID)
		must(t, err)
		if !strings.Contains(c.Summary, "Started 2026-12-02 07:00") {
			t.Error(c.Summary)
		}
	})
}

// The runner renews its connection every 15 seconds, so for a moment nobody can know that it's gone.
func TestACutThatHasJustBegun(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, func(m *domain.Monitor) {
			m.IntervalSeconds, m.Config = 60, domain.MonitorConfig{HeartbeatGrace: 15}
		})
		for i, cut := range []int{0, 14, 15, 29, 30, 44, 45, 59, 60, 74} { // seconds after a report
			began := on(1, 1+i, 0)
			clk.Set(began.Add(-time.Minute))
			n.connect()
			tick(t, n.s)
			clk.Set(began)
			n.reports("")
			for at := 0; at < 5*60; at += 5 {
				clk.Set(began.Add(time.Duration(at) * time.Second))
				if at%15 == 0 && at <= cut {
					n.touch()
				}
				tick(t, n.s)
				checkState(t, db, n.job.CheckID, domain.CheckOK)
			}
		}

		// Connected all the time, it's missed as soon as the runner has been seen.
		clk.Set(on(1, 20, 0))
		n.connect()
		n.reports("")
		for at := 5; at <= 75; at += 5 {
			clk.Set(on(1, 20, 0).Add(time.Duration(at) * time.Second))
			if at%15 == 5 {
				n.touch()
			}
			tick(t, n.s)
		}
		checkState(t, db, n.job.CheckID, domain.CheckOK)
		n.at(on(1, 20, 0).Add(80*time.Second), true)
		checkState(t, db, n.job.CheckID, domain.CheckFiring)
	})
}

func TestARunWhoseTimeIsUpAsTheCutBegins(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, nil)
		n.at(on(1, 3, 0), true)
		n.reports("")
		n.at(on(1, 12, 0), true)
		n.reports("/start")
		n.at(on(1, 13, 0).Add(-10*time.Second), true)
		for _, late := range []time.Duration{0, 20 * time.Second, time.Hour} {
			n.at(on(1, 13, 0).Add(late), false)
			checkState(t, db, n.job.CheckID, domain.CheckOK)
		}
		if run := runs(t, db, n.job)[0]; run.State != domain.JobUnknown {
			t.Errorf("%+v", run)
		}
	})
}

// What's wrong with a job is still that when its next report can't get through.
func TestACutDoesNotHideWhyAJobFailed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, nil)
		n.at(on(1, 3, 5), true)
		n.reports("/3")
		n.at(on(2, 2, 0), true)
		clk.Set(on(2, 6, 0))
		n.connect()
		tick(t, n.s)
		c, err := db.Check(t.Context(), n.job.CheckID)
		must(t, err)
		saved := reload(t, db, n.job)
		if why := "the job ended with exit code 3"; c.State != domain.CheckFiring || c.Summary != why || saved.LastError != why || saved.CutOffAt == nil || !saved.NextRunAt.Equal(on(3, 4, 0)) {
			t.Errorf("%+v %+v", c, saved)
		}
	})
}

// A job isn't called missed while its runner is away, so that has to be told, also when this
// version has never seen the runner.
func TestARunnerThatWasGoneBeforeTheUpgrade(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		clk.Set(on(1, 0, 0))
		x := newSite(t, db, "attic")
		p := domain.Component{Slug: "photos", Name: "Photos", RunnerID: &x.runner.ID}
		must(t, db.PutComponent(ctx, &p))
		s := service(t, db, clk)
		s.Runners = x
		h := heartbeat()
		h.IntervalSeconds, h.Config = 0, domain.MonitorConfig{Schedule: "0 3 * * *", HeartbeatGrace: 3600}
		m, link, err := s.Create(ctx, domain.System, h, core.CheckSettings{ComponentID: &p.ID})
		must(t, err)
		connection := func() domain.CheckState {
			t.Helper()
			checks, err := db.RunnerChecks(ctx)
			must(t, err)
			return checks[domain.RunnerLink{ID: x.runner.ID}.CheckKey()].State
		}
		x.connect()
		clk.Set(on(1, 3, 0))
		ping(t, s, "GET", link, 200)
		clk.Set(on(1, 12, 0))
		x.touch()
		for _, at := range []time.Time{on(1, 13, 0), on(1, 14, 0), on(2, 3, 59)} {
			clk.Set(at)
			tick(t, s)
			if state := connection(); state != "" {
				t.Fatal("nobody waits for it yet, and its check is", state)
			}
		}
		clk.Set(on(2, 4, 0))
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)
		if state := connection(); state != domain.CheckFiring {
			t.Errorf("the job waits for a runner that's away, and the check for that is %q", state)
		}
	})
}

func TestARunnerThatIsLongGoneDoesNotAlert(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		n := newNightly(t, db, clk, nil)
		checks, err := db.RunnerChecks(t.Context())
		must(t, err)
		for _, c := range checks { // as if this version had never seen it
			must(t, db.DeleteCheck(t.Context(), c.ID))
		}
		for day := 2; day < 6; day++ { // its jobs get through without it
			clk.Set(on(day, 3, 5))
			n.reports("")
			tick(t, n.s)
			clk.Set(on(day, 20, 0))
			tick(t, n.s)
		}
		checks, err = db.RunnerChecks(t.Context())
		must(t, err)
		if len(checks) != 0 {
			t.Errorf("%+v", checks)
		}
	})
}

// Two replicas don't have quite the same time. A runner that's connected to one whose clock is behind
// always looks as if it had just gone.
func TestAStoppedJobIsMissedWhateverTheClocksSay(t *testing.T) {
	for _, behind := range []time.Duration{-50 * time.Second, 20 * time.Second, 40 * time.Second, 55 * time.Second} {
		t.Run(behind.String(), func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				n := newNightly(t, db, clk, func(m *domain.Monitor) {
					m.IntervalSeconds, m.Config = 60, domain.MonitorConfig{HeartbeatGrace: 60}
				})
				passes := func(from time.Time, d time.Duration) {
					t.Helper()
					for at := time.Duration(0); at <= d; at += 5 * time.Second {
						if at%(15*time.Second) == 0 { // the other replica says that the runner is here
							clk.Set(from.Add(at - behind))
							n.touch()
						}
						clk.Set(from.Add(at))
						tick(t, n.s)
					}
				}
				clk.Set(on(1, 1, 0))
				n.reports("")
				passes(on(1, 1, 0), 4*time.Minute)
				checkState(t, db, n.job.CheckID, domain.CheckFiring)

				// The same for a run that never ends. It says so, because its site wasn't cut off.
				n.reports("")
				clk.Advance(5 * time.Second)
				n.reports("/start")
				began := clk.Now()
				passes(began, 4*time.Minute)
				checkState(t, db, n.job.CheckID, domain.CheckFiring)
				if run := runs(t, db, n.job)[0]; run.State != domain.JobUnfinished {
					t.Errorf("%+v", run)
				}
			})
		})
	}
}
