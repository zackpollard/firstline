package tools

import (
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
