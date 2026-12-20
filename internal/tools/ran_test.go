package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func TestRanComesFromDispatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reply  core.RunnerResult
		err    error
		status domain.ToolCallStatus
		ran    string
	}{
		{"success", core.RunnerResult{Output: lostText}, nil, domain.CallSucceeded, "yes"},
		{"tool error", core.RunnerResult{Output: unsentText, IsError: true}, nil, domain.CallFailed, "yes"},
		{"server unavailable", core.RunnerResult{NotSent: true}, errors.New("offline"), domain.CallFailed, "no"},
		{"lost reply", core.RunnerResult{}, errors.New(unsentText), domain.CallFailed, "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) { return tc.reply, tc.err }
				e.external.out, e.external.callErr = tc.reply, tc.err
				e.connect("ops")
				e.external.specs = []domain.ToolSpec{{Name: "ops__read", Class: domain.ClassRead, Schema: target("key")}}
				for _, out := range []core.ToolOutcome{
					e.call(e.agent(), "docker_restart", restart, tc.status),
					e.call(e.agent(), "ops__read", `{"key":"a"}`, tc.status),
				} {
					c := e.row(out.CallID)
					if string(c.Ran) != tc.ran || out.Ran != c.Ran || tc.err == nil && c.Output != tc.reply.Output {
						t.Fatalf("got %+v, stored %+v", out, c)
					}
				}
			})
		})
	}
}

func TestRanBeforeDispatch(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		denied := e.call(e.agent(), "shell", `{"runner":"web-1","command":"date","reason":"check"}`, domain.CallDenied)
		pending := e.ask()
		for _, out := range []core.ToolOutcome{denied, pending} {
			if out.Ran != "no" || e.row(out.CallID).Ran != "no" {
				t.Fatal(out)
			}
		}
		if rejected := e.decide(pending.CallID, core.ApprovalDecision{}); rejected.Ran != "no" {
			t.Fatal(rejected)
		}
		approved := e.decide(e.ask().CallID, core.ApprovalDecision{Approve: true})
		if approved.Ran != "no" {
			t.Fatal(approved)
		}
		e.resolve()
		e.tick()
		if c := e.settled(approved.ID, domain.CallCancelled); c.Ran != "no" {
			t.Fatal(c)
		}
		if len(e.runners.seen()) != 0 {
			t.Fatal("unexpected dispatch")
		}
	})
}

func TestRanAfterRestart(t *testing.T) {
	for _, tc := range []struct {
		state, ran, notice string
	}{
		{"queued", "no", "It didn't run."},
		{"withdrawn", "no", "It didn't run."},
		{"sent", "unknown", "It may have run"},
		{"answered", "yes", "The tool returned an error."},
	} {
		t.Run(tc.state, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				c := e.decide(e.ask().CallID, core.ApprovalDecision{Approve: true})
				now := e.clk.Now()
				deadline := now.Add(time.Minute)
				must(t, e.s.StartToolCall(bg, c.ID, now, deadline))
				if e.row(c.ID).Ran != "unknown" {
					t.Fatal("running call reported a definite result")
				}
				row := domain.RunnerCall{ID: c.ID, RunnerID: e.web1.ID, Tool: c.Tool, Args: c.Args, DeadlineAt: deadline}
				must(t, e.s.QueueRunnerCall(bg, row))
				switch tc.state {
				case "withdrawn":
					must(t, e.s.WithdrawRunnerCall(bg, c.ID, "No connection."))
				case "sent", "answered":
					at, err := e.s.ConnectRunner(bg, "rep_1", *e.web1)
					must(t, err)
					claimed, err := e.s.ClaimRunnerCall(bg, c.ID, "rep_1", at)
					must(t, err)
					if !claimed {
						t.Fatal("not claimed")
					}
					if tc.state == "answered" {
						row.IsError, row.Output = true, unsentText
						ok, err := e.s.FinishRunnerCall(bg, row, "rep_1", at)
						must(t, err)
						if !ok {
							t.Fatal("not recorded")
						}
					}
				}
				e.clk.Set(deadline)
				for range 2 {
					_, err := e.fresh().Tick(bg)
					must(t, err)
				}
				got := e.row(c.ID)
				if got.Status != domain.CallFailed || string(got.Ran) != tc.ran || len(e.runners.seen()) != 0 {
					t.Fatal(got)
				}
				msgs := e.messages()
				if len(msgs) != 1 {
					t.Fatal(msgs)
				}
				notice, _, _ := strings.Cut(msgs[0].Body, "<untrusted")
				if !strings.Contains(notice, tc.notice) || tc.state == "answered" && strings.Contains(notice, unsentText) {
					t.Fatal(msgs[0].Body)
				}
			})
		})
	}
}
