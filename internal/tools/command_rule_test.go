package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// unlocks is a rule that lets run_command remove app.lock or app.pid, outside a container.
func unlocks() domain.PolicyRule {
	return domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"web-1"}, Args: map[string]string{"command": `rm app\.(lock|pid)`, "container": ""}, Effect: domain.EffectAllow}
}

func rejoins() domain.PolicyRule {
	return domain.PolicyRule{Tools: []string{"docker_network_connect"}, Runners: []string{"*"}, Args: map[string]string{"container": "photos", "network": "edge"}, Effect: domain.EffectAllow}
}

const unpid = `{"runner":"web-1","command":"rm app.pid","expected":"It starts.","seconds":5,"reason":"recover"}`

func TestARuleRunsACommand(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		for tool, tc := range map[string]struct {
			args string
			rule domain.PolicyRule
		}{"run_command": {unlock, unlocks()}, "docker_network_connect": {rejoin, rejoins()}} {
			// A broader rule still asks.
			broad := tc.rule
			broad.Runners = nil
			e.rules(broad, domain.PolicyRule{Effect: domain.EffectAllow})
			id := e.call(e.agent(), tool, tc.args, domain.CallPendingApproval).CallID
			if c := e.row(id); c.RuleID == "" || !strings.HasPrefix(c.DecisionWhy, "A person must approve each command.") {
				t.Error(c.RuleID, c.DecisionWhy)
			}
			e.decide(id, core.ApprovalDecision{})

			e.rules(tc.rule)
			asked := len(e.pager.requests)
			e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
				if !e.goesOn(c.callID) {
					t.Error("it was stopped before it was sent")
				}
				return core.RunnerResult{Output: "Exit code 0"}, nil
			}
			id = e.call(e.agent(), tool, tc.args, domain.CallSucceeded).CallID
			rules, err := e.s.PolicyRules(bg)
			must(t, err)
			c := e.row(id)
			if c.Decision != domain.EffectAllow || c.RuleID != rules[0].ID || c.DecidedBy != "" || !c.Cleared() || !strings.HasPrefix(c.DecisionWhy, "The rule “test” allows "+tool) {
				t.Errorf("%+v", c)
			}
			if version, err := e.s.CallServerVersion(bg, id); err != nil || version != c.RunnerVersion(strings.Repeat("a", 64)) {
				t.Error("it isn't bound to the runner's session", version, err)
			}
			if len(e.pager.requests) != asked {
				t.Error("somebody was paged")
			}
		}
	})
}

// Whatever else keeps a command from running still does.
func TestWhatARuleDoesNotGetPast(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(unlocks())
		e.call(e.agent(), "run_command", strings.Replace(unlock, "rm app.lock", "rm app.lock; reboot", 1), domain.CallPendingApproval)
		e.exec(`UPDATE tool_calls SET status = 'cancelled'`)

		e.settings.mode = domain.ModeObserve
		if c := e.row(e.call(e.agent(), "run_command", unlock, domain.CallPendingApproval).CallID); !strings.Contains(c.DecisionWhy, "observe mode") {
			t.Error(c.DecisionWhy)
		}
		e.settings.mode = domain.ModeAssist
		e.exec(`UPDATE tool_calls SET status = 'cancelled'`)

		e.rules(domain.PolicyRule{Args: map[string]string{"command": ".*lock"}, Effect: domain.EffectDeny}, unlocks())
		e.call(e.agent(), "run_command", unlock, domain.CallDenied)

		once := unlocks()
		one := 1
		once.MaxPerIncident = &one
		e.rules(once)
		e.call(e.agent(), "run_command", unlock, domain.CallSucceeded)
		if c := e.row(e.call(e.agent(), "run_command", unpid, domain.CallPendingApproval).CallID); !strings.Contains(c.DecisionWhy, "has already been used once") {
			t.Error(c.DecisionWhy)
		}
		// Another one waits its turn, even if a rule allows it.
		e.rules(unlocks())
		if _, err := e.Invoke(bg, e.agent(), "run_command", []byte(unlock)); !errors.Is(err, domain.ErrConflict) {
			t.Error("two at once:", err)
		}
		e.exec(`UPDATE tool_calls SET status = 'cancelled' WHERE status = 'pending_approval'`)

		e.stillDown()
		if c := e.row(e.call(e.agent(), "run_command", unlock, domain.CallPendingApproval).CallID); !strings.Contains(c.DecisionWhy, "didn't help") {
			t.Error(c.DecisionWhy)
		}
		e.exec(`UPDATE tool_calls SET status = 'cancelled' WHERE status = 'pending_approval'`)

		e.takeOver()
		if out := e.call(e.agent(), "run_command", unpid, domain.CallDenied); !strings.Contains(out.Output, "A person leads") {
			t.Error(out.Output)
		}
		e.change(func(i *domain.Incident) { i.OwnerKind, i.OwnerID = domain.OwnerAgent, "" })
		e.resolve()
		e.call(e.agent(), "run_command", unpid, domain.CallDenied)
		if sent := len(e.runners.seen()); sent != 2 { // the one command, and the log that was read
			t.Errorf("%d calls were sent", sent)
		}
	})
}

func TestARuleGivesNoSecret(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.Requests = &requests.Service{DB: e.s}
		old, err := e.Requests.Load(bg)
		must(t, err)
		_, err = e.Requests.Save(bg, domain.System, old, requests.Catalog{Secrets: []requests.RequestSecret{{Name: "metrics-key", Runners: []string{"web-1"}}}})
		must(t, err)
		spec := runnerproto.Builtins["run_command"].ToolSpec
		spec.CommandUID, spec.CommandSecrets, spec.ScriptRevision = "1000", true, strings.Repeat("a", 64)
		e.web1.Tools = append(e.web1.Tools, spec)
		_, err = e.s.ConnectRunner(bg, "rep_1", *e.web1)
		must(t, err)
		e.rules(unlocks())
		out := e.call(e.agent(), "run_command", strings.Replace(unlock, `"seconds"`, `"secrets":"TOKEN=metrics-key","seconds"`, 1), domain.CallPendingApproval)
		if c := e.row(out.CallID); !strings.HasPrefix(c.DecisionWhy, "A person must approve each command.") {
			t.Error(c.DecisionWhy)
		}
		e.decide(out.CallID, core.ApprovalDecision{})
		e.call(e.agent(), "run_command", unlock, domain.CallSucceeded)
	})
}

// A rule is looked at again right before the command is sent, which can be a while after.
func TestARuleThatIsGoneStopsItsCommand(t *testing.T) {
	limited := func(n int) domain.PolicyRule {
		r := unlocks()
		r.MaxPerIncident = &n
		return r
	}
	for name, tc := range map[string]struct {
		change func(e *env)
		why    string // empty when it still goes
	}{
		"nothing changed":     {func(*env) {}, ""},
		"no rule":             {func(e *env) { e.rules() }, "a person has to approve it now"},
		"a broader rule":      {func(e *env) { e.rules(domain.PolicyRule{Effect: domain.EffectAllow}) }, "a person has to approve it now"},
		"another such rule":   {func(e *env) { e.rules(unlocks()) }, "the rule that allowed it doesn't any more"},
		"a rule that denies":  {func(e *env) { e.rules(domain.PolicyRule{Effect: domain.EffectDeny, Reason: "Not today"}) }, "Not today"},
		"observe mode":        {func(e *env) { e.settings.mode = domain.ModeObserve }, "a person has to approve it now"},
		"a person took over":  {(*env).takeOver, "a person has taken over"},
		"the runner is newer": {func(e *env) { e.exec(`UPDATE tool_calls SET server_version = 'x' WHERE status = 'running'`) }, "runner session"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.commands()
				e.rules(limited(1))
				e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
					tc.change(e)
					err := e.Ready(bg, e.row(c.callID))
					if tc.why == "" {
						must(t, err)
						return core.RunnerResult{Output: "Exit code 0"}, nil
					}
					if !errors.As(err, new(requests.Stopped)) || !strings.Contains(err.Error(), tc.why) {
						t.Errorf("%v, want %q", err, tc.why)
					}
					return core.RunnerResult{Output: "It didn't run.", IsError: true, NotSent: true}, nil
				}
				want := domain.CallFailed
				if tc.why == "" {
					want = domain.CallSucceeded
				}
				e.call(e.agent(), "run_command", unlock, want)
			})
		})
	}
}

// While it runs, the same things stop it that stop one a person approved.
func TestWhatStopsACommandOfARule(t *testing.T) {
	for name, stop := range map[string]func(*env){
		"takeover":     (*env).takeOver,
		"stopped":      func(e *env) { e.endRun(domain.RunStopped) },
		"switched off": func(e *env) { must(e.t, e.s.SwitchResponder(bg, true)) },
		"resolved":     (*env).resolve,
		"no rule":      func(e *env) { e.exec(`UPDATE tool_calls SET rule_id = ''`) },
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.commands()
				e.rules(unlocks())
				e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
					e.clk.Advance(time.Second)
					if !e.goesOn(c.callID) {
						t.Error("it was stopped for no reason")
					}
					stop(e)
					if stopped, err := e.s.CommandStopped(bg, c.callID, e.run.ID); err != nil || !stopped {
						t.Error("it goes on", err)
					}
					return core.RunnerResult{Output: "Exit code 0"}, nil
				}
				_, err := e.Invoke(bg, e.agent(), "run_command", []byte(unlock))
				must(t, err)
			})
		})
	}
}

// Nobody can give one, but the check doesn't rest on that.
func TestAStandingApprovalCoversNoCommand(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		grant := domain.Grant{IncidentID: e.incident.ID, Tool: "run_command", RunnerID: &e.web1.ID, CreatedBy: e.user.ID, Args: map[string]string{"command": ".*", "expected": ".*", "seconds": ".*", "uid": ".*"}}
		must(t, e.s.InsertGrant(bg, &grant))
		e.rules()
		if c := e.row(e.call(e.agent(), "run_command", unlock, domain.CallPendingApproval).CallID); c.GrantID != "" {
			t.Error("used it")
		}
	})
}
