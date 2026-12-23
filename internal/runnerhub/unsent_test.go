package runnerhub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// waiting is a call that was allowed while its runner was away.
func waiting(t *testing.T, s *store.Store, clk *clock.Fake, runnerID, tool string, run *domain.Run, revision ...string) string {
	t.Helper()
	now := clk.Now()
	deadline := now.Add(time.Minute)
	call := &domain.ToolCall{Actor: domain.UserActor("usr_1"), Tool: tool, Class: domain.ClassOperate, Args: []byte("{}"), RunnerID: &runnerID,
		Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &deadline}
	if run != nil {
		call.Actor, call.RunID, call.IncidentID = domain.AgentActor(run.ID), &run.ID, &run.IncidentID
	}
	if err := s.InsertToolCall(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	// Before it's queued, as in the product: a hub can look at the queue at any time.
	for _, r := range revision {
		if err := s.BindScript(t.Context(), *call, r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.QueueRunnerCall(t.Context(), domain.RunnerCall{ID: call.ID, RunnerID: runnerID, Tool: tool, Args: call.Args, DeadlineAt: deadline}); err != nil {
		t.Fatal(err)
	}
	return call.ID
}

func (h *Hub) wantUnsent(t *testing.T, callID, why string) {
	t.Helper()
	eventually(t, func() bool {
		row, err := h.d.Store.RunnerDispatch(t.Context(), callID)
		if err != nil || row.Status == domain.RunnerCallSent {
			t.Fatal("the call was sent", err)
		}
		return row.Withdrawn() && strings.Contains(row.Output, why)
	})
}

func TestSwitchedOffWhileARunnerWasAway(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), pk, 200)
		i := &domain.Incident{Title: "x", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
		if err := s.CreateIncident(t.Context(), i); err != nil {
			t.Fatal(err)
		}
		run := &domain.Run{IncidentID: i.ID, Engine: "claude-code", Mode: domain.ModeAssist, Status: domain.RunQueued}
		if err := s.CreateRun(t.Context(), run); err != nil {
			t.Fatal(err)
		}
		for _, back := range []bool{false, true} { // still off, and on again
			theirs := waiting(t, s, clk, r.RunnerID, "docker_restart", run)
			mine := waiting(t, s, clk, r.RunnerID, "docker_restart", nil)
			if err := s.SwitchResponder(t.Context(), true); err != nil {
				t.Fatal(err)
			}
			if back {
				if err := s.SwitchResponder(t.Context(), false); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			m, err := runnerproto.Read(ctx, connect(t, srv.URL, r.RunnerID, sk, "ready"))
			cancel()
			if err != nil || m.Call == nil || m.Call.ID != mine {
				t.Fatalf("on again %v: got %+v %v, want the person's call", back, m.Call, err)
			}
			h.wantUnsent(t, theirs, "switched off")
		}
	})
}

// A call that was allowed before the runner could say what a script does can't be matched
// with what the script does now.
func TestRunnerUpgradedWhileAScriptWaited(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), pk, 200)
		older := runnerproto.Capabilities{Scripts: map[string]domain.ToolClass{"tidy": domain.ClassOperate}}
		newer := older
		newer.ScriptDetails = map[string]runnerproto.ScriptDetails{"tidy": {Revision: strings.Repeat("a", 64)}}
		read := func(host runnerproto.Capabilities) *runnerproto.Call {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			m, err := runnerproto.Read(ctx, connectAs(t, srv.URL, r.RunnerID, sk, "ready", host))
			if err != nil {
				t.Fatal(err)
			}
			return m.Call
		}

		call := waiting(t, s, clk, r.RunnerID, "script_tidy", nil)
		if got := read(older); got.ID != call || got.Revision != "" {
			t.Fatalf("an older runner got %+v", got)
		}
		unbound := waiting(t, s, clk, r.RunnerID, "script_tidy", nil)
		bound := waiting(t, s, clk, r.RunnerID, "script_tidy", nil, strings.Repeat("a", 64))
		if got := read(newer); got.ID != bound || got.Revision != strings.Repeat("a", 64) {
			t.Fatalf("got %+v, want the call for this version of the script", got)
		}
		h.wantUnsent(t, unbound, "changed")
	})
}

// An older runner says nothing about what a script does, but it still says which scripts it
// has and how dangerous each is.
func TestScriptGoneOrReclassifiedWhileItsCallWaited(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), pk, 200)
		for _, now := range []map[string]domain.ToolClass{nil, {"tidy": domain.ClassDangerous}} {
			call := waiting(t, s, clk, r.RunnerID, "script_tidy", nil)
			connectAs(t, srv.URL, r.RunnerID, sk, "ready", runnerproto.Capabilities{Scripts: now})
			h.wantUnsent(t, call, "changed")
		}
	})
}

// A connection that was replaced knows only what the runner offered back then, and it can
// still be sending.
func TestAReplacedConnectionWithdrawsNothing(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		one, two := testHub(t, s, clk, "one"), testHub(t, s, clk, "two")
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, one, issue(t, one, "db"), pk, 200)
		offering := func(revision string) runnerproto.Capabilities {
			return runnerproto.Capabilities{Scripts: map[string]domain.ToolClass{"tidy": domain.ClassOperate},
				ScriptDetails: map[string]runnerproto.ScriptDetails{"tidy": {Revision: strings.Repeat(revision, 64)}}}
		}
		current := func(h *Hub) (c *connection) {
			eventually(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); c = h.connections[r.RunnerID]; return c != nil })
			return c
		}
		connectAs(t, listen(t, one).URL, r.RunnerID, sk, "ready", offering("a"))
		old := current(one)
		clk.Advance(time.Second)
		conn := connectAs(t, listen(t, two).URL, r.RunnerID, sk, "ready", offering("b"))
		call := waiting(t, s, clk, r.RunnerID, "script_tidy", nil, strings.Repeat("b", 64))
		if err := one.sendQueued(t.Context(), old); err != nil {
			t.Fatal(err)
		}
		current(two).wake()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if m, err := runnerproto.Read(ctx, conn); err != nil || m.Call == nil || m.Call.ID != call {
			row, _ := s.RunnerDispatch(t.Context(), call)
			t.Fatal(row.Status, row.Output, err)
		}
	})
}

func TestManyDescribedScriptsConnect(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), pk, 200)
		host := runnerproto.Capabilities{Scripts: map[string]domain.ToolClass{}, ScriptDetails: map[string]runnerproto.ScriptDetails{}, ScriptTimeoutsMS: map[string]int64{}}
		for n := range runnerproto.MaxScripts {
			name := fmt.Sprintf("%040d", n)
			host.Scripts[name] = domain.ClassDangerous
			host.ScriptTimeoutsMS[name] = runnerproto.MaxScriptTimeout.Milliseconds()
			host.ScriptDetails[name] = runnerproto.ScriptDetails{Description: strings.Repeat("x", 300), Revision: strings.Repeat("a", 64),
				Args: map[string]runnerproto.ScriptArg{"x": {Description: strings.Repeat("y", 1500), Values: []string{"a"}}}}
		}
		connectAs(t, srv.URL, r.RunnerID, sk, "ready", host)
		row, err := s.Runner(t.Context(), r.RunnerID)
		if err != nil || len(row.Tools) != runnerproto.MaxScripts {
			t.Fatal(len(row.Tools), err)
		}
	})
}
