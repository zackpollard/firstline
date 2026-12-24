package tools

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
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
		out := e.call(e.agent(), "run_command", args, domain.CallPendingApproval)
		if !e.row(out.CallID).NeedsAdmin() {
			t.Fatal("address allowed runner")
		}
		cfg.Secrets[0].Runners = []string{"web-1"}
		save()
		e.tick()
		e.settled(out.CallID, domain.CallCancelled)
		out = e.call(e.agent(), "run_command", args, domain.CallPendingApproval)
		if e.row(out.CallID).NeedsAdmin() {
			t.Error("an allowed secret takes an admin")
		}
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
	const just = "This just ran and didn't help. A person must approve each command."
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
				e.stillDown()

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

// A runner that refuses a command hasn't failed at it. Nothing happened.
func TestACommandThatNeverStarted(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{NotSent: true, IsError: true, Output: "It didn't run. The image changed since the approval."}, nil
		}
		const args = `{"runner":"web-1","command":"rm app.lock","expected":"It starts.","seconds":5,"reason":"recover"}`
		id := e.call(e.agent(), "run_command", args, domain.CallPendingApproval).CallID
		e.decide(id, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(id, domain.CallFailed)
		e.tick()
		if titles := e.timeline(id); !strings.HasSuffix(titles[len(titles)-1], "run_command on web-1 wasn't run") {
			t.Error(titles)
		}
	})
}

// The runner can vanish after it was handed a command. That's no failure.
func TestALostCommandIsNotAFailure(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		lost := func(context.Context, runnerCall) (core.RunnerResult, error) {
			return core.RunnerResult{}, context.DeadlineExceeded
		}
		e.runners.reply = lost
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
		e.runners.reply = nil
		e.stillDown()
		e.runners.reply = lost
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

const (
	unlock = `{"runner":"web-1","command":"rm app.lock","expected":"It starts.","seconds":5,"reason":"recover"}`
	rejoin = `{"runner":"web-1","container":"photos","network":"edge","containerId":"` + aHash + `","image":"sha256:` + aHash + `","expected":"It answers.","reason":"recover"}`
	aHash  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// later moves the clock while the runners stay connected.
func (e *env) later(d time.Duration) {
	e.t.Helper()
	e.clk.Advance(d)
	must(e.t, e.s.TouchReplica(bg, "rep_1", "test"))
	e.exec(`UPDATE runners SET last_seen_at = ?`, e.clk.Now().UnixMilli())
}

// goesOn reports whether a command that was started may be sent, and may carry on once it was.
func (e *env) goesOn(callID string) bool {
	e.t.Helper()
	call := e.row(callID)
	runID := ""
	if call.RunID != nil {
		runID = *call.RunID
	}
	stopped, err := e.s.CommandStopped(bg, callID, runID)
	must(e.t, err)
	if err := e.Ready(bg, call); err != nil && !stopped {
		e.t.Errorf("it goes on, and the last check before it's sent says %v", err)
	}
	return !stopped
}

func TestTheHourToApproveIsNotTheTimeToRun(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.page(domain.PageActive)
		for _, late := range []bool{false, true} {
			sent := len(e.runners.seen())
			id := e.call(e.agent(), "run_command", unlock, domain.CallPendingApproval).CallID
			e.tick()
			if e.row(id).ExpiresAt == nil {
				t.Fatal("the hour hasn't begun")
			}
			e.later(59*time.Minute + 50*time.Second)
			e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
				e.later(2 * time.Minute)
				if !e.goesOn(id) {
					t.Error("a script that began in time was stopped when the hour ended")
				}
				return core.RunnerResult{Output: "Exit code 0"}, nil
			}
			e.decide(id, core.ApprovalDecision{Approve: true})
			if !late {
				e.tick()
				e.settled(id, domain.CallSucceeded)
				continue
			}
			e.later(10 * time.Second)
			e.tick()
			if c := e.settled(id, domain.CallCancelled); c.Ran != domain.RanNo || len(e.runners.seen()) != sent {
				t.Errorf("%s, and it was sent %d times", c.Ran, len(e.runners.seen())-sent)
			}
			// The connection checks it again, whatever the server that started it thought.
			e.exec(`UPDATE tool_calls SET status = 'running', started_at = expires_at WHERE id = ?`, id)
			if e.goesOn(id) {
				t.Error("it may start after its hour")
			}
		}
	})
}

type noProjector struct{}

func (noProjector) Recompute(context.Context, ...string) error { return nil }

func TestWhoLeadsWhileACommandWaitsOrRuns(t *testing.T) {
	const responder, person = domain.OwnerAgent, domain.OwnerUser
	for name, tc := range map[string]struct {
		waiting, running []domain.OwnerKind
		goesOn           bool
	}{
		"given to the responder before the approval":    {[]domain.OwnerKind{responder}, nil, true},
		"taken and given back before the approval":      {[]domain.OwnerKind{person, responder}, nil, true},
		"taken and released before the approval":        {[]domain.OwnerKind{person, domain.OwnerNone}, nil, true},
		"given to the responder while it runs":          {nil, []domain.OwnerKind{responder}, true},
		"taken while it runs":                           {nil, []domain.OwnerKind{person}, false},
		"taken and given back while it runs":            {nil, []domain.OwnerKind{person, responder}, false},
		"given back, approved, and taken while it runs": {[]domain.OwnerKind{person, responder}, []domain.OwnerKind{person}, false},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				log := slog.New(slog.DiscardHandler)
				people := incident.New(incident.Deps{Store: e.s, Publisher: bus.New(e.s, log), Projector: noProjector{}, Settings: e.settings, Clock: e.clk, Log: log})
				hand := func(owners []domain.OwnerKind) {
					for _, to := range owners {
						e.clk.Advance(time.Second)
						_, err := people.SetOwner(bg, domain.UserActor(e.user.ID), e.incident.ID, to, e.user.ID)
						must(t, err)
					}
					e.clk.Advance(time.Second)
				}
				e.commands()
				e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
				id := e.call(e.agent(), "run_command", unlock, domain.CallPendingApproval).CallID
				hand(tc.waiting)
				e.decide(id, core.ApprovalDecision{Approve: true})
				e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
					hand(tc.running)
					if got := e.goesOn(id); got != tc.goesOn {
						t.Errorf("it goes on: %t", got)
					}
					return core.RunnerResult{Output: "Exit code 0"}, nil
				}
				e.tick()
				e.settled(id, domain.CallSucceeded)
				if n := len(e.runners.seen()); n != 1 {
					t.Errorf("it was sent %d times", n)
				}
			})
		})
	}
}

// The switch is for the responder. What a person asks for goes on, as a restart does.
func TestAPersonsCommandWithTheResponderOff(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.flip(true)
		e.runners.reply = func(_ context.Context, c runnerCall) (core.RunnerResult, error) {
			if !e.goesOn(c.callID) {
				t.Error("the switch stopped a person's command")
			}
			return core.RunnerResult{Output: "Exit code 0"}, nil
		}
		for tool, args := range map[string]string{"run_command": unlock, "docker_network_connect": rejoin} {
			id := e.call(e.person(), tool, args, domain.CallPendingApproval).CallID
			e.decide(id, core.ApprovalDecision{Approve: true})
			e.tick()
			e.settled(id, domain.CallSucceeded)
		}
		if n := len(e.runners.seen()); n != 2 {
			t.Errorf("%d commands were sent", n)
		}
	})
}

func TestARuleSavedLaterStopsACommand(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		id := e.call(e.agent(), "run_command", unlock, domain.CallPendingApproval).CallID
		e.decide(id, core.ApprovalDecision{Approve: true})
		e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
			must(t, e.Ready(bg, e.row(id)))
			e.rules(domain.PolicyRule{Effect: domain.EffectDeny, Reason: "Not during the holidays"})
			err := e.Ready(bg, e.row(id))
			if !errors.As(err, new(requests.Stopped)) || !strings.Contains(err.Error(), "Not during the holidays") {
				t.Error(err)
			}
			return core.RunnerResult{Output: requests.Refusal(err), IsError: true, NotSent: true}, nil
		}
		e.tick()
		if c := e.settled(id, domain.CallFailed); c.Ran != domain.RanNo || !strings.Contains(c.Output, "Not during the holidays") {
			t.Error(c.Ran, c.Output)
		}
	})
}

func TestTheIncidentStaysOpenWhileACommandRuns(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Classes: []domain.ToolClass{domain.ClassPlatform}, Effect: domain.EffectAllow}, domain.PolicyRule{Effect: domain.EffectAsk})
		const resolve = `{"summary":"Removed the lock.","public_update":"All good."}`
		for tool, args := range map[string]string{"run_command": unlock, "docker_network_connect": rejoin} {
			id := e.call(e.agent(), tool, args, domain.CallPendingApproval).CallID
			waits := func() {
				t.Helper()
				e.fails("resolve_incident", resolve, "hasn't ended yet", false)
				if i := e.current(); !i.Status.Open() || i.Summary != "" {
					t.Error(i.Status, i.Summary)
				}
			}
			e.decide(id, core.ApprovalDecision{Approve: true})
			waits()
			e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
				waits()
				return core.RunnerResult{Output: "Exit code 0"}, nil
			}
			e.tick()
			e.settled(id, domain.CallSucceeded)
		}
		e.done("resolve_incident", resolve, "resolved")
	})
}

func TestWhetherACommandRan(t *testing.T) {
	const docker = "the Docker Engine returned HTTP 409: container is paused"
	for output, want := range map[string]domain.ToolRan{
		runnerproto.NoShell:                                 domain.RanNo,
		runnerproto.NotRun(docker):                          domain.RanNo,
		runnerproto.SecretTransport:                         domain.RanYes, // the runner puts DidNotRun before it
		runnerproto.OutcomeUnknown + ". Docker exec ID: 1.": domain.RanUnknown,
		runnerproto.MayStillRun + ". Docker exec ID: 1.":    domain.RanUnknown,
		"Exit code 1 after 2ms\n" + runnerproto.DidNotRun + "\n" + runnerproto.OutcomeUnknown: domain.RanYes,
		"Killed the command, because its time was up.":                                        domain.RanYes,
	} {
		t.Run(output, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.commands()
				e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
				e.affect(e.addComponent("photos", false))
				e.runners.reply = func(context.Context, runnerCall) (core.RunnerResult, error) {
					return core.RunnerResult{Output: output, IsError: true}, nil
				}
				for tool, args := range map[string]string{"run_command": unlock, "docker_network_connect": rejoin} {
					id := e.call(e.agent(), tool, args, domain.CallPendingApproval).CallID
					e.decide(id, core.ApprovalDecision{Approve: true})
					e.tick()
					if c := e.settled(id, domain.CallFailed); c.Ran != want || c.Output != output {
						t.Errorf("%s ran: %s, %s", tool, c.Ran, c.Output)
					}
				}
				tried, err := e.s.Attempts(bg, e.current())
				must(t, err)
				if n := len(tried); n != 2 && want != domain.RanNo || n != 0 && want == domain.RanNo {
					t.Errorf("remembers %d attempts", n)
				}
			})
		})
	}
}

func TestWhileAPersonLeads(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.takeOver()
		for _, caller := range []core.ToolCaller{e.agent(), e.person()} {
			out := e.call(caller, "run_command", unlock, domain.CallDenied)
			if !strings.Contains(out.Output, "commands are off until they hand it back") {
				t.Error(out.Output)
			}
		}
		e.call(e.agent(), "docker_restart", restart, domain.CallPendingApproval)
	})
}

// What Firstline says about a command has to reach the model as Firstline's words. What the host's
// owner and an admin wrote doesn't.
func TestHowCommandsAreListed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.Requests = &requests.Service{DB: e.s}
		e.save(requests.Catalog{Secrets: []requests.RequestSecret{
			{Name: "metrics-key", Description: "Reads metrics", Runners: []string{"web-1"}},
			{Name: "mail-key", Description: "Sends mail", Runners: []string{"web-2"}},
		}})
		offer := func(r *domain.Runner, uid string, containers ...string) {
			caps := runnerproto.Capabilities{CommandRevision: aHash, CommandUID: uid, CommandContainers: containers, CommandSecrets: true}
			run, connect := runnerproto.CommandSpec(&caps), runnerproto.Builtins["docker_network_connect"].ToolSpec
			run.ScriptRevision, run.CommandUID, run.CommandContainers, run.CommandSecrets = aHash, uid, containers, true
			connect.ScriptRevision, connect.CommandContainers, connect.CommandNetworks = aHash, containers, []string{"edge"}
			r.Tools = append(runnerTools(domain.ClassRead), run, connect)
			_, err := e.s.ConnectRunner(bg, "rep_1", *r)
			must(t, err)
		}
		look := func(tool string) (ours, theirs string, s shownSchema) {
			t.Helper()
			spec := e.list(e.agent())[tool]
			ours, theirs, _ = strings.Cut(spec.Description, "\nWhat each host allows:\n")
			if !strings.HasPrefix(theirs, "<") || strings.Contains(ours, "app-*") || strings.Contains(theirs, "Needs approval") {
				t.Errorf("%s: %s", tool, spec.Description)
			}
			if plain := e.list(core.ToolCaller{Actor: domain.System})[tool].Description; strings.Contains(plain, "<") || strings.Contains(plain, "not allowed") || !strings.Contains(plain, "app-*") {
				t.Errorf("the console shows %s", plain)
			}
			return ours, theirs, schemaOf(t, spec)
		}

		offer(e.web1, "", "app-*")
		ours, theirs, s := look("run_command")
		for _, want := range []string{"Use only for a fix that no listed tool or named request can make.", " TOKEN=metrics-key bindings", "Inside a container, give container, containerId, image and user from docker_inspect"} {
			if !strings.Contains(ours, want) {
				t.Errorf("it doesn't say %q: %s", want, ours)
			}
		}
		if strings.Contains(ours, "as the runner") || !strings.Contains(theirs, "web-1: scripts inside containers named app-*\nSecret on web-1: metrics-key Reads metrics\nSecret not allowed on web-1, so only an admin can approve a script with it there: mail-key Sends mail") {
			t.Error(ours, theirs)
		}
		if !slices.Contains(s.Required, "containerId") {
			t.Errorf("a container is optional: %v", s.Required)
		}
		if _, theirs, _ := look("docker_network_connect"); !strings.Contains(theirs, "web-1: containers named app-* to the networks edge") {
			t.Error(theirs)
		}

		// Another host allows something else.
		offer(e.web2, "1000")
		ours, theirs, s = look("run_command")
		if !strings.Contains(ours, "Omit container to run as the runner.") || strings.Contains(ours, "web-") || slices.Contains(s.Required, "containerId") || s.Properties["containerId"].Type == "" {
			t.Errorf("%s %+v", ours, s)
		}
		if !strings.Contains(theirs, "web-1: scripts inside containers named app-*") || !strings.Contains(theirs, "web-2: scripts as the runner\nSecret on web-2: mail-key Sends mail\nSecret not allowed on web-2, so only an admin can approve a script with it there: metrics-key Reads metrics\nSecret not allowed on web-1, so only an admin can approve a script with it there: mail-key Sends mail") {
			t.Error(theirs)
		}
	})
}
