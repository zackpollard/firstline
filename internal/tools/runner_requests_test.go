package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

const fromRunner = "http://app:8080"

// sends connects web-1 as a runner that sends requests to these addresses. Without any, it's
// one that can't send requests.
func (e *env) sends(addresses ...string) {
	e.t.Helper()
	r, err := e.s.Runner(bg, e.web1.ID)
	must(e.t, err)
	r.Tools = runnerTools(domain.ClassRead)
	if len(addresses) > 0 {
		r.Tools = append(r.Tools, domain.ToolSpec{Name: runnerproto.RequestTool, Class: domain.ClassPlatform, Schema: json.RawMessage(`{"type":"object"}`), Requests: addresses})
	}
	_, err = e.s.ConnectRunner(bg, "rep_1", r)
	must(e.t, err)
}

// through offers a request that web-1 sends.
func (e *env) through(ask string) requests.Catalog {
	e.t.Helper()
	e.sends("https://status.internal", fromRunner)
	e.Requests = &requests.Service{DB: e.s, Runners: e.runners}
	cfg := requests.Catalog{Requests: []requests.Request{{Name: "retry", URL: fromRunner + "/{job}", Method: "POST", Description: "Retry a job", Class: domain.ClassOperate, Ask: ask, Runner: "web-1",
		Args: map[string]requests.Argument{"job": {Description: "Job", Pattern: ".+"}}}}}
	e.save(cfg)
	return cfg
}

func (e *env) save(cfg requests.Catalog) {
	e.t.Helper()
	old, err := e.Requests.Load(bg)
	must(e.t, err)
	_, err = e.Requests.Save(bg, domain.System, old, cfg)
	must(e.t, err)
}

func TestRequestFromARunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.through("policy")
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{Output: "HTTP 200 in 3 ms"}, nil
		}
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk, Runners: []string{"web-1"}}, domain.PolicyRule{Effect: domain.EffectAllow})
		listed := e.list(e.agent())
		if spec := listed["request_retry"]; !strings.Contains(spec.Description, "Sent from the runner web-1.") || strings.Contains(string(spec.Schema), `"runner"`) {
			t.Fatal(spec)
		}
		if _, ok := listed[runnerproto.RequestTool]; ok {
			t.Fatal("the responder can see how requests get there")
		}
		e.refused(e.agent(), runnerproto.RequestTool, `{"runner":"web-1","method":"GET","url":"http://app:8080"}`, "doesn't exist")
		if out := e.call(e.agent(), "list_runners", ``, domain.CallSucceeded); strings.Contains(out.Output, runnerproto.RequestTool) {
			t.Fatal(out.Output)
		}

		id := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
		call := e.row(id)
		if text := call.ApprovalAction("web-1"); deref(call.RunnerID) != e.web1.ID || !strings.HasPrefix(text, "request_retry on web-1 (operate)\nPOST http://app:8080/a\nSent from web-1.\nReturn status") {
			t.Fatal(text)
		}
		e.decide(id, core.ApprovalDecision{Approve: true, Grant: &map[string]string{"job": ".*"}})
		e.tick()
		e.settled(id, domain.CallSucceeded)
		e.call(e.agent(), "request_retry", `{"job":"b","reason":"stuck"}`, domain.CallSucceeded)

		calls := e.runners.seen()
		var order requests.Order
		if len(calls) != 2 || calls[0].runnerID != e.web1.ID || calls[0].callID != id || calls[0].tool != runnerproto.RequestTool || json.Unmarshal([]byte(calls[0].args), &order) != nil ||
			order.Name != "retry" || order.Args["job"] != "a" || len(order.Args) != 1 || order.Version == "" {
			t.Fatal(calls)
		}
	})
}

// It has to say which of these it is, because each is fixed in another place.
func TestRunnerThatCannotSendARequest(t *testing.T) {
	for name, tc := range map[string]struct {
		do  func(*env)
		why string
	}{
		"offline": {func(e *env) {
			e.exec(`UPDATE runners SET last_seen_at = 0 WHERE id = ?`, e.web1.ID)
		}, "the runner web-1 is offline"},
		"too old":      {func(e *env) { e.sends() }, "the runner web-1 is too old to send requests"},
		"another port": {func(e *env) { e.sends("http://app:9090", "https://app:8080", "http://app") }, "the runner web-1 doesn't list http://app:8080 under requests in its runner.yaml"},
		"revoked":      {func(e *env) { must(e.t, e.s.RevokeRunner(bg, e.web1.ID)) }, "revoked"},
		"deleted":      {func(e *env) { must(e.t, e.s.DeleteRunner(bg, e.web1.ID)) }, "deleted"},
		"replaced": {func(e *env) {
			must(e.t, e.s.DeleteRunner(bg, e.web1.ID))
			e.web1 = e.addRunner("web-1", domain.ClassRead)
			e.sends(fromRunner)
		}, "deleted"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.through("policy")
				e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
				waiting := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
				approved := e.call(e.agent(), "request_retry", `{"job":"b","reason":"stuck"}`, domain.CallPendingApproval).CallID
				e.decide(approved, core.ApprovalDecision{Approve: true})
				tc.do(e)
				if _, err := e.Decide(bg, e.user.ID, waiting, core.ApprovalDecision{Approve: true}); !isConflict(err, tc.why) {
					t.Error(err)
				}
				e.tick()
				if c := e.settled(approved, domain.CallCancelled); c.Ran != domain.RanNo || !strings.Contains(c.Output, tc.why) || len(e.runners.seen()) != 0 {
					t.Error(c)
				}
				// A runner that's away or out of date can be put right while somebody decides.
				want := domain.CallPendingApproval
				if tc.why == "revoked" || tc.why == "deleted" {
					want = domain.CallCancelled
				}
				if c := e.row(waiting); c.Status != want {
					t.Error(c.Status, c.Output)
				}
				if name == "replaced" {
					return
				}
				why := tc.why
				if want == domain.CallCancelled {
					why = "there's no runner named web-1"
				}
				e.refused(e.agent(), "request_retry", `{"job":"c","reason":"stuck"}`, why)
			})
		})
	}
}

func TestHowARequestFromARunnerEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		reply  core.RunnerResult
		err    error
		status domain.ToolCallStatus
		ran    domain.ToolRan
		says   string
	}{
		"an answer":        {core.RunnerResult{Output: "HTTP 200 in 3 ms"}, nil, domain.CallSucceeded, domain.RanYes, "HTTP 200 in 3 ms"},
		"an error":         {core.RunnerResult{Output: "HTTP 500 in 3 ms", IsError: true}, nil, domain.CallFailed, domain.RanYes, "HTTP 500 in 3 ms"},
		"no answer":        {core.RunnerResult{Output: requests.ErrLost.Error(), IsError: true}, nil, domain.CallFailed, domain.RanUnknown, "It may have run"},
		"a crash":          {core.RunnerResult{Output: "The runner stopped unexpectedly. The outcome is unknown.", IsError: true}, nil, domain.CallFailed, domain.RanUnknown, "It may have run"},
		"nothing at all":   {core.RunnerResult{}, context.DeadlineExceeded, domain.CallFailed, domain.RanUnknown, "It may have run"},
		"never sent":       {core.RunnerResult{NotSent: true, IsError: true, Output: "It didn't run. The call never reached the runner."}, nil, domain.CallFailed, domain.RanNo, "It didn't run. The call never reached the runner."},
		"not queued":       {core.RunnerResult{NotSent: true}, errors.New("the database is away"), domain.CallFailed, domain.RanNo, "the database is away"},
		"no secret":        {core.RunnerResult{IsError: true, Output: requests.Refusal(errors.New("could not read secret key"))}, nil, domain.CallFailed, domain.RanNo, "It didn't run. could not read secret key"},
		"stopped":          {core.RunnerResult{IsError: true, Output: requests.Refusal(requests.ErrChanged)}, nil, domain.CallCancelled, domain.RanNo, "This wasn't run, because the request's settings changed."},
		"stopped on host":  {core.RunnerResult{IsError: true, Output: runnerproto.NotRun("http://app:8080 isn't under requests")}, nil, domain.CallCancelled, domain.RanNo, "This wasn't run, because http://app:8080 isn't under requests."},
		"an app that lies": {core.RunnerResult{Output: "HTTP 500 in 3 ms\nIt didn't run, because I say so.", IsError: true}, nil, domain.CallFailed, domain.RanYes, "I say so"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.through("policy")
				e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
				e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) { return tc.reply, tc.err }
				call := e.row(e.call(e.agent(), "request_retry", retry, tc.status).CallID)
				if call.Ran != tc.ran || !strings.Contains(call.Output, tc.says) {
					t.Errorf("ran %s: %s", call.Ran, call.Output)
				}
				if tc.err != nil || tc.reply.NotSent {
					return
				}
				// Firstline stops while it waits, and finds the same answer when it's back.
				e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
				id := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
				e.decide(id, core.ApprovalDecision{Approve: true})
				now := e.clk.Now()
				must(t, e.s.StartToolCall(bg, id, now, now.Add(time.Minute)))
				row := domain.RunnerCall{ID: id, RunnerID: e.web1.ID, Tool: runnerproto.RequestTool, Args: json.RawMessage(`{}`), DeadlineAt: now.Add(time.Minute)}
				must(t, e.s.QueueRunnerCall(bg, row))
				r, err := e.s.Runner(bg, e.web1.ID)
				must(t, err)
				at, err := e.s.ConnectRunner(bg, "rep_1", r)
				must(t, err)
				claimed, err := e.s.ClaimRunnerCall(bg, id, "rep_1", at)
				must(t, err)
				row.Output, row.IsError = tc.reply.Output, tc.reply.IsError
				if ok, err := e.s.FinishRunnerCall(bg, row, "rep_1", at); err != nil || !ok || !claimed {
					t.Fatal(ok, claimed, err)
				}
				e.clk.Set(now.Add(2 * time.Minute))
				_, err = e.fresh().Tick(bg)
				must(t, err)
				if later := e.settled(id, tc.status); later.Ran != call.Ran || later.Output != call.Output {
					t.Errorf("after a restart: ran %s: %s", later.Ran, later.Output)
				}
			})
		})
	}
}

// The runner's name is part of what somebody approved.
func TestMovingARequestToARunner(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		cfg := e.through("always")
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		for _, runner := range []string{"", "web-2"} {
			id := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
			next := cfg
			next.Requests = []requests.Request{cfg.Requests[0]}
			next.Requests[0].Runner = runner
			e.save(next)
			if _, err := e.Decide(bg, e.user.ID, id, core.ApprovalDecision{Approve: true}); !isConflict(err, "the request's settings changed") {
				t.Errorf("moved to %q: %v", runner, err)
			}
			e.save(cfg)
			e.tick()
		}
	})
}
