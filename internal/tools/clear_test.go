package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/correlate"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
)

const look = `{"runner":"web-1","container":"monitoring"}`

// alarms is env with a tool that raises alarms, and with everything that follows from them for real.
type alarms struct {
	*env
	sink   *ingest.Service
	engine *correlate.Engine
	source domain.Source
	photos *domain.Component
}

// alarmed runs a test on an incident that an alarm about Photos opened ten minutes ago. The responder
// works on it and hasn't looked at anything.
func alarmed(t *testing.T, fn func(t *testing.T, a *alarms)) {
	t.Helper()
	each(t, func(t *testing.T, e *env) {
		e.resolve() // the one that every test starts with
		projector := status.New(status.Deps{Store: e.s, Publisher: e.Publisher, Settings: e.settings, Clock: e.clk, Log: e.Log})
		incidents := incident.New(incident.Deps{Store: e.s, Publisher: e.Publisher, Projector: projector, Settings: e.settings, Clock: e.clk, Log: e.Log})
		e.Incidents = incidents
		a := &alarms{env: e, photos: e.addComponent("photos", true), source: domain.Source{Kind: "netdata", Name: "Monitoring", Enabled: true},
			sink:   ingest.New(ingest.Deps{Store: e.s, Publisher: e.Publisher, Projector: projector, Settings: e.settings, Clock: e.clk, Log: e.Log}),
			engine: correlate.New(correlate.Deps{Store: e.s, Incidents: incidents, Projector: projector, Settings: e.settings, Publisher: e.Publisher, Clock: e.clk, Log: e.Log})}
		must(t, e.s.CreateSource(bg, &a.source, "hash"))
		must(t, e.s.ReplaceCheckRules(bg, []domain.CheckRule{{MatchName: "photos*", ComponentID: &a.photos.ID}}))
		a.says("photos-web", domain.CheckFiring)
		a.passes(2 * time.Minute)
		opened, err := e.s.Incident(bg, *a.check("photos-web").IncidentID)
		must(t, err)
		e.incident = &opened
		e.startRun()
		a.passes(8 * time.Minute)
		fn(t, a)
	})
}

// says has the source report a state, as of now.
func (a *alarms) says(key string, state domain.CheckState) {
	a.t.Helper()
	a.saysOf(key, state, a.clk.Now())
}

func (a *alarms) saysOf(key string, state domain.CheckState, at time.Time) {
	a.t.Helper()
	must(a.t, a.sink.Record(bg, a.source.ID, "{}", []domain.Signal{{ExternalKey: key, Name: key, State: state, Summary: key + " is " + string(state), OccurredAt: at}}))
}

func (a *alarms) check(key string) domain.Check {
	a.t.Helper()
	c, err := a.s.CheckByKey(bg, a.source.ID, key)
	must(a.t, err)
	return c
}

// passes lets time go by, and then the correlator look.
func (a *alarms) passes(d time.Duration) {
	a.t.Helper()
	a.later(d)
	_, err := a.engine.Tick(bg)
	must(a.t, err)
}

func (a *alarms) looks() {
	a.t.Helper()
	a.call(a.agent(), "docker_logs", look, domain.CallSucceeded)
}

func (a *alarms) args(key string) string {
	return `{"check":"` + a.check(key).ID + `","evidence":"The log of monitoring says that photos-web was removed at 11:58, and it lists no alarm now."}`
}

func (a *alarms) clears(key string, says ...string) core.ToolOutcome {
	a.t.Helper()
	out := a.call(a.agent(), clearCheck, a.args(key), domain.CallSucceeded)
	if out.Untrusted {
		a.t.Error("Firstline's own answer counts as data")
	}
	wants(a.t, out.Output, append(says, "The check is cleared.")...)
	return out
}

// cannot checks that a clear is refused, and changes nothing.
func (a *alarms) cannot(key string, why ...string) {
	a.t.Helper()
	before, version := a.check(key), a.current().Version
	out := a.call(a.agent(), clearCheck, a.args(key), domain.CallFailed)
	if out.Untrusted {
		a.t.Error("Firstline's own answer counts as data")
	}
	wants(a.t, out.Output, why...)
	if after := a.check(key); after.State != before.State || !after.StateSince.Equal(before.StateSince) || a.current().Version != version {
		a.t.Errorf("it changed something: %+v", after)
	}
}

func (a *alarms) stands(want domain.IncidentStatus) domain.Incident {
	a.t.Helper()
	i := a.current()
	if i.Status != want {
		a.t.Fatalf("the incident is %s, want %s", i.Status, want)
	}
	return i
}

// rests has the run wait, so that the incident may resolve by itself.
func (a *alarms) rests() {
	a.exec(`UPDATE responder_runs SET status = 'waiting' WHERE id = ?`, a.run.ID)
}

func (a *alarms) endRuns(incidentID string) {
	a.exec(`UPDATE responder_runs SET status = 'done', token_hash = NULL, ended_at = ? WHERE incident_id = ? AND ended_at IS NULL`, a.clk.Now().UnixMilli(), incidentID)
}

// record is everything that the incident says, in private and in public.
func (a *alarms) record() string {
	a.t.Helper()
	entries, err := a.s.Timeline(bg, a.incident.ID, 0, 100)
	must(a.t, err)
	updates, err := a.s.IncidentUpdates(bg, a.incident.ID)
	must(a.t, err)
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s %s: %s | %s\n", e.Kind, e.Actor.Kind, e.Title, e.Body)
	}
	for _, u := range updates {
		b.WriteString("public: " + u.Body + "\n")
	}
	return b.String()
}

// The whole way: a source raises an alarm and forgets it, the responder looks and clears it, and the
// incident ends without a person.
func TestClearingAForgottenCheck(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		a.stands(domain.IncidentTriggered)
		a.looks()
		a.clears("photos-web", "so the incident resolves by itself soon")
		if c := a.check("photos-web"); c.State != domain.CheckUnknown || !c.StateSince.Equal(a.clk.Now()) || c.BadSince != nil {
			t.Errorf("the check is %+v", c)
		}
		i := a.stands(domain.IncidentMonitoring)
		if i.StableSince == nil || i.Components[0].Impact != domain.ImpactNone {
			t.Errorf("%+v", i)
		}
		if c, err := a.s.Component(bg, a.photos.ID); err != nil || c.Status != domain.StatusOperational {
			t.Error(c.Status, err)
		}
		seen := read[object](a.env, a.agent(), "get_incident", ``)["components"].([]any)[0].(object)
		if _, recovered := seen["recovered"]; recovered || seen["impact"] != "none" {
			t.Error("it says that Photos recovered:", seen)
		}
		a.rests()
		a.passes(4 * time.Minute)
		a.stands(domain.IncidentMonitoring)
		a.passes(time.Minute)
		a.stands(domain.IncidentResolved)

		record := a.record()
		wants(t, record, "recovery agent: The responder cleared the check “photos-web” | The log of monitoring says that photos-web was removed at 11:58",
			"public: We don't see the problem any more.", "public: This is resolved.")
		if n := strings.Count(record, "cleared the check"); n != 1 || strings.Contains(record, "recovered") {
			t.Errorf("%d entries about it in:\n%s", n, record)
		}
		attached, err := a.s.IncidentChecks(bg, i.ID)
		must(t, err)
		if len(attached) != 1 || attached[0].ClearedAt == nil {
			t.Errorf("%+v", attached)
		}
	})
}

func TestClearingThenResolving(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		const done = `{"summary":"The alarm was a false one.","public_update":"All is well."}`
		out := a.call(a.agent(), "resolve_incident", done, domain.CallFailed)
		wants(t, out.Output, "It can't be resolved while checks are firing:", "\n- photos-web\n", "look at the source and use clear_check")
		if out.Untrusted || !strings.Contains(out.Output, `<untrusted source="checks">`) {
			t.Errorf("only the names are data: %+v", out)
		}
		a.looks()
		a.clears("photos-web")
		a.call(a.agent(), "resolve_incident", done, domain.CallSucceeded)
		if i := a.stands(domain.IncidentResolved); i.Summary != "The alarm was a false one." {
			t.Error(i.Summary)
		}
	})
}

// Firstline looks at its own monitors, so there's no point in telling the responder about clear_check.
func TestResolvingWithOurOwnCheckFiring(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		a.looks()
		a.clears("photos-web")
		a.watching("front page")
		out := a.call(a.agent(), "resolve_incident", `{"summary":"Done.","public_update":"All is well."}`, domain.CallFailed)
		wants(t, out.Output, "it can't be resolved while checks are firing: front page")
		if strings.Contains(out.Output, clearCheck) {
			t.Error(out.Output)
		}
	})
}

func TestWhatMayBeCleared(t *testing.T) {
	for name, test := range map[string]func(t *testing.T, a *alarms){
		"no such check": func(_ *testing.T, a *alarms) {
			a.fails(clearCheck, `{"check":"chk_nothing","evidence":"Gone."}`, "no check with that ID on this incident", false)
		},
		"a check of another incident": func(t *testing.T, a *alarms) {
			a.says("mail", domain.CheckFiring)
			a.passes(10 * time.Minute)
			if id := a.check("mail").IncidentID; id == nil || *id == a.incident.ID {
				t.Fatal("mail has no incident of its own")
			}
			a.looks()
			a.cannot("mail", "no check with that ID on this incident")
		},
		"a check without an incident": func(_ *testing.T, a *alarms) {
			a.says("mail", domain.CheckFiring)
			a.later(10 * time.Minute)
			a.looks()
			a.cannot("mail", "no check with that ID on this incident")
		},
		"recovered": func(_ *testing.T, a *alarms) {
			a.looks()
			a.says("photos-web", domain.CheckOK)
			a.later(time.Minute)
			a.cannot("photos-web", "This check has recovered already. Its source said so at 20 Dec 12:10:00 UTC")
		},
		"muted": func(t *testing.T, a *alarms) {
			a.looks()
			c := a.check("photos-web")
			c.Muted = true
			must(t, a.s.ConfigureCheck(bg, &c))
			a.cannot("photos-web", "This check doesn't count now")
		},
		"our own monitor": func(t *testing.T, a *alarms) {
			m := a.watching("front page")
			a.later(10 * time.Minute)
			a.looks()
			a.fails(clearCheck, `{"check":"`+m.CheckID+`","evidence":"It works."}`, "Firstline looks at this one itself", false)
			if c, err := a.s.Check(bg, m.CheckID); err != nil || c.State != domain.CheckFiring {
				t.Error(c.State, err)
			}
		},
		"reported just now": func(_ *testing.T, a *alarms) {
			a.says("photos-web", domain.CheckFiring)
			a.later(4*time.Minute + 59*time.Second)
			a.looks()
			a.cannot("photos-web", "Its source still reported it at 20 Dec 12:10:00 UTC", "by 20 Dec 12:15:00 UTC", "schedule_followup")
			a.later(time.Second)
			a.clears("photos-web")
		},
		// It says since when it's so, and that's the same each time.
		"the same report again": func(_ *testing.T, a *alarms) {
			a.saysOf("photos-web", domain.CheckFiring, a.clk.Now().Add(-10*time.Minute))
			a.later(time.Minute)
			a.looks()
			a.cannot("photos-web", "Its source still reported it at 20 Dec 12:10:00 UTC")
		},
		"a report that was held up": func(_ *testing.T, a *alarms) {
			a.saysOf("photos-web", domain.CheckFiring, a.clk.Now().Add(-9*time.Minute))
			a.later(time.Minute)
			a.looks()
			a.cannot("photos-web", "Its source still reported it at 20 Dec 12:10:00 UTC")
		},
		// Two senders can have the same alarm, each with its own time.
		"an older report again": func(_ *testing.T, a *alarms) {
			first := a.check("photos-web").StateSince
			a.saysOf("photos-web", domain.CheckFiring, a.clk.Now())
			a.later(20 * time.Minute)
			a.saysOf("photos-web", domain.CheckFiring, first)
			a.looks()
			a.cannot("photos-web", "Its source still reported it at 20 Dec 12:30:00 UTC")
			a.later(5 * time.Minute)
			a.looks()
			a.clears("photos-web")
			a.later(time.Minute)
			a.saysOf("photos-web", domain.CheckFiring, first)
			a.cannot("photos-web", "You cleared this check at 20 Dec 12:35:00 UTC, and its source reported it again at 20 Dec 12:36:00 UTC")
		},
		// It looked before the last report came in, and then that report is old enough to be forgotten.
		"after its alerts were pruned": func(t *testing.T, a *alarms) {
			a.looks()
			held := a.clk.Now().Add(-5 * time.Minute)
			a.later(10 * time.Minute)
			a.saysOf("photos-web", domain.CheckFiring, held)
			a.later(48 * time.Hour)
			_, err := a.s.PruneAlerts(bg, a.clk.Now().Add(-24*time.Hour), a.clk.Now().AddDate(-1, 0, 0))
			must(t, err)
			a.cannot("photos-web", "since its source reported it at 20 Dec 12:20:00 UTC")
		},
		"no evidence": func(t *testing.T, a *alarms) {
			a.looks()
			id := a.check("photos-web").ID
			a.fails(clearCheck, `{"check":"`+id+`","evidence":" \n "}`, "evidence: is required", false)
			for _, evidence := range []string{"", strings.Repeat("x", 2001)} {
				a.refused(a.agent(), clearCheck, `{"check":"`+id+`","evidence":"`+evidence+`"}`, "evidence")
			}
			a.call(a.agent(), clearCheck, `{"check":"`+id+`","evidence":"`+strings.Repeat("é", 2000)+`"}`, domain.CallSucceeded)
		},
		"the incident is over": func(_ *testing.T, a *alarms) {
			a.looks()
			a.resolve()
			a.cannot("photos-web", "is resolved, so this no longer applies")
		},
		"by anybody else": func(t *testing.T, a *alarms) {
			a.looks()
			for _, caller := range []core.ToolCaller{a.person(), a.token()} {
				a.refused(caller, clearCheck, a.args("photos-web"), "doesn't exist")
				if _, listed := a.list(caller)[clearCheck]; listed {
					t.Error("it's listed for", caller.Actor.Kind)
				}
			}
			if _, listed := a.list(a.agent())[clearCheck]; !listed {
				t.Error("the responder doesn't have it")
			}
			if _, listed := a.list(core.ToolCaller{Actor: domain.System})[clearCheck]; !listed {
				t.Error("nobody sees it when they write a rule")
			}
		},
		"denied by a rule": func(t *testing.T, a *alarms) {
			a.looks()
			a.rules(domain.PolicyRule{Tools: []string{clearCheck}, Effect: domain.EffectDeny}, domain.PolicyRule{Effect: domain.EffectAllow})
			a.call(a.agent(), clearCheck, a.args("photos-web"), domain.CallDenied)
			if !a.check("photos-web").Counts() {
				t.Error("cleared all the same")
			}
		},
		"in observe mode": func(_ *testing.T, a *alarms) {
			a.settings.mode = domain.ModeObserve
			a.looks()
			a.clears("photos-web")
		},
	} {
		t.Run(name, func(t *testing.T) { alarmed(t, test) })
	}
}

// Only a look outside Firstline counts, by the responder, on this incident, that worked and ended after
// the last report.
func TestClearingNeedsALook(t *testing.T) {
	const why = "You haven't looked at anything outside Firstline since its source reported it at 20 Dec 12:00:00 UTC"
	with := func(change func(*alarms, *domain.ToolCall)) func(*alarms) {
		return func(a *alarms) {
			a.t.Helper()
			now := a.clk.Now()
			c := domain.ToolCall{IncidentID: &a.incident.ID, Tool: "docker_logs", Class: domain.ClassRead, Args: []byte("{}"), Actor: a.agent().Actor, StartedAt: &now, FinishedAt: &now, Status: domain.CallSucceeded}
			change(a, &c)
			must(a.t, a.s.InsertToolCall(bg, &c))
		}
	}
	tool := func(name string, class domain.ToolClass) func(*alarms) {
		return with(func(_ *alarms, c *domain.ToolCall) { c.Tool, c.Class = name, class })
	}
	page := func(address string) func(*alarms) {
		return with(func(a *alarms, c *domain.ToolCall) {
			for _, own := range []string{"https://Firstline.example.com", "https://pages.example.com/status/"} {
				u, err := url.Parse(own)
				must(a.t, err)
				a.OwnPages = append(a.OwnPages, u)
			}
			c.Tool, c.Args = domain.ReadWebPage, []byte(`{"url":"`+address+`"}`)
		})
	}
	for name, test := range map[string]struct {
		looks  func(*alarms)
		counts bool
	}{
		"nothing": {func(*alarms) {}, false},
		"Firstline's records": {func(a *alarms) {
			a.call(a.agent(), "get_incident", ``, domain.CallSucceeded)
			a.call(a.agent(), "get_checks", ``, domain.CallSucceeded)
		}, false},
		"a tool of a runner":  {func(a *alarms) { a.looks() }, true},
		"a command":           {tool("run_command", domain.ClassDangerous), true},
		"a shell command":     {tool("shell", domain.ClassDangerous), true},
		"a request":           {tool("request_alarms", domain.ClassRead), true},
		"a connected server":  {tool("monitoring__alarms", domain.ClassRead), true},
		"a web page":          {page("https://status.example.org/monitoring"), true},
		"our own page":        {page("https://firstline.example.com/incidents/2"), false},
		"our published page":  {page("https://pages.example.com/status/"), false},
		"a search of the web": {tool(domain.SearchWeb, domain.ClassRead), false},
		"a repository":        {tool("repo_read", domain.ClassRead), false},
		"a search for a key":  {tool("find_key", domain.ClassRead), false},
		"a restart":           {tool("docker_restart", domain.ClassOperate), false},
		"a request that acts": {tool("request_restart", domain.ClassOperate), false},
		"a look that failed": {with(func(_ *alarms, c *domain.ToolCall) {
			c.Status, c.Ran, c.IsError = domain.CallFailed, domain.RanYes, true
		}), false},
		"a look by a person":  {with(func(a *alarms, c *domain.ToolCall) { c.Actor = a.person().Actor }), false},
		"by an earlier run":   {with(func(_ *alarms, c *domain.ToolCall) { c.Actor = domain.AgentActor("run_before") }), true},
		"on another incident": {with(func(a *alarms, c *domain.ToolCall) { c.IncidentID = &a.addIncident("Mail").ID }), false},
		"on a merged incident": {with(func(a *alarms, c *domain.ToolCall) {
			other := a.addIncident("Mail")
			c.IncidentID = &other.ID
			_, err := a.Incidents.Merge(bg, a.person().Actor, other.ID, a.incident.ID, "same")
			must(a.t, err)
		}), true},
		"without an incident":   {with(func(_ *alarms, c *domain.ToolCall) { c.IncidentID = nil }), false},
		"before the report":     {with(func(a *alarms, c *domain.ToolCall) { c.FinishedAt = new(a.clk.Now().Add(-10 * time.Minute)) }), false},
		"soon after the report": {with(func(a *alarms, c *domain.ToolCall) { c.FinishedAt = new(a.clk.Now().Add(-9 * time.Minute)) }), true},
		// It can't have seen what that says yet.
		"one that ends later": {with(func(a *alarms, c *domain.ToolCall) { c.FinishedAt = new(a.clk.Now().Add(time.Second)) }), false},
	} {
		t.Run(name, func(t *testing.T) {
			alarmed(t, func(_ *testing.T, a *alarms) {
				test.looks(a)
				if test.counts {
					a.clears("photos-web")
				} else {
					a.cannot("photos-web", why)
				}
			})
		})
	}
}

func TestClearingTheSameCheckTwice(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		a.looks()
		a.clears("photos-web")
		a.later(time.Minute)
		a.cannot("photos-web", "You cleared this check already, at 20 Dec 12:10:00 UTC.")

		// The source knew better.
		a.says("photos-web", domain.CheckFiring)
		a.passes(10 * time.Minute)
		a.looks()
		a.stands(domain.IncidentInvestigating)
		twice := []string{"You cleared this check at 20 Dec 12:10:00 UTC, and its source reported it again at 20 Dec 12:11:00 UTC", "A person can still mark it as incorrect."}
		a.cannot("photos-web", twice...)

		// It's still the same incident when it opens again, or goes on in another.
		_, err := a.Incidents.SetStatus(bg, a.person().Actor, a.incident.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{a.check("photos-web").ID}})
		must(t, err)
		a.later(time.Minute)
		a.saysOf("photos-web", domain.CheckFiring, a.clk.Now().Add(time.Millisecond))
		a.passes(10 * time.Minute)
		a.looks()
		a.stands(domain.IncidentInvestigating)
		a.cannot("photos-web", "You cleared this check at 20 Dec 12:10:00 UTC")
		other := a.addIncident("Disk")
		_, err = a.Incidents.Merge(bg, a.person().Actor, a.incident.ID, other.ID, "same")
		must(t, err)
		a.incident = other
		a.startRun()
		a.cannot("photos-web", "You cleared this check at 20 Dec 12:10:00 UTC")
	})
}

// The check goes back to the incident that it came from, and that one doesn't know about the clear.
func TestClearingAgainAfterSeparating(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		first, other := a.incident, a.addIncident("Disk")
		a.later(time.Minute)
		_, err := a.Incidents.Merge(bg, a.person().Actor, first.ID, other.ID, "same")
		must(t, err)
		a.incident = other
		a.startRun()
		a.looks()
		a.clears("photos-web")
		a.later(time.Minute)
		a.says("photos-web", domain.CheckFiring)
		a.passes(10 * time.Minute)
		_, err = a.Incidents.Separate(bg, a.person().Actor, first.ID, "not the same")
		must(t, err)
		a.incident = first
		a.endRuns(first.ID)
		a.startRun()
		a.looks()
		a.cannot("photos-web", "You cleared this check at 20 Dec 12:11:00 UTC")

		// Later it's about another outage.
		_, err = a.Incidents.SetStatus(bg, a.person().Actor, first.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{a.check("photos-web").ID}})
		must(t, err)
		a.passes(2 * time.Hour)
		a.says("photos-web", domain.CheckFiring)
		a.passes(10 * time.Minute)
		next, err := a.s.Incident(bg, *a.check("photos-web").IncidentID)
		must(t, err)
		if next.ID == first.ID || next.ID == other.ID {
			t.Fatal("no new incident")
		}
		a.incident = &next
		a.startRun()
		a.looks()
		a.clears("photos-web")
	})
}

// What a check leaves behind is the same as after a recovery, whatever happens to it next.
func TestTheNextAlertAfterAClear(t *testing.T) {
	type outcome struct {
		incidents int
		status    domain.IncidentStatus
		attached  bool
	}
	for name, test := range map[string]struct {
		wait time.Duration
		want outcome
	}{
		"while it's watched":      {2 * time.Minute, outcome{2, domain.IncidentInvestigating, true}},
		"soon after it resolved":  {10 * time.Minute, outcome{2, domain.IncidentInvestigating, true}},
		"long after it resolved":  {time.Hour, outcome{3, domain.IncidentResolved, false}},
		"the moment it's cleared": {0, outcome{2, domain.IncidentInvestigating, true}},
	} {
		for _, ends := range []string{"cleared", "recovered"} {
			t.Run(name+", "+ends, func(t *testing.T) {
				alarmed(t, func(t *testing.T, a *alarms) {
					a.looks()
					if ends == "cleared" {
						a.clears("photos-web")
					} else {
						a.says("photos-web", domain.CheckOK)
						a.passes(0)
					}
					a.rests()
					a.stands(domain.IncidentMonitoring)
					if test.wait > 0 {
						a.passes(min(test.wait, 5*time.Minute))
						a.passes(test.wait - min(test.wait, 5*time.Minute))
					}
					a.later(time.Second)
					a.says("photos-web", domain.CheckFiring)
					a.passes(2 * time.Minute)
					list, err := a.s.Incidents(bg, store.IncidentFilter{Limit: 10})
					must(t, err)
					c := a.check("photos-web")
					if got := (outcome{len(list), a.current().Status, c.IncidentID != nil && *c.IncidentID == a.incident.ID}); got != test.want || !c.Counts() {
						t.Errorf("got %+v, want %+v", got, test.want)
					}
				})
			})
		}
	}
}

// One check of several only takes its own impact with it.
func TestClearingOneOfSeveral(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		must(t, a.sink.Record(bg, a.source.ID, "{}", []domain.Signal{{ExternalKey: "photos-slow", Name: "photos-slow", State: domain.CheckFiring, Impact: domain.ImpactDegraded, OccurredAt: a.clk.Now()}}))
		a.passes(10 * time.Minute)
		if i := a.current(); i.Components[0].Impact != domain.ImpactOutage {
			t.Fatal(i.Components)
		}
		a.looks()
		if out := a.clears("photos-web"); strings.Contains(out.Output, "No check counts") {
			t.Error(out.Output)
		}
		i := a.stands(domain.IncidentTriggered)
		if len(i.Components) != 1 || i.Components[0].Impact != domain.ImpactDegraded || i.Components[0].RecoveredAt != nil {
			t.Errorf("%+v", i.Components)
		}
		a.passes(time.Hour)
		a.stands(domain.IncidentTriggered)
		a.clears("photos-slow", "No check counts now")
		a.stands(domain.IncidentMonitoring)
	})
}

func TestClearingWhileAPersonLeads(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		_, err := a.Incidents.SetOwner(bg, a.person().Actor, a.incident.ID, domain.OwnerUser, a.user.ID)
		must(t, err)
		a.looks()
		a.clears("photos-web", "A person leads this incident, so it stays open until they end it.")
		a.rests()
		a.passes(time.Hour)
		a.stands(domain.IncidentMonitoring)
	})
}

func TestClearingWithAHold(t *testing.T) {
	alarmed(t, func(_ *testing.T, a *alarms) {
		a.call(a.agent(), "hold_resolve", `{"hold":true,"why":"It comes and goes."}`, domain.CallSucceeded)
		a.looks()
		a.clears("photos-web", "but the incident is held open")
		a.rests()
		a.passes(time.Hour)
		a.stands(domain.IncidentMonitoring)
	})
}

func TestClearingWithAnImpactSetByHand(t *testing.T) {
	alarmed(t, func(_ *testing.T, a *alarms) {
		a.call(a.agent(), "set_component_status", `{"component":"photos","impact":"degraded"}`, domain.CallSucceeded)
		a.looks()
		a.clears("photos-web", "an impact that was set by hand keeps the incident open")
		a.rests()
		a.passes(time.Hour)
		a.stands(domain.IncidentMonitoring)
		a.exec(`UPDATE responder_runs SET status = 'working' WHERE id = ?`, a.run.ID)
		a.call(a.agent(), "set_component_status", `{"component":"photos","impact":"none"}`, domain.CallSucceeded)
		a.rests()
		a.passes(time.Hour)
		a.stands(domain.IncidentResolved)
	})
}

func TestClearingWithApproval(t *testing.T) {
	for name, test := range map[string]struct {
		meanwhile func(*alarms)
		says      string // or it works
	}{
		"nothing happened": {func(a *alarms) { a.later(30 * time.Minute) }, ""},
		"just reported":    {func(a *alarms) { a.says("photos-web", domain.CheckFiring) }, "Its source reported it again at 20 Dec 12:11:00 UTC, after you asked for this."},
		// What it asked with is from before that, whatever it has looked at since.
		"reported a while ago": {func(a *alarms) {
			a.says("photos-web", domain.CheckFiring)
			a.later(20 * time.Minute)
			a.looks()
		}, "Its source reported it again at 20 Dec 12:11:00 UTC, after you asked for this."},
		"recovered": {func(a *alarms) { a.says("photos-web", domain.CheckOK) }, "This check has recovered already."},
		"cleared with other words": {func(a *alarms) {
			a.rules(domain.PolicyRule{Effect: domain.EffectAllow})
			a.call(a.agent(), clearCheck, `{"check":"`+a.check("photos-web").ID+`","evidence":"Gone."}`, domain.CallSucceeded)
		}, "You cleared this check already"},
	} {
		t.Run(name, func(t *testing.T) {
			alarmed(t, func(t *testing.T, a *alarms) {
				a.rules(domain.PolicyRule{Tools: []string{clearCheck}, Effect: domain.EffectAsk}, domain.PolicyRule{Effect: domain.EffectAllow})
				// Nobody is asked about what can't be done anyway.
				a.refused(a.agent(), clearCheck, a.args("photos-web"), "You haven't looked at anything")
				if len(a.pager.requests) > 0 {
					t.Fatal("it paged somebody")
				}
				a.looks()
				id := a.call(a.agent(), clearCheck, a.args("photos-web"), domain.CallPendingApproval).CallID
				if len(a.pager.requests) != 1 {
					t.Fatal("nobody was asked")
				}
				wants(t, a.row(id).DecisionWhy, "It's about the check “photos-web”.")
				a.later(time.Minute)
				test.meanwhile(a)
				before := a.check("photos-web")
				a.decide(id, core.ApprovalDecision{Approve: true})
				a.tick()
				if test.says == "" {
					a.settled(id, domain.CallSucceeded)
					a.stands(domain.IncidentMonitoring)
					return
				}
				wants(t, a.settled(id, domain.CallFailed).Output, test.says)
				if after := a.check("photos-web"); after.State != before.State {
					t.Errorf("the check was %s and is %s", before.State, after.State)
				}
			})
		})
	}
}

// overlapping is alarmed on the database where transactions overlap.
func overlapping(t *testing.T, fn func(t *testing.T, a *alarms)) {
	alarmed(t, func(t *testing.T, a *alarms) {
		if !a.s.Replicated() {
			t.Skip("SQLite transactions don't overlap")
		}
		fn(t, a)
	})
}

func TestTwoClearsAtOnce(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		a.looks()
		type ended struct {
			core.ToolOutcome
			err error
		}
		both := make(chan ended, 2)
		for n := range 2 {
			go func() {
				out, err := a.Invoke(bg, a.agent(), clearCheck, json.RawMessage(fmt.Sprintf(`{"check":%q,"evidence":"Look %d."}`, a.check("photos-web").ID, n)))
				both <- ended{out, err}
			}()
		}
		worked := 0
		for range 2 {
			out := <-both
			must(t, out.err)
			if out.Status == domain.CallSucceeded {
				worked++
			} else {
				wants(t, out.Output, "You cleared this check already")
			}
		}
		if record := a.record(); worked != 1 || strings.Count(record, "cleared the check") != 1 {
			t.Errorf("%d worked:\n%s", worked, record)
		}
		a.stands(domain.IncidentMonitoring)
	})
}

// An alert that was first is seen, even by a clear that began before it was saved.
func TestAnAlertJustBeforeAClear(t *testing.T) {
	overlapping(t, func(t *testing.T, a *alarms) {
		a.looks()
		out := a.during(clearCheck, a.args("photos-web"), func(ctx context.Context) error {
			return a.sink.Record(ctx, a.source.ID, "{}", []domain.Signal{{ExternalKey: "photos-web", Name: "photos-web", State: domain.CheckFiring, OccurredAt: a.clk.Now()}})
		}, func(context.Context) error { return nil })
		if out.Status != domain.CallFailed || !a.check("photos-web").Counts() {
			t.Fatalf("%+v", out)
		}
		wants(t, out.Output, "Its source still reported it at")
	})
}

// The check joins the incident while the clear waits for that, so the clear doesn't hold it yet. An alert
// about it is on its way.
func TestAnAlertJustBeforeAClearOfACheckThatJoins(t *testing.T) {
	overlapping(t, func(t *testing.T, a *alarms) {
		a.says("photos-slow", domain.CheckFiring)
		a.later(10 * time.Minute)
		a.looks()
		arrived := make(chan error, 1)
		out := a.during(clearCheck, a.args("photos-slow"), func(ctx context.Context) error {
			_, err := a.Incidents.AttachChecks(ctx, a.incident.ID, []domain.Check{a.check("photos-slow")}, "")
			return err
		}, func(context.Context) error {
			go func() {
				arrived <- a.s.Tx(bg, func(ctx context.Context) error {
					err := a.sink.Record(ctx, a.source.ID, "{}", []domain.Signal{{ExternalKey: "photos-slow", Name: "photos-slow", State: domain.CheckFiring, OccurredAt: a.clk.Now()}})
					time.Sleep(300 * time.Millisecond) // for the clear to get as far as this lets it
					return err
				})
			}()
			time.Sleep(200 * time.Millisecond) // for the alert to be first in line for the check
			return nil
		})
		must(t, <-arrived)
		if out.Status != domain.CallFailed || !a.check("photos-slow").Counts() {
			t.Fatalf("%+v", out)
		}
		wants(t, out.Output, "Its source still reported it at")
	})
}

// One that comes during the clear waits for it, and then counts.
func TestAnAlertDuringAClear(t *testing.T) {
	overlapping(t, func(t *testing.T, a *alarms) {
		a.looks()
		arrived := make(chan error, 1)
		must(t, a.s.Tx(bg, func(ctx context.Context) error {
			if _, err := a.holdOpen(ctx, a.incident.ID); err != nil {
				return err
			}
			if _, err := a.Incidents.ForgetCheck(ctx, a.agent().Actor, a.incident.ID, a.check("photos-web").ID, "Gone."); err != nil {
				return err
			}
			go func() {
				arrived <- a.sink.Record(bg, a.source.ID, "{}", []domain.Signal{{ExternalKey: "photos-web", Name: "photos-web", State: domain.CheckFiring, OccurredAt: a.clk.Now()}})
			}()
			select {
			case err := <-arrived:
				return errors.Join(errors.New("the alert didn't wait"), err)
			case <-time.After(200 * time.Millisecond):
				return nil
			}
		}))
		must(t, <-arrived)
		if !a.check("photos-web").Counts() {
			t.Fatal("the alert was lost")
		}
		a.passes(0)
		if i := a.stands(domain.IncidentInvestigating); i.StableSince != nil {
			t.Error("it's still about to resolve")
		}
	})
}

func TestChecksHaveIDs(t *testing.T) {
	alarmed(t, func(t *testing.T, a *alarms) {
		checks := read[[]object](a.env, a.agent(), "get_checks", ``)
		if len(checks) != 1 || checks[0]["id"] != a.check("photos-web").ID {
			t.Errorf("%v", checks)
		}
	})
}
