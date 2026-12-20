package runnerhub

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// A host that stops reading, by accident or on purpose, must not hold up the others.
func TestStalledRunnerDelaysOnlyItself(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		key, private, _ := ed25519.GenerateKey(rand.Reader)
		stalled := enroll(t, h, issue(t, h, "stalled"), key, 200)
		otherKey, otherPrivate, _ := ed25519.GenerateKey(rand.Reader)
		healthy := enroll(t, h, issue(t, h, "healthy"), otherKey, 200)
		connect(t, srv.URL, stalled.RunnerID, private, "ready") // and never reads again
		conn := connect(t, srv.URL, healthy.RunnerID, otherPrivate, "ready")
		eventually(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.connections) == 2 })
		// More than the socket buffers hold.
		large := []byte(`{"pad":"` + strings.Repeat("x", 60<<10) + `"}`)
		for i := range 200 {
			if err := s.QueueRunnerCall(ctx, domain.RunnerCall{ID: fmt.Sprintf("a%03d", i), RunnerID: stalled.RunnerID, Tool: "host_info", Args: large, DeadlineAt: clk.Now().Add(time.Minute)}); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.QueueRunnerCall(ctx, domain.RunnerCall{ID: "z", RunnerID: healthy.RunnerID, Tool: "host_info", Args: []byte("{}"), DeadlineAt: clk.Now().Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
		serve(t, h)
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		m, err := runnerproto.Read(read, conn)
		if err != nil || m.Call == nil || m.Call.ID != "z" {
			t.Fatal("the healthy runner got no call", err)
		}
	})
}

// Old rows in runner_calls are pruned. A host that was off for a week still holds its
// result, and would be cut off each time it offered it.
func TestResultOfAForgottenCallIsConfirmed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		key, private, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), key, 200)
		conn := connect(t, srv.URL, r.RunnerID, private, "ready")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := runnerproto.Write(ctx, conn, runnerproto.Message{Type: "result", Result: &runnerproto.Result{ID: "pruned", Output: "old"}}); err != nil {
			t.Fatal(err)
		}
		if m, err := runnerproto.Read(ctx, conn); err != nil || m.Ack != "pruned" {
			t.Fatal(m, err)
		}
	})
}

func TestCallThatNeverReachedARunnerIsWithdrawn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		key, private, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), key, 200)
		call := func(ctx context.Context, id string) (core.RunnerResult, error) {
			return h.Call(ctx, r.RunnerID, id, "host_info", []byte("{}"), time.Minute)
		}
		queued := func(id string) func() bool {
			return func() bool {
				row, err := s.RunnerDispatch(t.Context(), id)
				return err == nil && row.Status == domain.RunnerCallQueued
			}
		}
		type answer struct {
			core.RunnerResult
			err error
		}
		answers := make(chan answer, 2)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() { out, err := call(ctx, "stopped"); answers <- answer{out, err} }()
		eventually(t, queued("stopped"))
		cancel()
		if a := <-answers; a.err != nil || !a.NotSent || !a.IsError || !strings.Contains(a.Output, "didn't run") {
			t.Fatal(a)
		}
		go func() { out, err := call(t.Context(), "offline"); answers <- answer{out, err} }()
		eventually(t, queued("offline"))
		clk.Advance(time.Minute + 2*time.Second)
		if a := <-answers; a.err != nil || !a.NotSent || !a.IsError || !strings.Contains(a.Output, "didn't run") {
			t.Fatal(a)
		}
		clk.Advance(-2 * time.Minute) // a replica whose clock is behind must not send them either
		srv := listen(t, h)
		conn := connect(t, srv.URL, r.RunnerID, private, "ready")
		serve(t, h)
		read, stop := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer stop()
		if m, err := runnerproto.Read(read, conn); err == nil {
			t.Fatal("sent a call nobody is waiting for", m.Call)
		}
	})
}

// Losing the reply must not cost the operator a new token and a runner to delete.
func TestEnrollmentCanBeRetried(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		token := issue(t, h, "db")
		key, _, _ := ed25519.GenerateKey(rand.Reader)
		other, _, _ := ed25519.GenerateKey(rand.Reader)
		first := enroll(t, h, token, key, 200)
		if again := enroll(t, h, token, key, 200); again.RunnerID != first.RunnerID || !bytes.Equal(again.PublicKey, first.PublicKey) {
			t.Fatal(again)
		}
		enroll(t, h, token, other, 403)
		enroll(t, h, "flr_guess", key, 403)
		rows, err := s.Runners(t.Context())
		if err != nil || len(rows) != 1 {
			t.Fatal(rows, err)
		}
		if err := h.Revoke(t.Context(), domain.System, first.RunnerID); err != nil {
			t.Fatal(err)
		}
		enroll(t, h, token, key, 403)
		second := issue(t, h, "web")
		enroll(t, h, second, other, 200)
		clk.Advance(time.Hour)
		enroll(t, h, second, other, 403)
	})
}

func TestFailuresAreLogged(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		var log bytes.Buffer
		h.d.Log = slog.New(slog.NewTextHandler(&log, nil))
		token := issue(t, h, "db")
		key, _, _ := ed25519.GenerateKey(rand.Reader)
		h.d.Publisher = failingPublisher{}
		enroll(t, h, token, key, 500)
		if out := log.String(); !strings.Contains(out, "event unavailable") || strings.Contains(out, token) {
			t.Fatal(out)
		}
	})
}

// eventful always has another event ready, so a call is nearly always looking at its row.
type eventful struct{ callID string }

func (e eventful) Subscribe(...string) (<-chan domain.Event, func()) {
	events, stop := make(chan domain.Event), make(chan struct{})
	go func() {
		for {
			select {
			case events <- domain.Event{ObjectID: e.callID}:
			case <-stop:
				return
			}
		}
	}()
	return events, func() { close(stop) }
}

func TestCallStoppedAtAnyMomentIsWithdrawn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		key, _, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), key, 200)
		for i := range 40 {
			id := fmt.Sprintf("call%d", i)
			h.d.Subscriber = eventful{id}
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(time.Duration(i)*500*time.Microsecond, cancel)
			_, _ = h.Call(ctx, r.RunnerID, id, "host_info", []byte("{}"), time.Minute)
			if row, err := s.RunnerDispatch(t.Context(), id); err == nil && row.Status == domain.RunnerCallQueued {
				t.Fatalf("%s can still run", id)
			}
		}
	})
}

// The runner was reconnecting when the tool's time ran out.
func TestALateResultIsStillTheResult(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		key, _, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, h, issue(t, h, "db"), key, 200)
		r, err := s.Runner(t.Context(), identity.RunnerID)
		if err != nil {
			t.Fatal(err)
		}
		c := &connection{runner: r}
		if c.at, err = s.ConnectRunner(t.Context(), "one", r); err != nil {
			t.Fatal(err)
		}
		type answer struct {
			core.RunnerResult
			err error
		}
		done := make(chan answer, 1)
		go func() {
			out, err := h.Call(t.Context(), r.ID, "call", "host_info", []byte("{}"), time.Minute)
			done <- answer{out, err}
		}()
		eventually(t, func() bool {
			ok, err := s.ClaimRunnerCall(t.Context(), "call", "one", c.at)
			return err == nil && ok
		})
		clk.Advance(time.Minute + 5*time.Second)
		select {
		case got := <-done:
			t.Fatalf("gave up on a live call: %+v", got)
		case <-time.After(1500 * time.Millisecond): // it looks at the row every second
		}
		if err := h.acceptResult(t.Context(), c, runnerproto.Result{ID: "call", Output: "restarted"}); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.err != nil || got.Output != "restarted" {
			t.Fatalf("%+v", got)
		}
	})
}
