package tools

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func TestCommandAlwaysAsks(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		spec := runnerproto.Builtins["run_command"].ToolSpec
		spec.CommandUID = "1000"
		spec.ScriptRevision = strings.Repeat("a", 64)
		e.web1.Tools = append(e.web1.Tools, spec)
		_, err := e.s.ConnectRunner(bg, "rep_1", *e.web1)
		must(t, err)
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		const args = `{"runner":"web-1","command":"echo hi\necho bye","expected":"hi then bye","seconds":5,"reason":"recover"}`
		out := e.call(e.agent(), "run_command", args, domain.CallPendingApproval)
		if _, err := e.Invoke(bg, e.agent(), "run_command", []byte(strings.ReplaceAll(args, "hi", "hello"))); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("second proposal: %v", err)
		}
		if _, err := e.Decide(bg, e.user.ID, out.CallID, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}}); err == nil {
			t.Fatal("accepted standing approval")
		}
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)
		e.tick()
		if len(e.runners.seen()) != 1 {
			t.Fatal("expected one execution")
		}
		e.call(e.person(), "run_command", args, domain.CallPendingApproval)
		e.rules(domain.PolicyRule{Effect: domain.EffectDeny})
		e.call(e.agent(), "run_command", args, domain.CallDenied)
	})
}

func TestCommandRevision(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		spec := runnerproto.Builtins["run_command"].ToolSpec
		spec.CommandUID = "1000"
		spec.ScriptRevision = strings.Repeat("a", 64)
		e.web1.Tools = append(e.web1.Tools, spec)
		_, err := e.s.ConnectRunner(bg, "rep_1", *e.web1)
		must(t, err)
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		const args = `{"runner":"web-1","command":"echo hi\necho \u202ebye","expected":"hi","seconds":5,"reason":"recover"}`
		out := e.call(e.agent(), "run_command", args, domain.CallPendingApproval)
		row := e.row(out.CallID)
		action := row.ApprovalAction(e.web1.Name)
		if !strings.Contains(action, "│ echo hi\n│ echo ") || !strings.Contains(action, `\u202e`) || !strings.Contains(row.ApprovalClaim(), "recover") {
			t.Fatal(action)
		}
		row.ShowRequest()
		if !row.Once {
			t.Fatal("standing approval offered")
		}
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		e.web1.Tools[len(e.web1.Tools)-1].ScriptRevision = strings.Repeat("b", 64)
		_, err = e.s.ConnectRunner(bg, "rep_1", *e.web1)
		must(t, err)
		e.tick()
		e.settled(out.CallID, domain.CallCancelled)
		if len(e.runners.seen()) > 0 {
			t.Fatal("stale approval ran")
		}
	})
}

func TestApprovedCommandWithdrawn(t *testing.T) {
	for name, stop := range map[string]func(*env){
		"takeover":       (*env).takeOver,
		"stopped":        func(e *env) { e.endRun(domain.RunStopped) },
		"switched off":   func(e *env) { must(e.t, e.s.SwitchResponder(bg, true)) },
		"resolved":       func(e *env) { e.change(func(i *domain.Incident) { i.Status = domain.IncidentResolved }) },
		"changed reason": func(e *env) { e.exec("UPDATE tool_calls SET reason='changed' WHERE tool='run_command'") },
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				spec := runnerproto.Builtins["run_command"].ToolSpec
				spec.CommandUID = "1000"
				spec.ScriptRevision = strings.Repeat("a", 64)
				e.web1.Tools = append(e.web1.Tools, spec)
				_, err := e.s.ConnectRunner(bg, "rep_1", *e.web1)
				must(t, err)
				e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
				out := e.call(e.agent(), "run_command", `{"runner":"web-1","command":"echo ready","expected":"ready","seconds":5,"reason":"recover"}`, domain.CallPendingApproval)
				e.decide(out.CallID, core.ApprovalDecision{Approve: true})
				stop(e)
				e.tick()
				e.settled(out.CallID, domain.CallCancelled)
				if len(e.runners.seen()) != 0 {
					t.Fatal("command was sent")
				}
			})
		})
	}
}

func TestSecretApproval(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.Requests = &requests.Service{DB: e.s}
		cfg := requests.Catalog{Secrets: []requests.RequestSecret{{Name: "metrics-key", Hosts: []string{"web-1"}}}}
		save := func() {
			old, err := e.Requests.Load(bg)
			must(t, err)
			_, err = e.Requests.Save(bg, domain.System, old, cfg)
			must(t, err)
		}
		save()
		spec := runnerproto.Builtins["run_command"].ToolSpec
		spec.CommandUID = "1000"
		spec.CommandSecrets = true
		spec.ScriptRevision = strings.Repeat("a", 64)
		e.web1.Tools = append(e.web1.Tools, spec)
		_, err := e.s.ConnectRunner(bg, "rep_1", *e.web1)
		must(t, err)
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		const args = `{"runner":"web-1","command":"echo ok\ntrue","seconds":5,"expected":"ok","secrets":"TOKEN=metrics-key","reason":"check service"}`
		if _, err := e.Invoke(bg, e.agent(), "run_command", []byte(args)); err == nil {
			t.Fatal("address allowed runner")
		}
		cfg.Secrets[0].Runners = []string{"web-1"}
		save()
		out := e.call(e.agent(), "run_command", args, domain.CallPendingApproval)
		text := e.row(out.CallID).ApprovalText("web-1")
		if !strings.Contains(text, "│ echo ok\n│ true\nSecret metrics-key as TOKEN on web-1\nThe command can print or send the secret in a form Firstline doesn't recognise.\nExpected: ok") || strings.Contains(text, "_secretVersion") {
			t.Fatal(text)
		}
		cfg.Secrets[0].Runners = nil
		save()
		cfg.Secrets[0].Runners = []string{"web-1"}
		save()
		e.tick()
		e.settled(out.CallID, domain.CallCancelled)
		if len(e.runners.seen()) != 0 {
			t.Fatal("revived an approval")
		}
	})
}

// commands lets web-1 run scripts and connect containers to a network.
func (e *env) commands() {
	e.t.Helper()
	run, connect := runnerproto.Builtins["run_command"].ToolSpec, runnerproto.Builtins["docker_network_connect"].ToolSpec
	run.CommandUID, run.ScriptRevision = "1000", strings.Repeat("a", 64)
	connect.ScriptRevision = run.ScriptRevision
	e.web1.Tools = append(e.web1.Tools, run, connect)
	_, err := e.s.ConnectRunner(bg, "rep_1", *e.web1)
	must(e.t, err)
}

func TestACommandThatJustFailed(t *testing.T) {
	const failed, just = `{"title":"Still down","action_failed":true}`, "This just ran and didn't help. A person must approve each command."
	script := func(command string) string {
		return `{"runner":"web-1","command":"` + command + `","expected":"It starts.","seconds":5,"reason":"recover"}`
	}
	connect := func(network string) string {
		return `{"runner":"web-1","container":"photos","network":"` + network + `","containerId":"` + strings.Repeat("a", 64) + `","image":"sha256:` + strings.Repeat("b", 64) + `","expected":"It starts.","reason":"recover"}`
	}
	for tool, tc := range map[string]struct{ first, same, other string }{
		"run_command":            {script(`rm app.lock\necho done`), script(`rm app.lock\r\necho done\r\n`), script(`rm app.pid\necho done`)},
		"docker_network_connect": {connect("edge"), connect("edge"), connect("back")},
	} {
		t.Run(tool, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.commands()
				e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
				first := e.call(e.agent(), tool, tc.first, domain.CallPendingApproval)
				if why := e.row(first.CallID).DecisionWhy; strings.Contains(why, "didn't help") || !strings.Contains(why, "hasn't run") {
					t.Error(why)
				}
				e.decide(first.CallID, core.ApprovalDecision{Approve: true})
				e.tick()
				e.settled(first.CallID, domain.CallSucceeded)
				e.tick()
				e.call(e.agent(), "add_note", failed, domain.CallSucceeded)

				again := e.call(e.agent(), tool, tc.same, domain.CallPendingApproval)
				if why := e.row(again.CallID).DecisionWhy; !strings.HasPrefix(why, just) || !strings.Contains(why, "last day: 1") {
					t.Error(why)
				}
				e.decide(again.CallID, core.ApprovalDecision{})
				other := e.call(e.agent(), tool, tc.other, domain.CallPendingApproval)
				if why := e.row(other.CallID).DecisionWhy; strings.Contains(why, "didn't help") {
					t.Error(why)
				}
			})
		})
	}
}

// The runner can vanish after it was handed a command. That's no failure.
func TestALostCommandIsNotAFailure(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{}, context.DeadlineExceeded
		}
		const args = `{"runner":"web-1","command":"rm app.lock","expected":"It starts.","seconds":5,"reason":"recover"}`
		id := e.call(e.agent(), "run_command", args, domain.CallPendingApproval).CallID
		e.decide(id, core.ApprovalDecision{Approve: true})
		e.tick()
		if c := e.settled(id, domain.CallFailed); !c.CommandLost() {
			t.Fatal(c.Ran, c.Output)
		}
		e.tick()
		if titles := e.timeline(id); !strings.HasSuffix(titles[len(titles)-1], "run_command on web-1 may have run") {
			t.Error(titles)
		}
		said := e.messages()
		notice, _, _ := strings.Cut(said[len(said)-1].Body, "\n")
		if !strings.HasSuffix(notice, " was approved, and nobody knows how it ended. It may have run, so check before repeating it.") {
			t.Error(notice)
		}
		e.call(e.agent(), "add_note", `{"title":"Still down","action_failed":true}`, domain.CallSucceeded)
		again := e.call(e.agent(), "run_command", args, domain.CallPendingApproval)
		if why := e.row(again.CallID).DecisionWhy; strings.Contains(why, "didn't help") {
			t.Error(why)
		}

		// A restart reads as it always did.
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		id = e.call(e.agent(), "docker_restart", restart, domain.CallPendingApproval).CallID
		e.decide(id, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(id, domain.CallFailed)
		e.tick()
		if titles := e.timeline(id); !strings.HasSuffix(titles[len(titles)-1], "docker_restart on web-1 failed") {
			t.Error(titles)
		}
	})
}
