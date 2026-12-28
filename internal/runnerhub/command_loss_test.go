package runnerhub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

type pausedRead struct {
	core.Secrets
	reads  atomic.Int32
	resume chan struct{}
}

func (p *pausedRead) Secret(ctx context.Context, _ string) (string, error) {
	p.reads.Add(1)
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-p.resume:
		return "private-command-marker", nil
	}
}

// The socket peer deliberately never answers. A caller losing the answer can
// distinguish a withdrawn queue entry from an action that might have run.
func TestCommandLoss(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec) {
		caller := testHub(t, s, clk, "caller")
		owner := testHub(t, s, clk, "sender")
		server := listen(t, owner)
		n := 0
		for _, place := range []string{"host", "container"} {
			for _, phase := range []string{"before read", "during read", "after claim"} {
				for _, loss := range []string{"stop", "switch off", "takeover", "resolve", "config", "reconnect", "disconnect", "access", "policy"} {
					if loss == "policy" && phase == "before read" {
						continue // it's the last check that asks the policy
					}
					n++
					t.Run(place+"/"+phase+"/"+loss, func(t *testing.T) {
						commandLoss(t, s, clk, exec, caller, owner, server.URL, fmt.Sprintf("runner-%d", n), place, phase, loss)
					})
				}
			}
		}
	})
}

func commandLoss(t *testing.T, s *store.Store, clk *clock.Fake, exec storetest.Exec, caller, owner *Hub, url, name, place, phase, loss string) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	identity := enroll(t, owner, issue(t, owner, name), pub, 200)
	caps := runnerproto.Capabilities{Tools: []string{"run_command"}, CommandRevision: strings.Repeat("a", 64), CommandUID: "1000", CommandContainers: []string{"app"}, CommandSecrets: true}
	// The hub looks at the queue by itself when a runner connects. Once that look has sent this call,
	// only the test sends, so nothing can take the command before it's interrupted.
	first := waiting(t, s, clk, identity.RunnerID, "host_info", nil)
	peer := connectAs(t, url, identity.RunnerID, priv, "ready", caps)
	defer peer.CloseNow()
	looked, err := runnerproto.Read(ctx, peer)
	check(err)
	if looked.Call == nil || looked.Call.ID != first {
		t.Fatalf("got %+v, want the call that waited", looked)
	}
	var c *connection
	eventually(t, func() bool {
		owner.mu.Lock()
		defer owner.mu.Unlock()
		c = owner.connections[identity.RunnerID]
		return c != nil
	})
	gate := &pausedRead{resume: make(chan struct{})}
	service := &requests.Service{DB: s, Secrets: gate}
	owner.d.Requests = service
	var denied atomic.Bool
	owner.d.Ready = func(context.Context, domain.ToolCall) error {
		if denied.Load() {
			return requests.Stopped("scripts aren't allowed any more")
		}
		return nil
	}
	cfg := requests.Catalog{Secrets: []requests.RequestSecret{{Name: "key", Runners: []string{name}}}}
	_, err = service.Save(ctx, domain.System, requests.Settings{}, cfg)
	check(err)
	settings, err := service.Load(ctx)
	check(err)
	access, err := service.CommandAccess(ctx, settings, name, runnerproto.Arguments{"secrets": "TOKEN=key"})
	check(err)
	args := map[string]any{"command": "true", "expected": "ok", "seconds": 5, "secrets": "TOKEN=key", "_secretVersion": access.Version}
	if place == "host" {
		args["uid"] = "1000"
	} else {
		args["container"] = "app"
		args["containerId"] = strings.Repeat("c", 64)
		args["image"] = "sha256:" + strings.Repeat("d", 64)
		args["user"] = "root"
	}
	raw, err := json.Marshal(args)
	check(err)
	inc := domain.Incident{Title: "Loss", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
	check(s.CreateIncident(ctx, &inc))
	run := domain.Run{IncidentID: inc.ID, Engine: "claude-code", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued}
	check(s.CreateRun(ctx, &run))
	now := clk.Now()
	end := now.Add(time.Minute)
	call := domain.ToolCall{IncidentID: &inc.ID, RunID: &run.ID, Tool: "run_command", RunnerID: &identity.RunnerID, Actor: domain.AgentActor(run.ID), Class: domain.ClassDangerous, Decision: domain.EffectAsk, DecidedBy: "user", DecidedAt: &now, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &end, Reason: "repair", Args: raw}
	check(s.InsertToolCall(ctx, &call))
	check(s.BindScript(ctx, call, call.RunnerVersion(caps.CommandRevision)))
	_, err = caller.queue(ctx, domain.RunnerCall{ID: call.ID, RunnerID: identity.RunnerID, Tool: call.Tool, Args: raw, DeadlineAt: end})
	check(err)
	interrupt := func() {
		switch loss {
		case "stop":
			exec("UPDATE responder_runs SET status='stopped',ended_at=? WHERE id=?", now.UnixMilli(), run.ID)
		case "switch off":
			check(s.SwitchResponder(ctx, true))
			check(s.SwitchResponder(ctx, false))
		case "takeover":
			exec("UPDATE incidents SET owner_kind='user',owner_id='person' WHERE id=?", inc.ID)
		case "resolve":
			exec("UPDATE incidents SET status='resolved' WHERE id=?", inc.ID)
		case "config", "reconnect":
			next := c.runner
			next.Tools = append([]domain.ToolSpec(nil), next.Tools...)
			next.Tools[0].ScriptRevision = strings.Repeat("b", 64)
			_, err := s.ConnectRunner(ctx, "caller", next)
			check(err)
		case "disconnect":
			_, err := s.DisconnectRunner(ctx, identity.RunnerID, "sender", c.at)
			check(err)
		case "access":
			_, err := service.Save(ctx, domain.System, settings, requests.Catalog{})
			check(err)
		case "policy":
			denied.Store(true)
		}
	}
	if phase == "before read" {
		interrupt()
	}
	check(owner.sendQueued(ctx, c))
	if phase != "before read" {
		eventually(t, func() bool { return gate.reads.Load() > 0 })
		audit, err := s.Audit(ctx, 0, 1)
		check(err)
		if len(audit) != 1 || audit[0].Action != "secret.use" || !strings.Contains(string(audit[0].Data), call.ID) {
			t.Fatal("read before recording secret use")
		}
		probe := domain.RunnerCall{ID: "probe-" + name, RunnerID: identity.RunnerID, Tool: "host_info", Args: []byte("{}"), DeadlineAt: end}
		_, err = caller.queue(ctx, probe)
		check(err)
		check(owner.sendQueued(ctx, c))
		message, err := runnerproto.Read(ctx, peer)
		check(err)
		if message.Call == nil || message.Call.ID != probe.ID || len(message.Call.Values) != 0 {
			t.Fatal("slow secret read blocked another call")
		}
		if phase == "during read" {
			interrupt()
		}
	}
	close(gate.resume)
	eventually(t, func() bool { _, busy := c.fetching.Load(call.ID); return !busy })
	if phase == "after claim" {
		msg, err := runnerproto.Read(ctx, peer)
		check(err)
		if msg.Call == nil || msg.Call.ID != call.ID || !msg.Call.Authentic(identity.PublicKey, identity.RunnerID) {
			t.Fatal("missing signed call")
		}
		interrupt()
	}
	result, err := caller.giveUp(ctx, call.ID, context.Canceled)
	if phase == "after claim" {
		if result.NotSent || err == nil {
			t.Fatal("claimed call must be unknown")
		}
	} else if err != nil || !result.NotSent {
		t.Fatal("unclaimed call must be not run")
	} else if loss == "policy" && result.Output != "It didn't run, because scripts aren't allowed any more." {
		t.Fatal(result.Output)
	}
	if gate.reads.Load() > 1 || phase == "before read" && gate.reads.Load() != 0 {
		t.Fatal("unexpected secret read")
	}
	claimed, err := s.ClaimRunnerCall(ctx, call.ID, "sender", c.at)
	check(err)
	if claimed {
		t.Fatal("claimed twice")
	}
	if phase == "after claim" && loss == "stop" {
		check(owner.acceptResult(ctx, c, runnerproto.Result{ID: call.ID, Output: "private-command-marker"}))
		stored, err := s.RunnerDispatch(ctx, call.ID)
		check(err)
		if stored.Output != "[redacted]" {
			t.Fatal("owner stored an unmasked result")
		}
		if _, ok := owner.masks.Load(call.ID); ok {
			t.Fatal("retained mask after answer")
		}
	}
}

// Without a secret there's nothing to fetch, and the same last check. Nothing has been saved about
// secrets here.
func TestTheLastCheckOfEveryCommand(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		h := testHub(t, s, clk, "one")
		var why atomic.Pointer[error]
		h.d.Ready = func(context.Context, domain.ToolCall) error {
			if err := why.Load(); err != nil {
				return *err
			}
			return nil
		}
		server := listen(t, h)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, h, issue(t, h, "db"), pub, 200)
		revision := strings.Repeat("a", 64)
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{Tools: []string{"run_command", "docker_network_connect"}, CommandRevision: revision, CommandUID: "1000", CommandContainers: []string{"app"}, CommandNetworks: []string{"edge"}})
		var c *connection
		eventually(t, func() bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			c = h.connections[identity.RunnerID]
			return c != nil
		})
		check := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		var decided func(*domain.ToolCall)
		send := func(tool, args string, inc domain.Incident, by *domain.Run) string {
			t.Helper()
			now := clk.Now()
			end := now.Add(time.Minute)
			call := domain.ToolCall{IncidentID: &inc.ID, Tool: tool, RunnerID: &identity.RunnerID, Actor: domain.UserActor("usr_1"), Class: runnerproto.Builtins[tool].Class, Decision: domain.EffectAsk, DecidedBy: "usr_1", DecidedAt: &now, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &end, Reason: "repair", Args: []byte(args)}
			if by != nil {
				call.RunID, call.Actor = &by.ID, domain.AgentActor(by.ID)
			}
			if decided != nil {
				decided(&call)
			}
			check(s.InsertToolCall(ctx, &call))
			check(s.BindScript(ctx, call, call.RunnerVersion(revision)))
			check(s.QueueRunnerCall(ctx, domain.RunnerCall{ID: call.ID, RunnerID: identity.RunnerID, Tool: tool, Args: call.Args, DeadlineAt: end}))
			check(h.sendQueued(ctx, c))
			return call.ID
		}
		byRule := func(tool, args string, inc domain.Incident, by *domain.Run, rule string) string {
			t.Helper()
			decided = func(c *domain.ToolCall) {
				c.Decision, c.RuleID, c.DecidedBy, c.DecidedAt = domain.EffectAllow, rule, "", nil
			}
			defer func() { decided = nil }()
			return send(tool, args, inc, by)
		}
		arrives := func(id string) {
			t.Helper()
			m, err := runnerproto.Read(ctx, peer)
			check(err)
			if m.Call == nil || m.Call.ID != id || !m.Call.Authentic(identity.PublicKey, identity.RunnerID) {
				t.Fatalf("%+v", m)
			}
		}
		hash := strings.Repeat("c", 64)
		for tool, args := range map[string]string{
			"run_command":            `{"command":"true","expected":"ok","seconds":5,"uid":"1000"}`,
			"docker_network_connect": `{"container":"app","network":"edge","expected":"ok","containerId":"` + hash + `","image":"sha256:` + hash + `"}`,
		} {
			inc := domain.Incident{Title: tool, Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
			check(s.CreateIncident(ctx, &inc))
			run := domain.Run{IncidentID: inc.ID, Engine: "claude-code", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued}
			check(s.CreateRun(ctx, &run))
			arrives(send(tool, args, inc, &run))
			var no error = requests.Stopped("commands aren't allowed any more")
			why.Store(&no)
			id := send(tool, args, inc, &run)
			why.Store(nil)
			h.wantUnsent(t, id, "It didn't run, because commands aren't allowed any more.")

			// A rule can say yes too, but it has to be one. A script with a secret takes a person.
			for _, by := range []struct{ rule, secrets, why string }{{"rul_1", "", ""}, {"", "", "changed while the call waited"}, {"rul_1", `,"secrets":"TOKEN=key"`, "A person has to approve each script that gets a secret."}} {
				if by.secrets != "" && tool != "run_command" {
					continue
				}
				id := byRule(tool, strings.TrimSuffix(args, "}")+by.secrets+"}", inc, &run, by.rule)
				if by.why == "" {
					arrives(id)
					continue
				}
				eventually(t, func() bool { _, busy := c.fetching.Load(id); return !busy })
				h.wantUnsent(t, id, by.why)
			}

			// The switch is for the responder, not for what a person asked for.
			check(s.SwitchResponder(ctx, true))
			h.wantUnsent(t, send(tool, args, inc, &run), "switched off")
			arrives(send(tool, args, inc, nil))
			check(s.SwitchResponder(ctx, false))
		}
	})
}
