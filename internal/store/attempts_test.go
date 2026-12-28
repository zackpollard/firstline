package store_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// outages is a store with an app to break and actions to try on it.
type outages struct {
	*testing.T
	s      *store.Store
	clk    *clock.Fake
	source domain.Source
	user   domain.User
	app    domain.Component
	checks int
}

func newOutages(t *testing.T, s *store.Store, clk *clock.Fake) *outages {
	o := &outages{T: t, s: s, clk: clk, source: domain.Source{Kind: "kuma", Name: "kuma", Enabled: true}, user: domain.User{Email: "ada@example.com", Name: "Ada", Role: domain.RoleResponder}}
	o.must(s.CreateSource(t.Context(), &o.source, "hash"))
	o.must(s.PutUser(t.Context(), &o.user))
	o.app = o.component("app", nil)
	return o
}

func (o *outages) must(err error) {
	o.Helper()
	if err != nil {
		o.Fatal(err)
	}
}

func (o *outages) runner(name string) *string {
	r := domain.Runner{Name: name, PublicKey: name}
	o.must(o.s.CreateRunner(o.Context(), &r))
	return &r.ID
}

func (o *outages) component(slug string, runner *string, needs ...string) domain.Component {
	c := domain.Component{Slug: slug, Name: slug, RunnerID: runner, DependsOn: needs}
	o.must(o.s.PutComponent(o.Context(), &c))
	return c
}

// start opens an incident with a firing check for each component.
func (o *outages) start(components ...domain.Component) (domain.Incident, []domain.Check) {
	inc := domain.Incident{Title: "Down", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
	for _, c := range components {
		inc.Components = append(inc.Components, domain.IncidentComponent{ComponentID: c.ID, Impact: domain.ImpactOutage, AddedAt: o.clk.Now()})
	}
	o.must(o.s.CreateIncident(o.Context(), &inc))
	var checks []domain.Check
	for _, c := range components {
		o.checks++
		k := domain.Check{SourceID: o.source.ID, ExternalKey: fmt.Sprint(o.checks), Name: c.Slug, ComponentID: &c.ID, State: domain.CheckFiring}
		o.must(o.s.CreateCheck(o.Context(), &k))
		k.IncidentID = &inc.ID
		o.must(o.s.LinkCheck(o.Context(), k.ID, inc.ID))
		o.must(o.s.JoinIncidentCheck(o.Context(), inc.ID, k.ID))
		checks = append(checks, k)
	}
	o.clk.Advance(time.Minute)
	return inc, checks
}

func (o *outages) report(k domain.Check, state domain.CheckState) {
	k.State, k.StateSince = state, o.clk.Now()
	o.must(o.s.ObserveCheck(o.Context(), &k))
}

func (o *outages) recover(inc domain.Incident, k domain.Check) {
	o.report(k, domain.CheckOK)
	o.must(o.s.ClearIncidentCheck(o.Context(), inc.ID, k.ID))
}

func (o *outages) join(inc domain.Incident, k domain.Check) {
	o.report(k, domain.CheckFiring)
	o.must(o.s.JoinIncidentCheck(o.Context(), inc.ID, k.ID))
}

// call records a call that ran just now.
func (o *outages) call(inc domain.Incident, tool, args string, change ...func(*domain.ToolCall)) domain.ToolCall {
	now := o.clk.Now()
	c := domain.ToolCall{IncidentID: &inc.ID, Tool: tool, Class: domain.ClassPlatform, Args: []byte(args), Actor: domain.AgentActor("run"), StartedAt: &now, FinishedAt: &now, Status: domain.CallSucceeded}
	if strings.HasPrefix(tool, "re") {
		c.Class = domain.ClassOperate
	}
	for _, f := range change {
		f(&c)
	}
	o.must(o.s.InsertToolCall(o.Context(), &c))
	return c
}

func (o *outages) says(inc domain.Incident, kind domain.TimelineKind, data string) {
	o.must(o.s.AppendTimeline(o.Context(), &domain.TimelineEntry{IncidentID: inc.ID, Kind: kind, Actor: domain.UserActor(o.user.ID), Title: "-", Data: []byte(data)}))
}

func (o *outages) page(inc domain.Incident, kind domain.PageReasonKind) {
	now := o.clk.Now()
	o.must(o.s.SavePage(o.Context(), domain.Page{}, domain.Page{ID: id.New("page"), IncidentID: inc.ID, Urgency: domain.UrgencyNormal, Status: domain.PageCancelled, Title: "-", CreatedAt: now, EndedAt: &now, Reasons: []domain.PageReason{{Kind: kind, At: now}}}))
}

func (o *outages) want(inc domain.Incident, c domain.ToolCall, outcome, reason string) {
	o.Helper()
	list, err := o.s.Attempts(o.Context(), inc)
	o.must(err)
	for _, a := range list {
		if a.CallID == c.ID {
			if a.Outcome != outcome || !strings.Contains(a.Reason, reason) {
				o.Errorf("got %s (%s), want %s (%s)", a.Outcome, a.Reason, outcome, reason)
			}
			return
		}
	}
	o.Errorf("the action isn't listed: %+v", list)
}

func TestWhatCameOfAnAction(t *testing.T) {
	const min = time.Minute
	for name, test := range map[string]struct {
		do              func(o *outages, inc domain.Incident, k domain.Check, exec storetest.Exec)
		outcome, reason string
	}{
		"recovers": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "helped", "recovered"},
		"nothing yet": {func(o *outages, _ domain.Incident, _ domain.Check, _ storetest.Exec) { o.clk.Advance(9 * min) }, "unclear", "No recovery"},
		"never recovers": {func(o *outages, _ domain.Incident, _ domain.Check, _ storetest.Exec) {
			o.clk.Advance(10 * min)
		}, "didn't help", "ten minutes"},
		"fails again": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.clk.Advance(min)
			o.join(inc, k)
		}, "didn't help", "failed again"},

		// Ingestion rejects a report that is older than the last one, but keeps its alert.
		"late recovery that was rejected": {func(o *outages, _ domain.Incident, k domain.Check, exec storetest.Exec) {
			o.clk.Advance(min)
			alert(exec, k, "ok", o.clk.Now(), o.clk.Now().Add(min))
			o.clk.Advance(11 * min)
		}, "didn't help", "ten minutes"},
		"late failure that was rejected": {func(o *outages, inc domain.Incident, k domain.Check, exec storetest.Exec) {
			o.clk.Advance(2 * min)
			o.recover(inc, k)
			alert(exec, k, "firing", o.clk.Now().Add(-min), o.clk.Now().Add(min))
			o.clk.Advance(11 * min)
		}, "helped", "recovered"},
		// Correlation only looks now and then, and a report can take a while to arrive.
		"fails again and recovers before anything looks": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.report(k, domain.CheckOK)
			o.clk.Advance(min)
			o.report(k, domain.CheckFiring)
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "didn't help", "failed again"},
		"failed again in time, reported after": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			again := o.clk.Now().Add(min)
			o.clk.Advance(20 * min)
			k.State, k.StateSince = domain.CheckFiring, again
			o.must(o.s.ObserveCheck(o.Context(), &k))
			o.must(o.s.JoinIncidentCheck(o.Context(), inc.ID, k.ID))
		}, "didn't help", "failed again"},
		"fails again long after": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.clk.Advance(20 * min)
			o.join(inc, k)
		}, "helped", "recovered"},
		"reopened when it fails again": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.must(o.s.UnlinkChecks(o.Context(), inc.ID))
			o.clk.Advance(min)
			k.IncidentID = nil
			o.report(k, domain.CheckFiring)
			o.clk.Advance(20 * min)
			o.must(o.s.JoinIncidentCheck(o.Context(), inc.ID, k.ID))
		}, "didn't help", "failed again"},
		"recovered before it started, reported after": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			k.State, k.StateSince = domain.CheckOK, o.clk.Now().Add(-min/2)
			o.must(o.s.ObserveCheck(o.Context(), &k))
			o.clk.Advance(min)
			o.must(o.s.ClearIncidentCheck(o.Context(), inc.ID, k.ID))
		}, "unclear", "No active checks"},

		// A check leaves for other reasons than a recovery.
		"muted": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.ClearIncidentCheck(o.Context(), inc.ID, k.ID))
		}, "unclear", "without recovering"},
		"no longer watched": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.MarkCheckUnknown(o.Context(), k.ID, o.clk.Now()))
			o.must(o.s.ClearIncidentCheck(o.Context(), inc.ID, k.ID))
		}, "unclear", "without recovering"},
		// Being back in the incident doesn't mean that it failed again.
		"muted for a while": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.ClearIncidentCheck(o.Context(), inc.ID, k.ID))
			o.clk.Advance(min)
			o.must(o.s.JoinIncidentCheck(o.Context(), inc.ID, k.ID))
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "helped", "recovered"},
		"muted for a while and never recovers": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.ClearIncidentCheck(o.Context(), inc.ID, k.ID))
			o.clk.Advance(min)
			o.must(o.s.JoinIncidentCheck(o.Context(), inc.ID, k.ID))
			o.clk.Advance(9 * min)
		}, "didn't help", "ten minutes"},
		"deleted while it was failing": {func(o *outages, _ domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.DeleteCheck(o.Context(), k.ID))
			o.clk.Advance(20 * min)
		}, "unclear", "without recovering"},
		"its source deleted": {func(o *outages, _ domain.Incident, _ domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.DeleteSource(o.Context(), o.source.ID))
			o.clk.Advance(20 * min)
		}, "unclear", "without recovering"},
		"deleted after it recovered": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.must(o.s.DeleteCheck(o.Context(), k.ID))
		}, "helped", "recovered"},
		"marked as incorrect": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.MarkCheckUnknown(o.Context(), k.ID, o.clk.Now()))
			o.must(o.s.UnlinkChecks(o.Context(), inc.ID))
		}, "unclear", "without recovering"},
		"resolved with the recovery": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.report(k, domain.CheckOK)
			o.must(o.s.UnlinkChecks(o.Context(), inc.ID))
		}, "helped", "recovered"},

		// Anything else that could have fixed it takes the credit away.
		"another fix proposed first": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.call(inc, "propose_fix", `{}`)
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "unclear", "wanted another fix"},
		"another action waiting for approval": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.call(inc, "restart", `{}`, func(c *domain.ToolCall) {
				c.Status, c.StartedAt, c.FinishedAt = domain.CallPendingApproval, nil, nil
			})
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "unclear", "wanted another fix"},
		"a person paged first": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.page(inc, domain.ReasonRequested)
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "unclear", "was paged"},
		"a person took the page first": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.says(inc, domain.TimelinePage, `{}`)
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "unclear", "A person"},
		"handed back to Firstline": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.says(inc, domain.TimelineOwner, `{"from":"user","to":"agent"}`)
			o.recover(inc, k)
		}, "helped", "recovered"},
		"seen not to work": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.call(inc, "add_note", `{"action_failed":true,"title":"Still down"}`)
			o.clk.Advance(min)
			o.recover(inc, k)
		}, "didn't help", "didn't work"},
		"an ordinary note": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.call(inc, "add_note", `{"title":"The action_failed. It didn't help."}`)
			o.recover(inc, k)
		}, "helped", "recovered"},
		"page for its own approval": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.page(inc, domain.ReasonApproval)
			o.recover(inc, k)
		}, "helped", "recovered"},
		// Nobody fixed it, so the action didn't either.
		"a person paged and no recovery": {func(o *outages, inc domain.Incident, _ domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.page(inc, domain.ReasonRequested)
			o.call(inc, "propose_fix", `{}`)
			o.clk.Advance(11 * min)
		}, "didn't help", "ten minutes"},
		// A lasting fix is often proposed once a restart has worked.
		"a fix proposed after": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.clk.Advance(min)
			o.call(inc, "propose_fix", `{}`)
		}, "helped", "recovered"},
		"a fix proposed, then it fails again": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.clk.Advance(min)
			o.call(inc, "propose_fix", `{}`)
			o.clk.Advance(min)
			o.join(inc, k)
		}, "didn't help", "failed again"},
		"another action, then it fails again": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.recover(inc, k)
			o.clk.Advance(min)
			o.call(inc, "restart", `{}`)
			o.clk.Advance(min)
			o.join(inc, k)
		}, "unclear", "Another action"},
		"a change at the last moment": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(10 * min)
			o.must(o.s.InsertChange(o.Context(), &domain.Change{Kind: "deploy", Components: []string{"app"}, OccurredAt: o.clk.Now()}))
			o.recover(inc, k)
		}, "unclear", "A change"},
		"a change behind a hundred others": {func(o *outages, inc domain.Incident, k domain.Check, _ storetest.Exec) {
			o.clk.Advance(min)
			o.must(o.s.InsertChange(o.Context(), &domain.Change{Kind: "deploy", Components: []string{"app"}}))
			o.recover(inc, k)
			o.clk.Advance(min)
			for range 100 {
				o.must(o.s.InsertChange(o.Context(), &domain.Change{Kind: "deploy", Components: []string{"other"}}))
			}
		}, "unclear", "A change"},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec) {
				o := newOutages(t, s, clk)
				inc, checks := o.start(o.app)
				c := o.call(inc, "restart", `{}`)
				test.do(o, inc, checks[0], exec)
				o.want(inc, c, test.outcome, test.reason)
				list, err := s.Attempts(t.Context(), inc)
				o.must(err)
				if list[0].Undecided != (name == "nothing yet") {
					t.Error("a check can only still come back within ten minutes")
				}
			})
		})
	}
}

func alert(exec storetest.Exec, k domain.Check, state string, occurred, received time.Time) {
	exec(`INSERT INTO alerts (id, source_id, check_id, idempotency_key, state, title, occurred_at, received_at) VALUES (?, ?, ?, 'late', ?, '-', ?, ?)`,
		"alt_late", k.SourceID, k.ID, state, occurred.UnixMilli(), received.UnixMilli())
}

// The time a check spent in an incident before says nothing about an action that starts as it's back.
func TestACheckThatIsBackAsAnActionStarts(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, checks := o.start(o.app)
		o.recover(inc, checks[0])
		o.join(inc, checks[0])
		c := o.call(inc, "restart", `{}`)
		clk.Advance(time.Minute)
		o.want(inc, c, "unclear", "No recovery")
		clk.Advance(10 * time.Minute)
		o.want(inc, c, "didn't help", "ten minutes")
	})
}

// While it's muted a check doesn't count, whatever it reports, so no action was about it.
func TestAnActionWhileACheckIsMuted(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		for name, reports := range map[string][]domain.CheckState{"fails all along": nil, "fails again": {domain.CheckOK, domain.CheckFiring}} {
			o := &outages{T: t, s: s, clk: clk, source: domain.Source{Kind: "kuma", Name: name, Enabled: true}}
			o.must(s.CreateSource(t.Context(), &o.source, name))
			inc, checks := o.start(o.component(strings.ReplaceAll(name, " ", "-"), nil))
			k := checks[0]
			mute := func(muted bool) {
				k.Muted = muted
				o.must(s.ConfigureCheck(t.Context(), &k))
			}
			mute(true)
			o.must(s.ClearIncidentCheck(t.Context(), inc.ID, k.ID))
			for _, state := range reports {
				clk.Advance(time.Minute)
				o.report(k, state)
			}
			clk.Advance(time.Minute)
			during := o.call(inc, "restart", `{}`)
			clk.Advance(time.Minute)
			mute(false)
			o.must(s.JoinIncidentCheck(t.Context(), inc.ID, k.ID))
			after := o.call(inc, "restart", `{}`)
			clk.Advance(20 * time.Minute)
			o.want(inc, during, "unclear", "No active checks")
			o.want(inc, after, "didn't help", "ten minutes")
		}
	})
}

// What ran before a check or its component moved is still about where it was then.
func TestAttemptsKeepTheRunnerOfTheirTime(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		a, b := o.runner("host-a"), o.runner("host-b")
		on := func(runner *string) func(*domain.ToolCall) { return func(c *domain.ToolCall) { c.RunnerID = runner } }
		web, database := o.component("web", a), o.component("database", b)
		for name, move := range map[string]func(k domain.Check){
			"the check": func(k domain.Check) {
				k.ComponentID = &database.ID
				o.must(s.ConfigureCheck(t.Context(), &k))
			},
			"the component": func(domain.Check) {
				moved := web
				moved.RunnerID = b
				o.must(s.PutComponent(t.Context(), &moved))
			},
		} {
			o.must(s.PutComponent(t.Context(), &web))
			inc, checks := o.start(web)
			first := o.call(inc, "restart", `{}`, on(a))
			clk.Advance(11 * time.Minute)
			o.want(inc, first, "didn't help", "ten minutes")
			move(checks[0])
			o.want(inc, first, "didn't help", "ten minutes")
			if failed, err := s.JustFailed(t.Context(), inc, first); err != nil || !failed {
				t.Errorf("%s moved, and it could run again without asking: %v", name, err)
			}
			clk.Advance(time.Minute)
			there := o.call(inc, "restart", `{}`, on(b))
			gone := o.call(inc, "restart", `{}`, on(a))
			clk.Advance(11 * time.Minute)
			o.want(inc, there, "didn't help", "ten minutes")
			o.want(inc, gone, "unclear", "No active checks")

			// Long after it's over, too.
			o.must(s.UnlinkChecks(t.Context(), inc.ID))
			o.must(s.PutComponent(t.Context(), &domain.Component{ID: database.ID, Slug: database.Slug, Name: database.Name, RunnerID: a}))
			o.want(inc, there, "didn't help", "ten minutes")
			o.must(s.PutComponent(t.Context(), &database))
		}
	})
}

func TestAnActionAfterItsComponentLostItsRunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		a, b := o.runner("host-a"), o.runner("host-b")
		inc, _ := o.start(o.component("web", a))
		o.must(s.DeleteRunner(t.Context(), *a))
		clk.Advance(time.Minute)
		c := o.call(inc, "restart", `{}`, func(c *domain.ToolCall) { c.RunnerID = b })
		clk.Advance(11 * time.Minute)
		o.want(inc, c, "didn't help", "ten minutes")
	})
}

// A check that's gone may still have been failing.
func TestADeletedCheckDidNotRecover(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, checks := o.start(o.app, o.component("mail", nil), o.component("web", nil))
		recovered := func(want bool) {
			t.Helper()
			if got, err := s.ChecksRecovered(t.Context(), inc.ID); err != nil || got != want {
				t.Errorf("recovered: %t, %v", got, err)
			}
		}
		o.recover(inc, checks[0])
		o.recover(inc, checks[1])
		o.must(s.DeleteCheck(t.Context(), checks[1].ID)) // this one had
		recovered(false)
		o.recover(inc, checks[2])
		recovered(true)
		o.join(inc, checks[2])
		clk.Advance(time.Minute)
		o.must(s.DeleteCheck(t.Context(), checks[2].ID))
		recovered(false)
	})
}

// Two approved actions can start in the same millisecond. The last one is the one that's asked about.
func TestTheLastOfTwoActionsAtOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, _ := o.start(o.app)
		at := clk.Now().Add(time.Second)
		together := func(c *domain.ToolCall) { c.StartedAt, c.FinishedAt = &at, &at }
		first := o.call(inc, "restart", `{"container":"app"}`, together)
		clk.Advance(time.Millisecond)
		second := o.call(inc, "restart", `{"container":"database"}`, together)
		clk.Advance(time.Minute)
		o.call(inc, "add_note", `{"action_failed":true}`)
		o.want(inc, second, "didn't help", "didn't work")
		for _, c := range []domain.ToolCall{first, second} {
			if failed, err := s.JustFailed(t.Context(), inc, c); err != nil || failed != (c.ID == second.ID) {
				t.Errorf("%s just failed: %t, %v", c.Args, failed, err)
			}
		}
	})
}

// A check can go up and down for days, and every report waits for the ones before it.
func TestACheckThatFlapsForDaysStaysQuick(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec) {
		o := newOutages(t, s, clk)
		inc, checks := o.start(o.app)
		k := checks[0]
		reports := func() time.Duration {
			best := time.Hour
			for range 20 {
				k.State = map[domain.CheckState]domain.CheckState{domain.CheckOK: domain.CheckFiring, domain.CheckFiring: domain.CheckOK}[k.State]
				k.StateSince = clk.Advance(time.Second)
				start := time.Now()
				o.must(s.ObserveCheck(t.Context(), &k))
				best = min(best, time.Since(start))
			}
			return best
		}
		few := reports()
		exec(`INSERT INTO incident_check_states (incident_id, check_id, state, at) WITH RECURSIVE n(v) AS (SELECT 1 UNION ALL SELECT v + 1 FROM n WHERE v < 200000)
			SELECT ?, ?, 'ok', v FROM n`, inc.ID, k.ID)
		if many := reports(); many > 5*few+2*time.Millisecond {
			t.Errorf("a report takes %v after 200,000 others, and %v at first", many, few)
		}
	})
}

func TestALostResultStaysInTheHistory(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, checks := o.start(o.app)
		lost := o.call(inc, "restart", `{}`, func(c *domain.ToolCall) { c.Status, c.Ran = domain.CallFailed, domain.RanUnknown })
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		o.want(inc, lost, "unclear", "result was lost")
		o.call(inc, "add_note", `{"action_failed":true,"title":"Still broken"}`)
		o.want(inc, lost, "didn't help", "didn't work")
		if failed, err := s.JustFailed(t.Context(), inc, lost); err != nil || !failed {
			t.Errorf("it could run again without asking: %v", err)
		}
		o.must(s.CorrectOutcome(t.Context(), lost.ID, "helped"))
		o.want(inc, lost, "helped", "Corrected by a person")

		running := o.call(inc, "restart", `{}`, func(c *domain.ToolCall) { c.Status, c.FinishedAt = domain.CallRunning, nil })
		list, err := s.Attempts(t.Context(), inc)
		o.must(err)
		if len(list) != 1 {
			t.Errorf("a running action has an outcome: %+v", list)
		}
		if s.CorrectOutcome(t.Context(), running.ID, "helped") == nil {
			t.Error("corrected an action that's still running")
		}
	})
}

func TestActionsOnTwoRunners(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		a, b := o.runner("host-a"), o.runner("host-b")
		on := func(runner *string) func(*domain.ToolCall) { return func(c *domain.ToolCall) { c.RunnerID = runner } }
		web := o.component("web", a)
		database := o.component("database", b)
		inc, checks := o.start(web, database)
		first := o.call(inc, "restart", `{"container":"web"}`, on(a))
		clk.Advance(time.Minute)
		second := o.call(inc, "restart", `{"container":"database"}`, on(b))
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		o.want(inc, first, "helped", "recovered")
		clk.Advance(10 * time.Minute)
		o.want(inc, second, "didn't help", "ten minutes")

		// Nor does one that only waits for approval, or never gets it.
		inc, checks = o.start(web, database)
		first = o.call(inc, "restart", `{"container":"web"}`, on(a))
		clk.Advance(time.Minute)
		o.call(inc, "restart", `{"container":"database"}`, on(b), func(c *domain.ToolCall) {
			c.Status, c.StartedAt, c.FinishedAt = domain.CallPendingApproval, nil, nil
		})
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		o.want(inc, first, "helped", "recovered")

		// Fixing the database may be what brings back an app that needs it.
		site := o.component("site", a, database.ID)
		inc, checks = o.start(site, database)
		first = o.call(inc, "restart", `{"container":"site"}`, on(a))
		clk.Advance(time.Minute)
		o.call(inc, "restart", `{"container":"database"}`, on(b))
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		o.want(inc, first, "unclear", "Another action")
	})
}

// What an attempt did is told with its arguments, and one of them can hold a key that only its name gives away.
func TestAnAttemptKeepsNamedSecrets(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, _ := o.start(o.app)
		o.call(inc, "storage__grow_volume", `{"volume":"photos","headers":{"Authorization":"plantedopaquevalue"}}`, func(c *domain.ToolCall) { c.Class = domain.ClassWrite })
		clk.Advance(11 * time.Minute)
		list, err := s.Attempts(t.Context(), inc)
		o.must(err)
		if len(list) != 1 || list[0].Action != "storage__grow_volume headers: {\"Authorization\":\"[redacted]\"}\nvolume: \"photos\"" {
			t.Errorf("%+v", list)
		}
	})
}

func TestWhatExactlyThisCallDidBefore(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		tried := func(inc domain.Incident, args string) string {
			t.Helper()
			list, err := s.Tried(t.Context(), domain.ToolCall{IncidentID: &inc.ID, Tool: "restart", Args: []byte(args)})
			o.must(err)
			return store.TriedBefore(list)
		}
		const same, other = `{"name":"app","password":"one"}`, `{"name":"app","password":"two"}`
		var want []string
		var inc domain.Incident
		for range 2 {
			inc, _ = o.start(o.app)
			for range 2 {
				at := clk.Now()
				o.call(inc, "restart", same)
				clk.Advance(11 * time.Minute)
				want = append(want, fmt.Sprintf("%s, didn't help (#%d)", at.UTC().Format("2 Jan 2006 15:04 UTC"), inc.Number))
			}
			if inc.Number == 1 {
				inc.Status = domain.IncidentResolved
				o.must(s.UpdateIncident(t.Context(), &inc))
			}
		}
		// Newest first, three at most, from this incident and from the one before.
		if got := tried(inc, same); got != "Tried before: "+want[3]+"\nBefore that: "+want[2]+"\nBefore that: "+want[1] {
			t.Error(got)
		}
		if got := tried(inc, other); got != "" {
			t.Errorf("got %q for another call that only looks the same", got)
		}
	})
}

// What's stored with a named request changes with its settings, and what was asked doesn't.
func TestAnAttemptOfARequestOutlivesItsSettings(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		stored := func(queue, version string) string {
			return fmt.Sprintf(`{"_request":"POST https://jobs.example/","_version":%q,"queue":%q}`, version, queue)
		}
		inc, checks := o.start(o.app)
		first := o.call(inc, "request_retry", stored("mail", "1"))
		o.clk.Advance(10 * time.Minute)
		o.want(inc, first, "didn't help", "ten minutes")

		for args, want := range map[string]bool{stored("mail", "2"): true, stored("images", "1"): false} {
			failed, err := o.s.JustFailed(o.Context(), inc, domain.ToolCall{Tool: "request_retry", Args: []byte(args)})
			o.must(err)
			if failed != want {
				o.Errorf("%s: just failed: %v", args, failed)
			}
		}
		o.recover(inc, checks[0])
		list, err := o.s.Attempts(o.Context(), inc)
		o.must(err)
		if len(list) != 1 || strings.Contains(list[0].Action, "https://") || !strings.Contains(list[0].Action, "mail") {
			o.Errorf("%+v", list)
		}
	})
}

// The approval path asks this, so it must not get slower with every action that ran before.
func TestPreviousAttemptsTakeAFewQueries(t *testing.T) {
	clk := clock.NewFake(storetest.Start)
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := store.Open(t.Context(), "sqlite://"+path, clk)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	o := newOutages(t, s, clk)
	for range 10 {
		inc, checks := o.start(o.app)
		for range 10 {
			o.call(inc, "restart", `{}`)
		}
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		inc.Status = domain.IncidentResolved
		o.must(s.UpdateIncident(t.Context(), &inc))
	}
	next, _ := o.start(o.app)
	queries := s.CountQueriesForTest(path)
	history, err := s.PreviousAttempts(t.Context(), next)
	if err != nil || strings.Count(history, "\n") != 7 {
		t.Fatal(history, err)
	}
	if n := queries.Load(); n > 12 {
		t.Errorf("it took %d queries", n)
	}
	before := queries.Load()
	list, err := s.Tried(t.Context(), domain.ToolCall{IncidentID: &next.ID, Tool: "restart", Args: []byte(`{}`)})
	if err != nil || len(list) != 3 {
		t.Fatal(list, err)
	}
	if n := queries.Load() - before; n > 14 {
		t.Errorf("approving it took %d queries", n)
	}
}

// An upgrade can come in the middle of an incident. What its checks did until then only counts as
// far as it's certain. The times are in milliseconds, with a minute between them.
func TestAttemptsAcrossTheUpgrade(t *testing.T) {
	upgraded(t, `
 INSERT INTO sources(id,kind,name,token_hash,created_at,updated_at) VALUES('src','kuma','kuma','hash',1,1);
 INSERT INTO runners(id,name,public_key,created_at) VALUES('rnr_1','host-a','a',1),('rnr_2','host-b','b',1);
 INSERT INTO components(id,slug,name,runner_id,status_since,created_at,updated_at) VALUES('cmp_1','app','App','rnr_1',1,1,1);
 INSERT INTO incidents(id,number,title,status,severity,opened_at,active_since,updated_at) VALUES
  ('recovered',1,'','monitoring','major',1,1,1),('unsure',2,'','monitoring','major',1,1,1),('failing',3,'','investigating','major',1,1,1),
  ('waiting',4,'','investigating','major',1,1,1),('unwatched',5,'','investigating','major',1,1,1);
 INSERT INTO checks(id,source_id,external_key,name,state,state_since,incident_id,last_seen_at,created_at) VALUES
  ('chk_1','src','1','','ok',120000,'recovered',1,1),('chk_2','src','2','','firing',300000,'unsure',1,1),('chk_3','src','3','','firing',1,'failing',1,1),
  ('chk_4','src','4','','ok',120000,'waiting',1,1),('chk_5','src','5','','unknown',120000,'unwatched',1,1);
 INSERT INTO incident_checks(incident_id,check_id,joined_at,cleared_at) VALUES('recovered','chk_1',1,180000),('unsure','chk_2',1,180000),('failing','chk_3',1,NULL),
  ('waiting','chk_4',1,NULL),('unwatched','chk_5',1,NULL);
 INSERT INTO tool_calls(id,incident_id,actor_kind,tool,class,args,decision,status,ran,requested_at,started_at,finished_at) VALUES
  ('call_1','recovered','agent','restart','operate','{}','allow','succeeded','yes',60000,60000,60000),
  ('call_2','unsure','agent','restart','operate','{}','allow','succeeded','yes',60000,60000,60000),
  ('call_3','failing','agent','restart','operate','{}','allow','succeeded','yes',60000,60000,60000),
  ('call_4','waiting','agent','restart','operate','{}','allow','succeeded','yes',60000,60000,60000),
  ('call_5','waiting','agent','restart','operate','{"later":true}','allow','succeeded','yes',180000,180000,180000),
  ('call_6','unwatched','agent','restart','operate','{}','allow','succeeded','yes',180000,180000,180000);
 UPDATE incident_checks SET counted_component='cmp_1' WHERE incident_id='failing';
 INSERT INTO tool_calls(id,incident_id,actor_kind,tool,class,args,decision,status,ran,requested_at,started_at,finished_at,runner_id) VALUES
  ('call_7','failing','agent','restart','operate','{}','allow','succeeded','yes',60000,60000,60000,'rnr_1'),
  ('call_8','failing','agent','restart','operate','{}','allow','succeeded','yes',60000,60000,60000,'rnr_2');`, func(t *testing.T, s *store.Store) {
		o := &outages{T: t, s: s}
		want := func(incident, call, outcome, reason string) {
			t.Helper()
			o.want(domain.Incident{ID: incident}, domain.ToolCall{ID: call}, outcome, reason)
		}
		want("recovered", "call_1", "helped", "recovered")
		want("unsure", "call_2", "unclear", "without recovering")
		want("failing", "call_3", "didn't help", "ten minutes")
		want("failing", "call_7", "didn't help", "ten minutes")
		want("failing", "call_8", "unclear", "No active checks") // on another runner

		k, err := s.Check(t.Context(), "chk_1")
		o.must(err)
		k.State, k.StateSince = domain.CheckFiring, time.UnixMilli(240000)
		o.must(s.ObserveCheck(t.Context(), &k))
		o.must(s.JoinIncidentCheck(t.Context(), "recovered", k.ID))
		want("recovered", "call_1", "didn't help", "failed again")

		// These had changed, but nothing had looked at them yet.
		for id, incident := range map[string]string{"chk_4": "waiting", "chk_5": "unwatched"} {
			k, err := s.Check(t.Context(), id)
			o.must(err)
			k.State, k.StateSince = domain.CheckFiring, time.UnixMilli(240000)
			o.must(s.ObserveCheck(t.Context(), &k))
			o.must(s.JoinIncidentCheck(t.Context(), incident, k.ID))
		}
		want("waiting", "call_4", "unclear", "Another action ran")
		want("waiting", "call_5", "unclear", "No active checks")
		want("unwatched", "call_6", "unclear", "No active checks")
	})
}
