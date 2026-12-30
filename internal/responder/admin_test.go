package responder

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

func TestReady(t *testing.T) {
	cases := map[string]struct {
		change func(h *harness)
		want   string // the problem, or "" when ready
	}{
		"ready":         {change: func(*harness) {}},
		"off":           {change: func(h *harness) { h.settings.s.Responder.Enabled = false }, want: "turned off"},
		"not installed": {change: func(h *harness) { h.engine.status.Installed = false }, want: "isn't installed"},
		"installing":    {change: func(h *harness) { h.engine.status.Installing = true }, want: "being installed"},
		"signed out":    {change: func(h *harness) { h.engine.status.SignedIn = false }, want: "isn't signed in"},
		"plan limit":    {change: func(h *harness) { h.engine.status.Problem = "The plan is used up." }, want: "used up"},
		"no engine":     {change: func(h *harness) { h.settings.s.Responder.Engine = "anthropic" }, want: "no engine called"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := newSQLite(t)
			c.change(h)
			if got := h.service.Ready(h.ctx); got != (c.want == "") {
				t.Errorf("Ready is %v", got)
			}
			st, err := h.service.Status(h.ctx)
			must(t, err)
			if st.Ready != (c.want == "") || !strings.Contains(st.Problem, c.want) || c.want == "" && st.Problem != "" {
				t.Errorf("got %+v", st)
			}
		})
	}
}

func TestReadyIsRemembered(t *testing.T) {
	h := newSQLite(t)
	h.service.Ready(h.ctx)
	h.engine.status.SignedIn = false
	if !h.service.Ready(h.ctx) {
		t.Error("asked the engine again at once")
	}
	h.clock.Advance(statusFor)
	if h.service.Ready(h.ctx) {
		t.Error("never asked again")
	}
}

func TestStatusCountsWorkingRuns(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, _ := h.engine.blocking()
		h.incident()
		h.tick()
		<-started
		st, err := h.service.Status(h.ctx)
		must(t, err)
		if st.Running != 1 {
			t.Errorf("got %d running, want 1", st.Running)
		}
	})
}

func TestTheEngineTestHasNoTools(t *testing.T) {
	h := newSQLite(t)
	h.engine.set(func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
		if s.MCPURL != "" || s.Token != "" || s.RunID != "" {
			t.Errorf("a test got access to tools: %+v", s)
		}
		return h.engine.take(s, inbox), sink.Text(ctx, "I'm ready.")
	})
	reply, err := h.service.TestEngine(h.ctx)
	must(t, err)
	if reply != "I'm ready." {
		t.Errorf("got %q", reply)
	}

	h.engine.failing(engines.Failed(engines.FailureSignedOut, "Claude Code isn't signed in."))
	_, err = h.service.TestEngine(h.ctx)
	if _, invalid := errors.AsType[*domain.InvalidError](err); !invalid || err.Error() != "Claude Code isn't signed in." {
		t.Errorf("got %v, want the reason in an error people see", err)
	}
}

func TestInstallRunsInTheBackground(t *testing.T) {
	h := newSQLite(t)
	entered, done := make(chan struct{}), make(chan error, 1)
	h.engine.install = func(ctx context.Context) error {
		close(entered)
		time.Sleep(20 * time.Millisecond)
		done <- ctx.Err()
		return nil
	}
	ctx, cancel := context.WithCancel(h.ctx)
	must(t, h.service.Install(ctx, domain.UserActor(h.user.ID), "claude-code"))
	<-entered
	cancel() // the request is over
	if err := <-done; err != nil {
		t.Errorf("the installer was cut off with the request: %v", err)
	}
	audit, err := h.store.Audit(h.ctx, 0, 10)
	must(t, err)
	if len(audit) != 1 || audit[0].Action != "responder.install" {
		t.Errorf("got audit %+v", audit)
	}

	h.engine.status.Installing = true
	if err := h.service.Install(h.ctx, domain.System, "claude-code"); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("installing twice: %v", err)
	}
}

func TestInstallTakesOnlyTheEngineThatWasAskedFor(t *testing.T) {
	h := newSQLite(t)
	installed := make(chan string, 1)
	installs := func(kind string) *fakeEngine {
		return &fakeEngine{install: func(context.Context) error { installed <- kind; return nil }}
	}
	var registry integration.Registry[engines.Engine]
	registry.Register(fakeInfo("first", "First"), installs("first"))
	registry.Register(fakeInfo("second", "Second"), installs("second"))
	api := fakeInfo("remote", "Remote")
	api.Capabilities = nil
	registry.Register(api, installs("remote"))
	d := h.service.d
	d.Engines = &registry
	service := New(d)

	must(t, service.Install(h.ctx, domain.System, "second"))
	if got := <-installed; got != "second" {
		t.Errorf("installed %s", got)
	}
	audit, err := h.store.Audit(h.ctx, 0, 10)
	must(t, err)
	if len(audit) != 1 || audit[0].ObjectID != "second" {
		t.Errorf("got audit %+v", audit)
	}
	for kind, want := range map[string]string{"remote": "Remote needs no installing.", "gone": "doesn't exist in this version of Firstline"} {
		if err := service.Install(h.ctx, domain.System, kind); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", kind, err)
		}
	}
}

// Paging asks on every tick, for incidents that have nothing to do with the engine.
func TestReadyDoesntWaitForASlowEngine(t *testing.T) {
	h := newSQLite(t)
	if !h.service.Ready(h.ctx) {
		t.Fatal("not ready")
	}
	asked, answer := make(chan struct{}, 8), make(chan struct{})
	h.engine.onStatus = func() { asked <- struct{}{}; <-answer }
	h.clock.Advance(statusFor)
	start := time.Now()
	for range 3 {
		if !h.service.Ready(h.ctx) {
			t.Error("forgot the last answer")
		}
	}
	if took := time.Since(start); took > 2*statusWait {
		t.Errorf("waited %s", took)
	}
	if n := len(asked); n != 1 {
		t.Errorf("asked %d times at once", n)
	}
	h.clock.Advance(statusFor)
	h.engine.mu.Lock()
	h.engine.status.SignedIn = false
	h.engine.mu.Unlock()
	close(answer)
	within(t, "the new answer", func() bool { return !h.service.Ready(h.ctx) })
	if n := len(asked); n != 1 {
		t.Errorf("asked again though the answer had only just come: %d", n)
	}
}

// It runs beside the loops, so nothing else would catch it.
func TestAnEngineThatPanicsIsntReady(t *testing.T) {
	h := newSQLite(t)
	h.engine.onStatus = func() { h.engine.onStatus = nil; panic("broken engine") }
	if h.service.Ready(h.ctx) {
		t.Error("it's ready")
	}
	h.clock.Advance(statusFor)
	if !h.service.Ready(h.ctx) {
		t.Error("it never asked again")
	}
}
