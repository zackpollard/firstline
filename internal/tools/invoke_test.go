package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestAllowedCallRunsAndIsRecorded(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
			during := e.row(c.callID)
			if during.Status != domain.CallRunning || during.StartedAt == nil || !during.DeadlineAt.Equal(e.clk.Now().Add(actLimit)) {
				t.Errorf("while it runs: %+v", during)
			}
			return core.RunnerResult{Output: "restarted"}, nil
		}
		out := e.call(e.agent(), "docker_restart", ` {"reason":" it\n hangs ","tail":1.0, "container":"photos","runner":"web-1"}`, domain.CallSucceeded)
		if out.Output != "restarted" || out.IsError || !out.Untrusted {
			t.Fatalf("%+v", out)
		}
		c := e.row(out.CallID)
		if string(c.Args) != `{"container":"photos","tail":1}` || *c.RunnerID != e.web1.ID || c.Reason != "it hangs" || *c.IncidentID != e.incident.ID || *c.RunID != e.run.ID ||
			c.Actor != domain.AgentActor(e.run.ID) || c.Class != domain.ClassOperate || c.Decision != domain.EffectAllow || c.RuleID == "" || c.DecisionWhy == "" || c.Output != "restarted" || c.FinishedAt == nil {
			t.Fatalf("%+v", c)
		}
		if got := e.runners.seen(); !slices.Equal(got, []runnerCall{{e.web1.ID, out.CallID, "docker_restart", string(c.Args)}}) {
			t.Fatalf("the runner got %+v", got)
		}
		e.wantTimeline(out.CallID, "docker_restart on web-1 finished")
		if len(e.messages()) != 0 {
			t.Fatal("the caller already has the result, so nobody needs a message")
		}
	})
}

func TestCallsThatMakeNoSense(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, tc := range []struct{ tool, args, why string }{
			{"nope", `{}`, `"nope" doesn't exist`},
			{"docker_restart", `{"container":"photos","reason":"x"}`, "runner: is required"},
			{"docker_restart", `{"runner":"db-9","container":"photos","reason":"x"}`, `"db-9" isn't connected`},
			{"docker_restart", `{"runner":["web-1"],"container":"photos","reason":"x"}`, "runner: is required"},
			{"docker_restart", `{"runner":"web-1","container":"photos"}`, "reason: is required"},
			{"docker_restart", `{"runner":"web-1","container":"photos","reason":"  "}`, "reason: is required"},
			{"docker_restart", `{"runner":"web-1","container":"photos","reason":5}`, "reason: must be text"},
			{"docker_restart", `{"runner":"web-1","reason":"x"}`, "container"},
			{"docker_restart", `{"runner":"web-1","container":"","reason":"x"}`, "container"},
			{"docker_restart", `{"runner":"web-1","container":5,"reason":"x"}`, "container"},
			{"docker_restart", `{"runner":"web-1","container":"photos","reason":"x","force":true}`, `"force" isn't an argument`},
			{"docker_restart", `{"runner":"web-1","container":"photos","container":"db","reason":"x"}`, "twice"},
			{"docker_logs", `{"runner":"web-1","container":"photos","tail":1e999}`, "out of range"},
			{"docker_logs", `{"runner":"web-1","container":"photos","tail":1.5}`, "tail"},
			{"docker_logs", `{"runner":"web-1","container":"photos","reason":"x"}`, `"reason" isn't an argument`},
			{"docker_logs", `{"runner":"web-1","container":"photos","incident":1}`, `"incident" isn't an argument`},
			{"set_status", `{"status":"resolved"}`, "status"},
			{"set_status", `{"status":"identified","extra":1}`, `"extra" isn't an argument`},
			{"schedule_followup", `{"minutes":1441,"note":"x"}`, "minutes"},
			{"get_incident", `[]`, "must be a JSON object"},
		} {
			e.refused(e.agent(), tc.tool, tc.args, tc.why)
		}
		if n := len(e.runners.seen()); n != 0 {
			t.Fatalf("%d calls reached a runner", n)
		}
	})
}

func TestArgumentsThatGrowTooLong(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: json.RawMessage(`{"type":"object","properties":{"values":{"type":"array"}}}`)}}
		short := `{"reason":"x","values":[` + strings.TrimSuffix(strings.Repeat("1e60,", 2000), ",") + `]}`
		e.refused(e.agent(), "ops__set", short, "longer than 32 KiB")
	})
}

func TestDeniedCall(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.call(e.agent(), "shell", `{"runner":"web-1","command":"id","reason":"look"}`, domain.CallDenied)
		if !out.IsError || out.Untrusted || !strings.Contains(out.Output, "Arbitrary commands are turned off") {
			t.Fatalf("%+v", out)
		}
		c := e.row(out.CallID)
		if c.Decision != domain.EffectDeny || c.FinishedAt == nil || c.StartedAt != nil || string(c.Args) != `{"command":"id"}` {
			t.Fatalf("%+v", c)
		}
		e.wantTimeline(out.CallID, "shell on web-1 was denied")
		if len(e.runners.seen()) != 0 || len(e.pager.requests) != 0 {
			t.Fatal("a denied call reached someone")
		}
	})
}

func TestTheChosenRunnersClassDecides(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.settings.mode = domain.ModeObserve
		// On web-1 the script only reads, on web-2 it acts.
		read := e.call(e.agent(), "script_tidy", `{"runner":"web-1"}`, domain.CallSucceeded)
		if c := e.row(read.CallID); c.Class != domain.ClassRead {
			t.Fatal(c.Class)
		}
		e.call(e.agent(), "script_tidy", `{"runner":"web-1","reason":"the listing asks for one"}`, domain.CallSucceeded)
		e.refused(e.agent(), "script_tidy", `{"runner":"web-2"}`, "reason: is required")
		e.call(e.agent(), "script_tidy", `{"runner":"web-2","reason":"x"}`, domain.CallPendingApproval)
	})
}

func TestEffectiveMode(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		logs := `{"runner":"web-1","container":"photos"}`
		e.settings.mode = domain.ModeObserve
		caller := e.agent()
		caller.Mode = domain.ModeAutonomous // Invoke doesn't believe the caller
		out := e.call(caller, "docker_restart", restart, domain.CallPendingApproval)
		if !strings.Contains(out.Output, "observe mode") {
			t.Fatal(out.Output)
		}
		e.call(caller, "docker_logs", logs, domain.CallSucceeded)
		e.call(caller, "add_note", `{"title":"seen"}`, domain.CallSucceeded)

		e.settings.mode = domain.ModeAutonomous
		e.call(e.agent(), "docker_restart", `{"runner":"web-2","container":"photos","reason":"x"}`, domain.CallSucceeded)

		e.takeOver()
		out = e.call(e.agent(), "docker_restart", `{"runner":"web-1","container":"mail","reason":"x"}`, domain.CallPendingApproval)
		if !strings.Contains(out.Output, "A person has taken this incident") {
			t.Fatal(out.Output)
		}
		e.call(e.token(), "docker_restart", `{"runner":"web-1","container":"db","reason":"x","incident":1}`, domain.CallPendingApproval)
		e.call(e.agent(), "docker_logs", logs, domain.CallSucceeded)
	})
}

func TestActionsNeedAnOpenIncident(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.settings.mode = domain.ModeAutonomous
		out := e.call(e.token(), "docker_restart", restart, domain.CallDenied)
		if !strings.Contains(out.Output, "open incident") || e.row(out.CallID).IncidentID != nil {
			t.Fatalf("%+v", out)
		}
		e.call(e.token(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallSucceeded)
		e.call(e.token(), "search_incidents", `{"query":"photos"}`, domain.CallSucceeded)
		e.refused(e.token(), "get_incident", `{}`, "incident: is required")
		e.refused(e.token(), "get_incident", `{"incident":99}`, "99 isn't the number")
		e.refused(e.token(), "get_incident", `{"incident":"1"}`, "must be the incident's number")
		e.call(e.token(), "get_incident", `{"incident":1}`, domain.CallSucceeded)
		ok := e.call(e.token(), "docker_restart", `{"runner":"web-1","container":"photos","reason":"x","incident":1}`, domain.CallSucceeded)
		if c := e.row(ok.CallID); *c.IncidentID != e.incident.ID || c.RunID != nil || strings.Contains(string(c.Args), "incident") {
			t.Fatalf("%+v", c)
		}

		e.resolve()
		for _, caller := range []core.ToolCaller{e.agent(), {Actor: e.token().Actor, IncidentID: e.incident.ID}} {
			out := e.call(caller, "docker_restart", restart, domain.CallDenied)
			if !strings.Contains(out.Output, "resolved") {
				t.Fatal(out.Output)
			}
		}
		// Nor can anything be asked about a resolved incident, whatever its class.
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallDenied)
		if len(e.pager.requests) != 0 {
			t.Fatal("someone was paged about a resolved incident")
		}
	})
}

func TestPeopleApproveThemselvesButAreDeniedLikeAnyone(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.settings.mode = domain.ModeObserve
		out := e.call(e.person(), "docker_stop", restart, domain.CallSucceeded)
		c := e.row(out.CallID)
		if c.Decision != domain.EffectAllow || !strings.Contains(c.DecisionWhy, "signed in") || c.Actor != domain.UserActor(e.user.ID) {
			t.Fatalf("%+v", c)
		}
		e.call(e.person(), "shell", `{"runner":"web-1","command":"id","reason":"x"}`, domain.CallDenied)
		if len(e.pager.requests) != 0 || len(e.messages()) != 0 {
			t.Fatal("nobody needs to hear about this")
		}
		e.call(e.person(), "docker_logs", `{"runner":"web-1","container":"photos","incident":1}`, domain.CallSucceeded)
		other := e.addIncident("Mail is down")
		_ = other
		e.refused(e.person(), "docker_logs", `{"runner":"web-1","container":"photos","incident":2}`, "isn't the number")
	})
}

func TestNobodyElseCanInvoke(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, kind := range []domain.ActorKind{"", domain.ActorSystem, domain.ActorProvider} {
			_, err := e.Invoke(bg, core.ToolCaller{Actor: domain.Actor{Kind: kind}, IncidentID: e.incident.ID}, "get_incident", nil)
			if !errors.Is(err, domain.ErrForbidden) {
				t.Errorf("%q: %v", kind, err)
			}
		}
		e.endRun(domain.RunStopped)
		if _, err := e.Invoke(bg, e.agent(), "docker_restart", json.RawMessage(restart)); !errors.Is(err, domain.ErrForbidden) {
			t.Errorf("a run that was stopped still acts: %v", err)
		}
		if len(e.calls()) != 0 {
			t.Error("something was recorded")
		}
	})
}

func TestRacingCallsCannotExceedTheLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const racers = 8
		var wg sync.WaitGroup
		outs := make([]core.ToolOutcome, racers)
		errs := make([]error, racers)
		for i := range racers {
			svc := e.Service
			if i%2 == 1 {
				svc = e.fresh() // another replica
			}
			wg.Go(func() { outs[i], errs[i] = svc.Invoke(bg, e.agent(), "docker_restart", json.RawMessage(restart)) })
		}
		wg.Wait()
		ran := 0
		pending := map[string]bool{}
		for i, out := range outs {
			must(t, errs[i])
			if out.Status == domain.CallSucceeded {
				ran++
			} else {
				pending[out.CallID] = true
			}
		}
		if ran != 3 || len(e.runners.seen()) != 3 {
			t.Fatalf("%d ran, %d reached the runner, want 3", ran, len(e.runners.seen()))
		}
		if len(pending) != 1 || len(e.pager.requests) != 1 {
			t.Fatalf("the same question was asked %d times and paged %d times", len(pending), len(e.pager.requests))
		}
		e.call(e.agent(), "docker_restart", `{"runner":"web-2","container":"photos","reason":"x"}`, domain.CallSucceeded)
		e.call(e.agent(), "docker_restart", `{"runner":"web-1","container":"mail","reason":"x"}`, domain.CallSucceeded)
	})
}

func TestOutputIsRedactedBeforeItIsWritten(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const secret = "ghp_0123456789abcdefghijABCDEFGHIJ"
		e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
			e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, output, created_at, deadline_at) VALUES (?, ?, ?, ?, 'done', 'kept for now', 0, 0)`, c.callID, c.runnerID, c.tool, c.args)
			return core.RunnerResult{Output: "token " + secret + " password=hunter2 " + strings.Repeat("x", 100<<10)}, nil
		}
		out := e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallSucceeded)
		c := e.row(out.CallID)
		for where, text := range map[string]string{"row": c.Output, "outcome": out.Output} {
			if strings.Contains(text, secret) || strings.Contains(text, "hunter2") || len(text) > 48<<10 {
				t.Errorf("%s holds a secret or too much: %.80s", where, text)
			}
		}
		copied, _, done, err := e.s.ToolCallRunnerResult(bg, out.CallID)
		if err != nil || !done || copied != "" {
			t.Errorf("the runner's copy wasn't cleared: %q %v %v", copied, done, err)
		}
	})
}

func TestFailuresAreReported(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{Output: "no such container", IsError: true}, nil
		}
		out := e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		if !out.IsError || out.Output != "no such container" {
			t.Fatalf("%+v", out)
		}
		e.wantTimeline(out.CallID, "docker_restart on web-1 failed")
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{}, errors.New("web-1 went away")
		}
		out = e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		if !out.IsError || !strings.Contains(out.Output, "web-1 went away") || !strings.Contains(out.Output, "may have run") {
			t.Fatalf("%+v", out)
		}
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{NotSent: true}, errors.New("the runner was revoked")
		}
		out = e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		if !strings.Contains(out.Output, "It didn't run") || strings.Contains(out.Output, "may have run") {
			t.Fatal(out.Output)
		}
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) { panic("boom") }
		out = e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		if !strings.Contains(out.Output, "lost track") {
			t.Fatalf("%+v", out)
		}
	})
}

// The action happened, and only writing that down failed. Told that it couldn't be run,
// the responder would do it again.
func TestAResultThatCannotBeSavedIsNotAFailureToRun(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			e.incidents.noteFail = errors.New("the database went away")
			return core.RunnerResult{Output: "restarted"}, nil
		}
		out, err := e.Invoke(bg, e.agent(), "docker_restart", json.RawMessage(restart))
		if err != nil {
			t.Fatalf("an error means that nothing ran: %v", err)
		}
		if out.CallID == "" || out.Ran != "unknown" || out.Status != domain.CallRunning || !out.IsError || out.Untrusted || out.Output != lostText {
			t.Fatalf("%+v", out)
		}
		e.incidents.noteFail = nil
		e.clk.Set(*e.row(out.CallID).DeadlineAt)
		e.tick()
		e.settled(out.CallID, domain.CallFailed)
	})
}

func TestResultIsKeptWhenTheCallerHangsUp(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ctx, hangUp := context.WithCancel(bg)
		e.runners.reply = func(ctx context.Context, _ runnerCall) (core.RunnerResult, error) {
			hangUp()
			return core.RunnerResult{Output: "done anyway"}, ctx.Err()
		}
		out, err := e.Invoke(ctx, e.agent(), "docker_restart", json.RawMessage(restart))
		must(t, err)
		if c := e.row(out.CallID); c.Status != domain.CallSucceeded || c.Output != "done anyway" {
			t.Fatalf("%+v", c)
		}
	})
}

func TestExternalCall(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.external.specs = []domain.ToolSpec{{Name: "grafana__query", Class: domain.ClassRead, Schema: target("q")}}
		e.external.out = core.RunnerResult{Output: "42"}
		out := e.call(e.agent(), "grafana__query", `{"q":"up"}`, domain.CallSucceeded)
		if out.Output != "42" || !out.Untrusted || !slices.Equal(e.external.calls, []string{`grafana__query {"q":"up"}`}) || e.row(out.CallID).RunnerID != nil {
			t.Fatalf("%+v %v", out, e.external.calls)
		}
	})
}

func TestPreviewRecordsNothing(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		system := core.ToolCaller{Actor: domain.System, IncidentID: e.incident.ID}
		args := `{"runner":"web-1","container":"photos"}`
		for mode, want := range map[domain.Mode]domain.Effect{domain.ModeObserve: domain.EffectAsk, domain.ModeAssist: domain.EffectAllow} {
			system.Mode = mode
			d, err := e.Preview(bg, system, "docker_restart", json.RawMessage(args))
			if err != nil || d.Effect != want || d.Why == "" {
				t.Errorf("%s: %+v %v", mode, d, err)
			}
		}
		system.IncidentID = ""
		if d, err := e.Preview(bg, system, "docker_stop", json.RawMessage(args)); err != nil || d.Effect != domain.EffectAsk {
			t.Errorf("without an incident: %+v %v", d, err)
		}
		if _, err := e.Preview(bg, system, "docker_stop", json.RawMessage(`{"runner":"web-1"}`)); err == nil {
			t.Error("arguments aren't checked")
		}
		if len(e.calls()) != 0 || len(e.runners.seen()) != 0 || len(e.pager.requests) != 0 {
			t.Error("a preview did something")
		}
	})
}

func TestNothingIsRecordedWhenTheHandOffFails(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.settings.mode, e.pager.fail = domain.ModeObserve, errors.New("paging is broken")
		if _, err := e.Invoke(bg, e.agent(), "docker_restart", json.RawMessage(restart)); err == nil {
			t.Fatal("an approval nobody was told about")
		}
		if n := len(e.calls()); n != 0 {
			t.Fatalf("%d calls wait for an approval nobody heard of", n)
		}
	})
}

func TestTimeLimits(t *testing.T) {
	for _, tc := range []struct {
		tool  string
		class domain.ToolClass
		want  time.Duration
	}{
		{"set_status", domain.ClassPlatform, platformLimit}, {"grafana__query", domain.ClassDangerous, externalLimit}, {"docker_logs", domain.ClassRead, readLimit},
		{"docker_restart", domain.ClassOperate, actLimit}, {"script_a__b", domain.ClassRead, 5*time.Minute + resultMargin},
	} {
		if got := timeLimit(domain.ToolSpec{Name: tc.tool, Class: tc.class}); got != tc.want || got <= resultMargin {
			t.Errorf("%s: %s", tc.tool, got)
		}
	}
}

func TestRunLimitReservesTheLastAction(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		limit := 1
		e.settings.maxActions = &limit
		waiting := e.ask()
		started, release := make(chan struct{}), make(chan struct{})
		e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
			if c.tool == "docker_restart" {
				close(started)
				<-release
			}
			return core.RunnerResult{}, nil
		}
		done := make(chan error, 1)
		go func() {
			_, err := e.Invoke(bg, e.agent(), "docker_restart", json.RawMessage(restart))
			done <- err
		}()
		select {
		case <-started:
		case err := <-done:
			t.Fatalf("the first action didn't start: %v", err)
		}
		out, err := e.fresh().Invoke(bg, e.agent(), "docker_stop", json.RawMessage(stop))
		close(release)
		must(t, <-done)
		must(t, err)
		if out.Status != domain.CallDenied || !out.IsError || !strings.Contains(out.Output, "already approved or running") || e.row(out.CallID).Decision != domain.EffectDeny {
			t.Fatal(out)
		}
		if _, err := e.Decide(bg, e.user.ID, waiting.CallID, core.ApprovalDecision{Approve: true}); !isConflict(err, "limit") {
			t.Fatal(err)
		}
		e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallSucceeded)
		if out := e.call(e.agent(), "docker_restart", restart, domain.CallDenied); !strings.Contains(out.Output, "person has been asked") {
			t.Fatal(out)
		}
	})
}

// An approved call can still be dropped before it runs. Then the limit isn't reached, the
// run carries on, and nobody was asked to take over.
func TestAReservedActionIsNotAHandover(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		limit := 1
		e.settings.maxActions = &limit
		waiting := e.ask()
		e.decide(waiting.CallID, core.ApprovalDecision{Approve: true})
		if out := e.call(e.agent(), "docker_restart", restart, domain.CallDenied); strings.Contains(out.Output, "person has been asked") {
			t.Fatal(out.Output)
		}
		e.exec(`UPDATE runners SET revoked_at = 1 WHERE name = 'web-1'`)
		e.tick()
		e.settled(waiting.CallID, domain.CallCancelled)
		e.call(e.agent(), "docker_restart", `{"runner":"web-2","container":"photos","reason":"x"}`, domain.CallSucceeded)
	})
}

func TestZeroActionsAllowsOnlyInvestigation(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.settings.maxActions = new(int)
		if out := e.call(e.agent(), "docker_restart", restart, domain.CallDenied); !strings.Contains(out.Output, "person has been asked") {
			t.Fatal(out)
		}
		e.call(e.agent(), "list_components", "{}", domain.CallSucceeded)
		e.call(e.person(), "docker_restart", restart, domain.CallSucceeded)
	})
}

func TestTargetVariantsShareOneLimit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for _, tc := range []struct{ tool, arg, name, variant string }{
			{"docker_restart", "container", "photos", " /photos "},
			{"systemd_restart", "unit", "photos.service", " photos "},
			{"systemd_restart", "unit", "php8.2-fpm.service", "php8.2-fpm"},
			{"systemd_restart", "unit", "php8.3-fpm.service", "php8.3-fpm"},
			{"systemd_restart", "unit", "photos.timer", "photos.timer "},
		} {
			for i, target := range []string{tc.name, tc.variant, tc.name, tc.variant} {
				want := domain.CallSucceeded
				if i == 3 {
					want = domain.CallPendingApproval
				}
				out := e.call(e.agent(), tc.tool, `{"runner":"web-1","reason":"recover","`+tc.arg+`":"`+target+`"}`, want)
				if got := string(e.row(out.CallID).Args); got != `{"`+tc.arg+`":"`+tc.name+`"}` {
					t.Fatal(got)
				}
			}
		}
	})
}

func TestARuleMayLeaveOutTheUnitSuffix(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.rules(
			domain.PolicyRule{Args: map[string]string{"unit": `sshd|php8\.2-fpm`}, Effect: domain.EffectDeny},
			domain.PolicyRule{Effect: domain.EffectAllow},
		)
		for unit, want := range map[string]domain.ToolCallStatus{
			"sshd": domain.CallDenied, "sshd.service": domain.CallDenied, "sshd.socket": domain.CallSucceeded, "photos": domain.CallSucceeded,
			"php8.2-fpm": domain.CallDenied, "php8.2-fpm.service": domain.CallDenied,
		} {
			e.call(e.agent(), "systemd_restart", `{"runner":"web-1","reason":"recover","unit":"`+unit+`"}`, want)
		}
	})
}

// A host reads each of these as the same file, so a rule about it has to see one spelling.
func TestPathVariantsMeetTheSameRule(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.rules(
			domain.PolicyRule{Tools: []string{"read_file"}, Args: map[string]string{"path": `/srv/app/\.env`}, Effect: domain.EffectDeny},
			domain.PolicyRule{Effect: domain.EffectAllow},
		)
		for _, path := range []string{"/srv/app/.env", "/srv/app/.env/", "/srv/app/.env//", "/srv//app/.env", "/srv/app/../app/./.env"} {
			e.call(e.agent(), "read_file", `{"runner":"web-1","path":"`+path+`"}`, domain.CallDenied)
		}
		out := e.call(e.agent(), "read_file", `{"runner":"web-1","path":"/srv/app/log/"}`, domain.CallSucceeded)
		if got := string(e.row(out.CallID).Args); got != `{"path":"/srv/app/log"}` {
			t.Fatal(got)
		}
	})
}

// The runner takes both spellings for the same directory, so a rule has to as well.
func TestATrailingSlashDoesNotGetPastARule(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.rules(domain.PolicyRule{Args: map[string]string{"path": "/srv/secrets"}, Effect: domain.EffectDeny})
		for _, path := range []string{"/srv/secrets", "/srv/secrets/"} {
			e.call(e.agent(), "list_dir", `{"runner":"web-1","path":"`+path+`"}`, domain.CallDenied)
		}
		e.call(e.agent(), "list_dir", `{"runner":"web-1","path":"/"}`, domain.CallSucceeded)
	})
}

// Another leader took the run over while this call was on its way. The new attempt was
// told which calls the old one made, so there can't be one more.
func TestACallFromAnEarlierAttemptIsRefused(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		old := e.agent()
		must(t, e.s.RetryTurn(bg, *e.run, "s", "interrupted", e.clk.Now()))
		next, err := e.s.Run(bg, e.run.ID)
		must(t, err)
		for range 2 { // while it waits for its next turn, and once that has started
			if _, err := e.Invoke(bg, old, "docker_logs", json.RawMessage(`{"runner":"web-1","container":"app"}`)); !errors.Is(err, domain.ErrForbidden) {
				t.Errorf("got %v", err)
			}
			if next.Status == domain.RunQueued {
				must(t, e.s.ClaimRun(bg, next, "another token"))
				next.Status = domain.RunWorking
			}
		}
		if calls := e.runners.seen(); len(calls) != 0 {
			t.Errorf("it ran %v", calls)
		}
	})
}

func TestScriptDeadlinesFollowTheChosenRunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.settings.mode = domain.ModeObserve
		set := func(r *domain.Runner, d time.Duration) {
			for i, spec := range r.Tools {
				if spec.Name == "script_tidy" {
					r.Tools[i].ScriptTimeoutMS = d.Milliseconds()
				}
			}
			_, err := e.s.ConnectRunner(bg, "rep_1", *r)
			must(t, err)
		}
		set(e.web1, 90*time.Second)
		set(e.web2, 10*time.Minute)
		read := e.call(e.agent(), "script_tidy", `{"runner":"web-1"}`, domain.CallSucceeded)
		if c := e.row(read.CallID); c.DeadlineAt.Sub(*c.StartedAt) != 90*time.Second+resultMargin {
			t.Fatal(c)
		}
		act := e.call(e.agent(), "script_tidy", `{"runner":"web-2","reason":"clean up"}`, domain.CallPendingApproval)
		e.decide(act.CallID, core.ApprovalDecision{Approve: true})
		set(e.web2, 15*time.Minute)
		_, err := e.fresh().Tick(bg)
		must(t, err)
		c := e.settled(act.CallID, domain.CallSucceeded)
		if c.DeadlineAt.Sub(*c.StartedAt) != 15*time.Minute+resultMargin {
			t.Fatal(c)
		}
		e.tick()
		if len(e.runners.seen()) != 2 {
			t.Fatal("replayed an approved script")
		}
	})
}

func TestActionHistoryAndDeploymentOverride(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const args = `{"runner":"web-1","container":"photos","reason":"stuck","duringDeployment":true}`
		e.refused(e.agent(), "docker_restart", args, "duringDeployment")
		e.call(e.person(), "docker_restart", args, domain.CallSucceeded)
		out := e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		if !strings.Contains(out.History, "last day: 1") || !strings.Contains(out.History, "succeeded") {
			t.Fatal(out)
		}
	})
}

func TestRepeatingWhatJustFailedNeedsAPerson(t *testing.T) {
	const failed, other = `{"title":"Still down","action_failed":true}`, `{"runner":"web-1","container":"photos-db","reason":"it may be the cause"}`
	each(t, func(t *testing.T, e *env) {
		e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		e.tick()
		e.call(e.agent(), "add_note", failed, domain.CallSucceeded)
		again := e.call(e.agent(), "docker_restart", restart, domain.CallPendingApproval)
		if why := e.row(again.CallID).DecisionWhy; !strings.Contains(why, "didn't help") {
			t.Error(why)
		}
		e.decide(again.CallID, core.ApprovalDecision{Approve: true})
		e.tick() // runs it
		e.settled(again.CallID, domain.CallSucceeded)
		e.tick()
		e.call(e.agent(), "add_note", failed, domain.CallSucceeded)

		// Something else may have made the difference.
		e.call(e.agent(), "docker_restart", other, domain.CallSucceeded)
		e.tick()
		e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		e.tick()
		e.call(e.agent(), "add_note", failed, domain.CallSucceeded)
		e.call(e.person(), "docker_restart", restart, domain.CallSucceeded)
	})
}

func TestAGrantCoversRepeatingWhatJustFailed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		most := 5
		e.rules(domain.PolicyRule{Tools: []string{"docker_restart"}, Effect: domain.EffectAllow, MaxPerIncident: &most})
		failed := func() {
			t.Helper()
			e.clk.Advance(time.Second)
			e.tick()
			e.call(e.agent(), "add_note", `{"title":"Still down","action_failed":true}`, domain.CallSucceeded)
			e.clk.Advance(time.Second)
		}
		e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		failed()
		again := e.call(e.agent(), "docker_restart", restart, domain.CallPendingApproval)
		e.decide(again.CallID, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
		e.tick() // runs it
		e.settled(again.CallID, domain.CallSucceeded)
		failed()
		third := e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		if c := e.row(third.CallID); c.GrantID == "" {
			t.Errorf("it doesn't say who allowed it: %s", c.DecisionWhy)
		}
		failed()
		e.rules(domain.PolicyRule{Tools: []string{"docker_restart"}, Effect: domain.EffectDeny})
		e.call(e.agent(), "docker_restart", restart, domain.CallDenied)
	})
}

// What ran on other incidents is for people and the responder, not for every API client.
func TestActionHistoryIsKeptFromAPIClients(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const told = "last day"
		client := e.token()
		as := func(args string) string { return strings.Replace(args, "{", `{"incident":1,`, 1) }

		first := e.ask()
		if !strings.Contains(first.History, told) || !strings.Contains(e.row(first.CallID).DecisionWhy, told) {
			t.Errorf("the responder heard %q, and people read %q", first.History, e.row(first.CallID).DecisionWhy)
		}
		again := e.call(client, "docker_stop", as(stop), domain.CallPendingApproval)
		if again.CallID != first.CallID {
			t.Error("asked twice for the same thing")
		}
		own := e.call(client, "docker_stop", as(strings.Replace(stop, "photos", "music", 1)), domain.CallPendingApproval)
		if !strings.Contains(e.row(own.CallID).DecisionWhy, told) {
			t.Error("the person approving isn't told")
		}
		ran := e.call(client, "docker_restart", as(restart), domain.CallSucceeded)
		for name, out := range map[string]core.ToolOutcome{"asked again": again, "asked": own, "ran": ran} {
			if strings.Contains(out.History+out.Output, told) {
				t.Errorf("%s: an API client hears about other incidents: %+v", name, out)
			}
		}
	})
}
