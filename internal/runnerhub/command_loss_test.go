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
				for _, loss := range []string{"stop", "switch off", "takeover", "resolve", "config", "reconnect", "disconnect", "access"} {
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
	peer := connectAs(t, url, identity.RunnerID, priv, "ready", caps)
	defer peer.CloseNow()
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
	cfg := requests.Catalog{Secrets: []requests.RequestSecret{{Name: "key", Runners: []string{name}}}}
	_, err := service.Save(ctx, domain.System, requests.Settings{}, cfg)
	check(err)
	settings, err := service.Load(ctx)
	check(err)
	version, err := settings.CommandVersion(name, "TOKEN=key")
	check(err)
	args := map[string]any{"command": "true", "expected": "ok", "seconds": 5, "secrets": "TOKEN=key", "_secretVersion": version}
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
