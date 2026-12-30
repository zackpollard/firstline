package store_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// act runs something for half a minute, and takes note that it ended as the tools do.
func (o *outages) act(inc domain.Incident) domain.ToolCall {
	o.Helper()
	started := o.clk.Now()
	o.clk.Advance(30 * time.Second)
	c := o.call(inc, "restart", `{"container":"app"}`, func(c *domain.ToolCall) { c.StartedAt = &started })
	o.must(o.s.DoubtChecks(o.Context(), inc.ID, o.clk.Now()))
	return c
}

// A check that failed before an action still says so after it, until its tool looks again. That's no
// reason to call the action a failure, and nothing waits longer for such a tool than for any other.
func TestAnActionIsJudgedByWhatCameAfterIt(t *testing.T) {
	nothing := func(*outages, domain.Incident, domain.Check) {}
	for name, tc := range map[string]struct {
		then            func(o *outages, inc domain.Incident, k domain.Check)
		outcome, reason string
	}{
		"nobody looked again": {nothing, "unclear", "Nothing checked in time"},
		"it still failed": {func(o *outages, _ domain.Incident, k domain.Check) {
			o.clk.Advance(time.Minute)
			o.report(k, domain.CheckFiring)
		}, "didn't help", "ten minutes"},
		"it recovered": {func(o *outages, inc domain.Incident, k domain.Check) {
			o.clk.Advance(time.Minute)
			o.recover(inc, k)
		}, "helped", "recovered"},
		"it still failed, and recovered then": {func(o *outages, inc domain.Incident, k domain.Check) {
			o.report(k, domain.CheckFiring)
			o.clk.Advance(time.Minute)
			o.recover(inc, k)
		}, "helped", "recovered"},
		"it only reported after the time was up": {func(o *outages, _ domain.Incident, k domain.Check) {
			o.clk.Advance(11 * time.Minute)
			o.report(k, domain.CheckFiring)
		}, "unclear", "Nothing checked in time"},
		// The message was slow, and the clock of a tool can be behind ours.
		"it had recovered before": {func(o *outages, _ domain.Incident, k domain.Check) {
			k.State, k.StateSince = domain.CheckOK, o.clk.Now().Add(-40*time.Second)
			o.clk.Advance(time.Minute)
			o.must(o.s.ObserveCheck(o.Context(), &k))
		}, "unclear", "No active checks"},
		"it had looked before, and said so late": {func(o *outages, _ domain.Incident, k domain.Check) {
			before := o.clk.Now().Add(-5 * time.Second)
			o.clk.Advance(time.Second)
			o.must(o.s.ObserveCheckAt(o.Context(), &k, before))
		}, "unclear", "Nothing checked in time"},
		// A command that only looks at something ends like any other action.
		"it still failed, and then another action ended": {func(o *outages, inc domain.Incident, k domain.Check) {
			o.clk.Advance(time.Minute)
			o.report(k, domain.CheckFiring)
			o.clk.Advance(5 * time.Minute)
			o.want(inc, o.act(inc), "unclear", "No recovery confirmed")
		}, "didn't help", "ten minutes"},
		"it still failed, and then nobody could look": {func(o *outages, inc domain.Incident, k domain.Check) {
			o.clk.Advance(time.Minute)
			o.report(k, domain.CheckFiring)
			o.clk.Advance(time.Minute)
			o.must(o.s.LoseSight(o.Context(), k, "Its runner is away", o.clk.Now()))
			o.clk.Advance(time.Minute)
			o.act(inc)
		}, "unclear", "Nothing checked in time"},
		"another action ended": {func(o *outages, inc domain.Incident, k domain.Check) {
			o.clk.Advance(time.Minute)
			o.act(inc)
			o.clk.Advance(time.Minute)
			o.report(k, domain.CheckFiring)
		}, "didn't help", "ten minutes"},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
				o := newOutages(t, s, clk)
				inc, checks := o.start(o.app)
				c := o.act(inc)
				tc.then(o, inc, checks[0])
				if tc.outcome != "helped" && tc.reason != "No active checks" && clk.Now().Before(c.FinishedAt.Add(10*time.Minute)) {
					o.want(inc, c, "unclear", "No recovery confirmed")
				}
				clk.Advance(12 * time.Minute)
				o.want(inc, c, tc.outcome, tc.reason)
				failed, err := s.JustFailed(t.Context(), inc, c)
				o.must(err)
				if last, err := s.LastAction(t.Context(), inc.ID); err != nil || last.ID == c.ID && failed != (tc.outcome == "didn't help") {
					t.Errorf("the same action needs approval: %v %v", failed, err)
				}
			})
		})
	}
}

// What a muted check says doesn't count, and one that's fine isn't in doubt.
func TestOnlyFailingChecksAreInDoubt(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, checks := o.start(o.app, o.component("db", nil))
		o.recover(inc, checks[1])
		clk.Advance(time.Minute)
		o.act(inc)
		clk.Advance(12 * time.Minute)
		c := o.act(inc)
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		clk.Advance(12 * time.Minute)
		o.want(inc, c, "helped", "recovered")
	})
}

func TestOurOwnMonitorsLookAgain(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		o := newOutages(t, s, clk)
		o.must(s.EnsureBuiltinSource(ctx))
		inc, _ := o.start(o.app)
		later := clk.Now().Add(time.Hour)
		add := func(name string, state domain.CheckState, change func(*domain.Monitor, *domain.Check)) {
			m := domain.Monitor{ID: name, Kind: domain.MonitorHTTP, Name: name, Enabled: true, IntervalSeconds: 3600, FailuresToFire: 2, NextRunAt: later}
			k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: name, Name: name, State: state}
			if change != nil {
				change(&m, &k)
			}
			o.must(s.CreateCheck(ctx, &k))
			m.CheckID = k.ID
			o.must(s.CreateMonitor(ctx, m, nil))
			m.Failures = 40
			ok, err := s.FinishMonitor(ctx, m, m.NextRunAt)
			o.must(err)
			if ok != m.Enabled {
				t.Fatal(name)
			}
			o.must(s.LinkCheck(ctx, k.ID, inc.ID))
			o.must(s.JoinIncidentCheck(ctx, inc.ID, k.ID))
		}
		add("web", domain.CheckFiring, nil)
		add("fine", domain.CheckOK, nil)
		add("job", domain.CheckFiring, func(m *domain.Monitor, _ *domain.Check) { m.Kind = domain.MonitorHeartbeat })
		add("off", domain.CheckFiring, func(m *domain.Monitor, _ *domain.Check) { m.Enabled = false })
		add("muted", domain.CheckFiring, func(_ *domain.Monitor, k *domain.Check) { k.Muted = true })
		add("due", domain.CheckFiring, func(m *domain.Monitor, _ *domain.Check) { m.NextRunAt = clk.Now().Add(-time.Minute) })
		add("cert", domain.CheckOK, nil)
		k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "cert:certificate", Name: "Certificate", State: domain.CheckFiring}
		o.must(s.CreateCheck(ctx, &k))
		o.must(s.LinkCheck(ctx, k.ID, inc.ID))

		web, err := s.Monitor(ctx, "web")
		o.must(err)
		began := clk.Now().Add(time.Minute)
		if ok, err := s.ClaimMonitor(ctx, web, began); !ok || err != nil {
			t.Fatal(ok, err)
		}
		checks, err := s.LookAgain(ctx, inc.ID)
		o.must(err)
		if ok, err := s.FinishMonitor(ctx, web, began); ok || err != nil {
			t.Error("what a probe from before saw still counts:", err)
		}
		var moved []string
		monitors, err := s.Monitors(ctx)
		o.must(err)
		for _, m := range monitors {
			if m.NextRunAt.Equal(clk.Now()) {
				moved = append(moved, m.Name)
				if m.Failures != 2 || !slices.Contains(checks, m.CheckID) {
					t.Errorf("%s has failed %d times, and we were told of %v", m.Name, m.Failures, checks)
				}
			}
		}
		if want := []string{"cert", "web"}; !slices.Equal(moved, want) || len(checks) != 2 {
			t.Errorf("%v look again, want %v", moved, want)
		}
	})
}

func TestWhetherAFailureWasSeen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		var fine domain.Check
		read := func(tool string, status domain.ToolCallStatus) func(*outages, domain.Incident, domain.Check) {
			return func(o *outages, inc domain.Incident, _ domain.Check) {
				o.call(inc, tool, `{}`, func(c *domain.ToolCall) { c.Class, c.Status = domain.ClassRead, status })
			}
		}
		for name, tc := range map[string]struct {
			then func(o *outages, inc domain.Incident, k domain.Check)
			want bool
		}{
			"nothing happened": {func(*outages, domain.Incident, domain.Check) {}, false},
			"it still fails":   {func(o *outages, _ domain.Incident, k domain.Check) { o.report(k, domain.CheckFiring) }, true},
			"it recovered":     {func(o *outages, _ domain.Incident, k domain.Check) { o.report(k, domain.CheckOK) }, false},
			"it reported an hour later": {func(o *outages, _ domain.Incident, k domain.Check) {
				o.clk.Advance(time.Hour)
				o.report(k, domain.CheckFiring)
			}, true},
			"it still failed, and recovered then": {func(o *outages, _ domain.Incident, k domain.Check) {
				o.report(k, domain.CheckFiring)
				o.clk.Advance(time.Second)
				o.report(k, domain.CheckOK)
			}, false},
			"it recovered and failed again": {func(o *outages, _ domain.Incident, k domain.Check) {
				o.report(k, domain.CheckOK)
				o.clk.Advance(time.Second)
				o.report(k, domain.CheckFiring)
			}, true},
			// Whatever else is watched says nothing about what the action was for.
			"one that was fine reported": {func(o *outages, _ domain.Incident, _ domain.Check) {
				o.report(fine, domain.CheckOK)
			}, false},
			"a log was read":    {read("docker_logs", domain.CallSucceeded), true},
			"a read was denied": {read("docker_logs", domain.CallDenied), false},
			"code was read":     {read("repo_read", domain.CallSucceeded), false},
			"a key was found":   {read("find_key", domain.CallSucceeded), false},
			"the responder wrote": {func(o *outages, inc domain.Incident, _ domain.Check) {
				o.call(inc, "add_note", `{"title":"x"}`)
				o.must(s.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: inc.ID, Kind: domain.TimelineNote, Actor: domain.AgentActor("run_1"), Title: "x"}))
			}, false},
			"a person wrote":     {func(o *outages, inc domain.Incident, _ domain.Check) { o.says(inc, domain.TimelineMessage, `{}`) }, true},
			"a person was paged": {func(o *outages, inc domain.Incident, _ domain.Check) { o.says(inc, domain.TimelinePage, `{}`) }, false},
			"another incident did": {func(o *outages, _ domain.Incident, _ domain.Check) {
				inc, _ := o.start(o.app)
				o.says(inc, domain.TimelineNote, `{}`)
			}, false},
		} {
			o := &outages{T: t, s: s, clk: clk, source: domain.Source{Kind: "kuma", Name: name, Enabled: true}, user: domain.User{Email: name + "@example.com", Name: "Ada", Role: domain.RoleResponder}}
			o.must(s.CreateSource(ctx, &o.source, name))
			o.must(s.PutUser(ctx, &o.user))
			slug := strings.ReplaceAll(strings.ReplaceAll(name, " ", "-"), "'", "")
			o.app = o.component(slug, nil)
			inc, checks := o.start(o.app, o.component(slug+"-2", nil))
			fine = checks[1]
			o.report(checks[0], domain.CheckFiring)
			o.report(fine, domain.CheckOK)
			c := o.act(inc)
			clk.Advance(time.Second)
			tc.then(o, inc, checks[0])
			last, err := s.LastAction(ctx, inc.ID)
			o.must(err)
			if last == nil || last.ID != c.ID {
				t.Fatalf("%s: the last action is %+v", name, last)
			}
			if got, err := s.FailureSeen(ctx, inc, *last); got != tc.want || err != nil {
				t.Errorf("%s: %v %v", name, got, err)
			}
		}
	})
}

// A failing problem check has its monitor look again. An app report keeps its pace, though: the
// look moves to now, but never to less than 15 minutes after the last one ran, never later than it
// already was, and failures stay as they are.
func TestAnAppReportLooksAgainWithinItsPace(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, s.EnsureBuiltinSource(ctx))
		now := clk.Now()
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: now, ActiveSince: now}
		must(t, s.CreateIncident(ctx, &inc))
		at := func(t time.Time) *time.Time { return &t }
		makeMon := func(id string, kind domain.MonitorKind, lastRun *time.Time, next time.Time, failures int) domain.Monitor {
			k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: id, Name: id, Configured: true}
			must(t, s.CreateCheck(ctx, &k))
			m := domain.Monitor{ID: id, Kind: kind, Name: id, CheckID: k.ID, Enabled: true, IntervalSeconds: 3600, FailuresToFire: 2, Failures: failures, NextRunAt: next, CreatedAt: now, UpdatedAt: now}
			must(t, s.CreateMonitor(ctx, m, nil))
			m.LastRunAt = lastRun
			ok, err := s.FinishMonitor(ctx, m, next)
			must(t, err)
			if !ok {
				t.Fatal("finish")
			}
			return m
		}
		failingProblem := func(m domain.Monitor) {
			k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: m.ID + ":problem:abc", Name: "p", State: domain.CheckFiring, ReportedImpact: domain.ImpactDegraded}
			must(t, s.CreateCheck(ctx, &k))
			must(t, s.LinkCheck(ctx, k.ID, inc.ID))
		}
		reload := func(id string) domain.Monitor {
			m, err := s.Monitor(ctx, id)
			must(t, err)
			return m
		}

		m1 := makeMon("mon_1", domain.MonitorApp, at(now.Add(-10*time.Minute)), now.Add(time.Hour), 7)
		failingProblem(m1)
		m2 := makeMon("mon_2", domain.MonitorApp, at(now.Add(-20*time.Minute)), now.Add(time.Hour), 0)
		failingProblem(m2)
		m3 := makeMon("mon_3", domain.MonitorApp, at(now.Add(-10*time.Minute)), now.Add(2*time.Minute), 0)
		failingProblem(m3)
		m4 := makeMon("mon_4", domain.MonitorApp, nil, now.Add(time.Hour), 0)
		failingProblem(m4)
		m5 := makeMon("mon_5", domain.MonitorApp, at(now.Add(-time.Hour)), now.Add(time.Hour), 0) // no failing problem
		m7 := makeMon("mon_7", domain.MonitorApp, at(now.Add(-10*time.Minute)), now.Add(time.Hour), 0)
		failingProblem(m7)
		muted, err := s.CheckByKey(ctx, domain.BuiltinSourceID, m7.ID+":problem:abc")
		must(t, err)
		muted.Muted = true
		must(t, s.ConfigureCheck(ctx, &muted))

		got, err := s.LookAgain(ctx, inc.ID)
		must(t, err)
		if want := []string{m1.CheckID, m2.CheckID, m4.CheckID}; !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		if want := now.Add(5 * time.Minute); !reload(m1.ID).NextRunAt.Equal(want) {
			t.Errorf("mon_1 next run at %s, want %s", reload(m1.ID).NextRunAt, want)
		}
		if m := reload(m1.ID); m.Failures != 7 {
			t.Errorf("mon_1 failures moved to %d", m.Failures)
		}
		if want := now; !reload(m2.ID).NextRunAt.Equal(want) {
			t.Errorf("mon_2 next run at %s, want %s", reload(m2.ID).NextRunAt, want)
		}
		if want := now.Add(2 * time.Minute); !reload(m3.ID).NextRunAt.Equal(want) {
			t.Errorf("mon_3 moved later than it was: %s", reload(m3.ID).NextRunAt)
		}
		if want := now; !reload(m4.ID).NextRunAt.Equal(want) {
			t.Errorf("mon_4 next run at %s, want %s", reload(m4.ID).NextRunAt, want)
		}
		if want := now.Add(time.Hour); !reload(m5.ID).NextRunAt.Equal(want) {
			t.Errorf("mon_5 moved without a failing problem: %s", reload(m5.ID).NextRunAt)
		}
		if want := now.Add(time.Hour); !reload(m7.ID).NextRunAt.Equal(want) {
			t.Errorf("mon_7 moved for a muted problem: %s", reload(m7.ID).NextRunAt)
		}
	})
}

// An app report whose next look may not come any sooner still has a probe that's under way
// invalidated: it began before the action, so its result mustn't count as seen after it. The
// schedule doesn't move.
func TestAnAppReportLookAgainInvalidatesAClaim(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		must(t, s.EnsureBuiltinSource(ctx))
		now := clk.Now()
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: now, ActiveSince: now}
		must(t, s.CreateIncident(ctx, &inc))
		k := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1", Name: "mon_1", Configured: true}
		must(t, s.CreateCheck(ctx, &k))
		m := domain.Monitor{ID: "mon_1", Kind: domain.MonitorApp, Name: "mon_1", CheckID: k.ID, Enabled: true, IntervalSeconds: 3600, FailuresToFire: 2, NextRunAt: now.Add(2 * time.Minute), CreatedAt: now, UpdatedAt: now}
		must(t, s.CreateMonitor(ctx, m, nil))
		// The last look ran 10 minutes ago, so the soonest the next may come is 5 minutes from
		// now, later than the 2 minutes it already waits: the look may not come any sooner.
		lastRun := now.Add(-10 * time.Minute)
		m.LastRunAt = &lastRun
		if ok, err := s.FinishMonitor(ctx, m, m.NextRunAt); !ok || err != nil {
			t.Fatal(ok, err)
		}
		p := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: "mon_1:problem:abc", Name: "p", State: domain.CheckFiring, ReportedImpact: domain.ImpactDegraded}
		must(t, s.CreateCheck(ctx, &p))
		must(t, s.LinkCheck(ctx, p.ID, inc.ID))

		// A probe has claimed the monitor and is under way.
		claimed := now.Add(30 * time.Second)
		if ok, err := s.ClaimMonitor(ctx, m, claimed); !ok || err != nil {
			t.Fatal(ok, err)
		}
		checks, err := s.LookAgain(ctx, inc.ID)
		must(t, err)
		if slices.Contains(checks, m.CheckID) {
			t.Errorf("the look moved sooner: %v", checks)
		}
		stored, err := s.Monitor(ctx, m.ID)
		must(t, err)
		if !stored.NextRunAt.Equal(claimed) {
			t.Errorf("the schedule moved: %s, want %s", stored.NextRunAt, claimed)
		}
		if ok, err := s.FinishMonitor(ctx, m, claimed); ok || err != nil {
			t.Errorf("a probe from before the action still counts: %v, %v", ok, err)
		}
	})
}
