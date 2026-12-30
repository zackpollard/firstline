package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestApprovalExpiresOnlyOnceSomeoneCouldSeeIt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.ask()
		e.page(domain.PageHeld)
		for range 3 {
			if next := e.tick(); !next.IsZero() {
				t.Fatalf("the clock started while the page is held: %s", next)
			}
			e.clk.Advance(5 * time.Hour)
		}
		if c := e.row(out.CallID); c.Status != domain.CallPendingApproval || c.ExpiresAt != nil {
			t.Fatalf("%+v", c)
		}
		e.page(domain.PageActive)
		due := e.clk.Now().Add(time.Hour)
		if next := e.tick(); !next.Equal(due) || !e.row(out.CallID).ExpiresAt.Equal(due) {
			t.Fatalf("expires at %v, want %s", e.row(out.CallID).ExpiresAt, due)
		}
		e.clk.Advance(59 * time.Minute)
		if next := e.tick(); !next.Equal(due) || e.row(out.CallID).Status != domain.CallPendingApproval {
			t.Fatalf("%s %s", next, e.row(out.CallID).Status)
		}
		e.clk.Advance(time.Minute)
		e.tick()
		if c := e.row(out.CallID); c.Status != domain.CallExpired || c.Ran != "no" || c.FinishedAt == nil || c.DecidedBy != "" {
			t.Fatalf("%+v", c)
		}
		if msgs := e.messages(); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "Nobody decided on docker_stop on web-1") {
			t.Fatalf("%+v", msgs)
		}
		e.wantTimeline(out.CallID, "Approval for docker_stop on web-1 expired")
		e.tick()
		if len(e.messages()) != 1 {
			t.Fatal("told twice")
		}
	})
}

func TestPendingApprovalsAreCancelled(t *testing.T) {
	for name, end := range map[string]func(e *env){
		"incident resolved": func(e *env) { e.resolve() },
		"run stopped":       func(e *env) { e.endRun(domain.RunStopped) },
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				out := e.ask()
				e.page(domain.PageHeld)
				end(e)
				e.tick()
				if c := e.row(out.CallID); c.Status != domain.CallCancelled || c.Ran != "no" || c.FinishedAt == nil {
					t.Fatalf("%+v", c)
				}
				if name == "incident resolved" && e.row(out.CallID).Output != "The incident ended before anybody answered." {
					t.Fatal(e.row(out.CallID).Output)
				}
				e.wantTimeline(out.CallID, "Approval for docker_stop on web-1 cancelled")
				if len(e.messages()) != 0 {
					t.Fatal("there is nobody left to tell")
				}
			})
		})
	}
}

func (e *env) reopen() {
	e.change(func(i *domain.Incident) {
		i.Status, i.ResolvedAt, i.ActiveSince = domain.IncidentInvestigating, nil, e.clk.Now()
	})
	must(e.t, e.s.AppendTimeline(bg, &domain.TimelineEntry{IncidentID: e.incident.ID, Kind: domain.TimelineReopened, Actor: domain.System, Title: "Incident reopened"}))
}

func TestReopeningDoesNotBringApprovalsBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		waiting := e.ask()
		approved := e.call(e.agent(), "docker_stop", `{"runner":"web-2","container":"photos","reason":"x"}`, domain.CallPendingApproval)
		e.decide(approved.CallID, core.ApprovalDecision{Approve: true})
		e.resolve() // and back again before this service noticed
		e.clk.Advance(time.Second)
		e.reopen()
		if _, err := e.Decide(bg, e.user.ID, waiting.CallID, core.ApprovalDecision{Approve: true}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("%v", err)
		}
		e.tick()
		if c := e.row(waiting.CallID); c.Status != domain.CallCancelled {
			t.Fatal(c.Status)
		}
		e.settled(approved.CallID, domain.CallCancelled)
		if len(e.runners.seen()) != 0 {
			t.Fatal("an approval from before the incident resolved was used")
		}
	})
}

func TestANewRunDoesNotInheritAStoppedRunsRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		old := e.ask()
		e.endRun(domain.RunStopped)
		e.startRun()
		fresh := e.ask()
		if fresh.CallID == old.CallID || e.row(old.CallID).Status != domain.CallCancelled || len(e.pager.requests) != 2 {
			t.Fatalf("%+v", e.row(old.CallID))
		}
		e.tick()
		if c := e.row(fresh.CallID); c.Status != domain.CallPendingApproval {
			t.Fatal(c.Status)
		}
	})
}

func TestApprovalOutlivesARunThatHandedOver(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.ask()
		e.endRun(domain.RunHandedOver)
		e.tick()
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)
	})
}

func TestACrashMidRunIsNeverRepeated(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		reached := make(chan struct{})
		e.runners.reply = func(ctx context.Context, _ runnerCall) (core.RunnerResult, error) {
			close(reached)
			<-ctx.Done() // the process dies with the call on its way
			return core.RunnerResult{}, ctx.Err()
		}
		out := e.ask()
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		leading, die := context.WithCancel(bg)
		_, err := e.Tick(leading)
		must(t, err)
		<-reached
		die()
		time.Sleep(50 * time.Millisecond)
		if c := e.row(out.CallID); c.Status != domain.CallRunning {
			t.Fatalf("a dying process decided how the call ended: %+v", c)
		}

		next := e.fresh()
		at, err := next.Tick(bg)
		must(t, err)
		if !at.Equal(*e.row(out.CallID).DeadlineAt) || e.row(out.CallID).Status != domain.CallRunning {
			t.Fatalf("the new leader should wait for the deadline: %s", at)
		}
		e.clk.Set(at)
		for range 3 {
			_, err = next.Tick(bg)
			must(t, err)
		}
		c := e.row(out.CallID)
		if c.Status != domain.CallFailed || c.Ran != "unknown" || c.Output != lostText || len(e.runners.seen()) != 1 {
			t.Fatalf("%+v after %d calls", c, len(e.runners.seen()))
		}
		msgs := e.messages()
		if len(msgs) != 1 || !strings.Contains(msgs[0].Body, "was approved but failed. "+lostText) {
			t.Fatalf("%+v", msgs)
		}
	})
}

func TestALostCallIsSettledFromTheRunnersAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		status  string
		isError bool
		want    domain.ToolCallStatus
		output  string
	}{
		"done":       {"done", false, domain.CallSucceeded, "password=[redacted]"},
		"done badly": {"done", true, domain.CallFailed, "password=[redacted]"},
		"only sent":  {"sent", false, domain.CallFailed, lostText},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				now := e.clk.Now()
				deadline := now.Add(time.Minute)
				call := &domain.ToolCall{IncidentID: &e.incident.ID, RunID: &e.run.ID, Actor: domain.AgentActor(e.run.ID), Tool: "docker_restart", Class: domain.ClassOperate,
					Args: []byte(`{"container":"photos"}`), RunnerID: &e.web1.ID, Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &deadline}
				must(t, e.s.InsertToolCall(bg, call))
				e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, claimed_by, output, is_error, created_at, deadline_at) VALUES (?, ?, 'docker_restart', '{}', ?, 'rep_1', 'password=hunter2', ?, 0, 0)`,
					call.ID, e.web1.ID, tc.status, tc.isError)
				e.tick()
				if c := e.row(call.ID); c.Status != domain.CallRunning {
					t.Fatal("settled before its time was up")
				}
				e.clk.Set(deadline)
				e.tick()
				c := e.row(call.ID)
				if c.Status != tc.want || (c.Ran == domain.RanYes) != (tc.status == "done") || c.Output != tc.output || c.IsError != (tc.want == domain.CallFailed) {
					t.Fatalf("%+v", c)
				}
				if len(e.runners.seen()) != 0 || len(e.messages()) != 0 {
					t.Fatal("it was run again, or the responder was told about a call nobody approved")
				}
			})
		})
	}
}

// The runner answered, but the wait for it was cut short: the answer still counts.
func TestAnAnswerNobodyWaitedForIsUsed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
			e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, output, created_at, deadline_at) VALUES (?, ?, ?, ?, 'done', 'restarted', 0, 0)`, c.callID, c.runnerID, c.tool, c.args)
			return core.RunnerResult{}, errors.New("timed out")
		}
		if out := e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded); out.Output != "restarted" || !out.Untrusted || out.IsError {
			t.Fatalf("%+v", out)
		}
	})
}

// A server's own error is an answer, and nothing else remembers it.
func TestAnAnswerIsKeptWhenLeadershipEnds(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		leading, stop := context.WithCancel(bg)
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			stop()
			return core.RunnerResult{Output: "no such container", IsError: true}, nil
		}
		out := e.ask()
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		// The round itself may be cut short as well.
		if _, err := e.Tick(leading); err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if c := e.settled(out.CallID, domain.CallFailed); c.Output != "no such container" {
			t.Fatalf("%+v", c)
		}
	})
}

func TestAnOutputThatArrivesAfterSettlingIsCleared(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		settled := e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, output, created_at, deadline_at) VALUES (?, ?, 't', '{}', 'done', 'late', 0, 0)`, settled.CallID, e.web1.ID)
		// One whose ask is still open keeps its answer.
		e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, output, created_at, deadline_at) VALUES (?, ?, 't', '{}', 'done', 'late', 0, ?)`, "tcl_unrelated", e.web1.ID, e.clk.Now().Add(time.Hour).UnixMilli())
		e.tick()
		if output, _, _, err := e.s.ToolCallRunnerResult(bg, settled.CallID); output != "" || err != nil {
			t.Fatalf("%q %v", output, err)
		}
		if output, _, _, err := e.s.ToolCallRunnerResult(bg, "tcl_unrelated"); output != "late" || err != nil {
			t.Fatalf("%q %v", output, err)
		}
	})
}

// An answer that comes after its ask gave up has nobody left to read it. The sweep clears a
// finished row without a tool call once its deadline is more than a minute past, and leaves
// one whose deadline is still ahead, still within the minute, or that a running call waits on.
func TestAnAnswerAfterItsAskGaveUpIsSwept(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		now := e.clk.Now()
		// A running call still waits on its row, however long past the row's deadline is.
		deadline := now.Add(time.Hour)
		running := &domain.ToolCall{IncidentID: &e.incident.ID, RunID: &e.run.ID, Actor: domain.AgentActor(e.run.ID), Tool: "docker_restart", Class: domain.ClassOperate,
			Args: []byte(`{"container":"photos"}`), RunnerID: &e.web1.ID, Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &deadline}
		must(t, e.s.InsertToolCall(bg, running))
		rows := map[string]struct {
			at   time.Time
			want string
		}{
			"tcl_long_past":  {now.Add(-time.Minute - time.Millisecond), ""},
			"tcl_one_minute": {now.Add(-time.Minute), "late"},
			"tcl_recent":     {now.Add(-30 * time.Second), "late"},
			"tcl_ahead":      {now.Add(time.Hour), "late"},
			running.ID:       {now.Add(-time.Hour), "late"},
		}
		for id, row := range rows {
			e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, output, created_at, deadline_at) VALUES (?, ?, 't', '{}', 'done', 'late', 0, ?)`, id, e.web1.ID, row.at.UnixMilli())
		}
		e.tick()
		for id, row := range rows {
			if output, _, _, err := e.s.ToolCallRunnerResult(bg, id); output != row.want || err != nil {
				t.Errorf("%s: output %q, want %q (%v)", id, output, row.want, err)
			}
		}
	})
}

// Finishing and settling one call at the same moment must not deadlock on its two rows.
func TestFinishingRacesSettling(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		for range 20 {
			now := e.clk.Now()
			call := &domain.ToolCall{IncidentID: &e.incident.ID, Actor: domain.AgentActor(e.run.ID), Tool: "docker_restart", Class: domain.ClassOperate,
				Args: []byte(`{}`), RunnerID: &e.web1.ID, Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &now}
			must(t, e.s.InsertToolCall(bg, call))
			e.exec(`INSERT INTO runner_calls (id, runner_id, tool, args, status, output, created_at, deadline_at) VALUES (?, ?, 't', '{}', 'done', 'x', 0, 0)`, call.ID, e.web1.ID)
			errs := make(chan error, 2)
			go func() { _, err := e.Tick(bg); errs <- err }()
			go func() { _, _, err := e.finish(bg, *call, succeeded("x", true)); errs <- err }()
			must(t, <-errs)
			must(t, <-errs)
			if c := e.row(call.ID); c.Status != domain.CallSucceeded || c.Output != "x" {
				t.Fatalf("%+v", c)
			}
			if n := len(e.timeline(call.ID)); n != 1 {
				t.Fatalf("%d timeline entries for one result", n)
			}
		}
	})
}

func TestALateResultDoesNotOverwriteASettledCall(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			e.clk.Advance(actLimit)
			e.tick()
			return core.RunnerResult{Output: "late"}, nil
		}
		out := e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		if out.Output != lostText || e.row(out.CallID).Output != lostText {
			t.Fatalf("%+v", out)
		}
		e.wantTimeline(out.CallID, "docker_restart on web-1 failed")
	})
}

func TestResultAndMessageAreWrittenTogether(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.ask()
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		e.talk.fail = errors.New("no")
		call := e.row(out.CallID)
		_, err := e.start(canceled(), call)
		if err == nil {
			t.Fatal("claimed without a database")
		}
		must(t, e.s.StartToolCall(bg, call.ID, e.clk.Now(), e.clk.Now().Add(time.Minute)))
		call = e.row(call.ID)
		if _, _, err := e.finish(bg, call, succeeded("x", true)); err == nil {
			t.Fatal("the result was saved without its message")
		}
		if c := e.row(call.ID); c.Status != domain.CallRunning {
			t.Fatalf("%+v", c)
		}
		e.talk.fail = nil
		if _, _, err := e.finish(canceled(), call, succeeded("x", true)); err != nil {
			t.Fatalf("a caller that left stopped the result from being saved: %v", err)
		}
		if len(e.messages()) != 1 || e.row(call.ID).Status != domain.CallSucceeded {
			t.Fatal("not told")
		}
	})
}

func canceled() context.Context {
	ctx, cancel := context.WithCancel(bg)
	cancel()
	return ctx
}

func TestTwoLeadersRunAnApprovedCallOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		out := e.ask()
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		errs := make(chan error, 4)
		for range cap(errs) {
			go func() { _, err := e.fresh().Tick(bg); errs <- err }()
		}
		for range cap(errs) {
			must(t, <-errs)
		}
		e.settled(out.CallID, domain.CallSucceeded)
		if n := len(e.runners.seen()); n != 1 {
			t.Fatalf("it ran %d times", n)
		}
	})
}

func TestOneBrokenCallDoesNotHoldUpTheRest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		first := e.ask()
		second := e.call(e.agent(), "docker_stop", `{"runner":"web-2","container":"mail","reason":"x"}`, domain.CallPendingApproval)
		e.tick()
		e.clk.Advance(time.Hour)
		e.talk.fail = errors.New("no")
		if _, err := e.Tick(bg); err == nil || !strings.Contains(err.Error(), first.CallID) || !strings.Contains(err.Error(), second.CallID) {
			t.Fatalf("%v", err)
		}
		e.talk.fail = nil
		e.tick()
		if e.row(first.CallID).Status != domain.CallExpired || e.row(second.CallID).Status != domain.CallExpired {
			t.Fatal("the next tick should have caught up")
		}
	})
}

func TestTickerBasics(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		if e.Name() != "tools" || !slices.Contains(e.Wakes(), core.EventPageChanged) || !slices.Contains(e.Wakes(), core.EventToolCallChanged) {
			t.Fatal(e.Name(), e.Wakes())
		}
		if next := e.tick(); !next.IsZero() {
			t.Fatal(next)
		}
	})
}

// The call was queued, but Firstline only heard that something went wrong. Once it's
// recorded as failed a person may repeat it, so the runner must never get this one.
func TestAFailedCallCannotBeSentLater(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		at := e.clk.Now()
		e.exec(`UPDATE runners SET connected_at = ?`, at.UnixMilli())
		queue := func(callID string) {
			must(t, e.s.QueueRunnerCall(bg, domain.RunnerCall{ID: callID, RunnerID: e.web1.ID, Tool: "docker_restart", Args: []byte(`{}`), DeadlineAt: at.Add(time.Minute)}))
		}
		unsent := func(callID string) {
			t.Helper()
			if sent, err := e.s.ClaimRunnerCall(bg, callID, "rep_1", at); sent || err != nil {
				t.Fatalf("the runner got a call that was recorded as failed: %v", err)
			}
		}
		e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
			queue(c.callID)
			return core.RunnerResult{}, errors.New("the connection to the database was lost")
		}
		out := e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		if out.Ran != "no" || !strings.Contains(out.Output, "It didn't run") || strings.Contains(out.Output, "may have run") {
			t.Errorf("nothing was sent, and yet: %s", out.Output)
		}
		unsent(out.CallID)

		// Or the commit that queues it lands after the failure was recorded.
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{}, errors.New("the connection to the database was lost")
		}
		out = e.call(e.agent(), "docker_restart", restart, domain.CallFailed)
		queue(out.CallID)
		unsent(out.CallID)
	})
}

// slowRunner stops a tool when its time is up, and only then says how far it got.
type slowRunner struct{}

func (slowRunner) Call(ctx context.Context, _, _, _ string, _ json.RawMessage, limit time.Duration) (core.RunnerResult, error) {
	select {
	case <-time.After(limit + 100*time.Millisecond):
		return core.RunnerResult{Output: "it took too long", IsError: true}, nil
	case <-ctx.Done():
		return core.RunnerResult{}, ctx.Err()
	}
}

func TestASlowToolIsReportedAsSlowNotLost(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.Runners = slowRunner{}
		now := e.clk.Now()
		deadline := now.Add(resultMargin + 200*time.Millisecond)
		call := domain.ToolCall{IncidentID: &e.incident.ID, Actor: domain.AgentActor(e.run.ID), Tool: "docker_restart", Class: domain.ClassOperate,
			Args: []byte(`{}`), RunnerID: &e.web1.ID, Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &deadline}
		must(t, e.s.InsertToolCall(bg, &call))
		if _, res, err := e.Service.run(bg, call, tool{}); err != nil || res.output != "it took too long" {
			t.Fatalf("%+v %v", res, err)
		}
	})
}
