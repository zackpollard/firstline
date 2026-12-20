package runnerhub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

type failingPublisher struct{}

func (failingPublisher) Publish(context.Context, string, string, string, any) error {
	return errors.New("event unavailable")
}

func TestEventRollbackAndTimeout(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		h := testHub(t, s, clk, "r")
		key, _, _ := ed25519.GenerateKey(rand.Reader)
		token := issue(t, h, "host")
		healthy := h.d.Publisher
		h.d.Publisher = failingPublisher{}
		enroll(t, h, token, key, 500)
		h.d.Publisher = healthy
		identity := enroll(t, h, token, key, 200)
		r, _ := s.Runner(ctx, identity.RunnerID)
		at, err := s.ConnectRunner(ctx, "r", r)
		if err != nil {
			t.Fatal(err)
		}
		h.d.Publisher = failingPublisher{}
		waiting, stop := context.WithCancel(ctx)
		call := func(wantNotSent bool) error {
			result, err := h.Call(waiting, r.ID, "call", "host_info", []byte("{}"), time.Minute)
			if result.NotSent != wantNotSent {
				t.Errorf("wrong delivery status: %+v, %v", result, err)
			}
			return err
		}
		if err := call(true); err == nil {
			t.Fatal("queued work without an event")
		}
		if _, err := s.RunnerDispatch(ctx, "call"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		h.d.Publisher = healthy
		done := make(chan error, 1)
		go func() { done <- call(false) }()
		eventually(t, func() bool {
			row, err := s.RunnerDispatch(ctx, "call")
			return err == nil && row.Status == domain.RunnerCallQueued
		})
		if ok, err := s.ClaimRunnerCall(ctx, "call", "r", at); err != nil || !ok {
			t.Fatal(err)
		}
		if ok, err := s.ClaimRunnerCall(ctx, "call", "r", at); err != nil || ok {
			t.Fatal("claimed twice", err)
		}
		queued := domain.RunnerCall{ID: "expired", RunnerID: r.ID, Tool: "host_info", Args: []byte("{}"), DeadlineAt: clk.Now().Add(time.Minute)}
		if err := s.QueueRunnerCall(ctx, queued); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Minute + 2*time.Second)
		stop()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if ok, err := s.ClaimRunnerCall(ctx, "expired", "r", at); err != nil || ok {
			t.Fatal("expired call sent", err)
		}
		events, err := s.EventsAfter(ctx, 0, 100)
		if err != nil || events[len(events)-1].Type != core.EventRunnerCall {
			t.Fatal(err)
		}
		c := &connection{runner: r, at: at}
		result := runnerproto.Result{ID: "call", Output: "late"}
		h.d.Publisher = failingPublisher{}
		if err := h.acceptResult(ctx, c, result); err == nil {
			t.Fatal("acknowledged failed result commit")
		}
		row, err := s.RunnerDispatch(ctx, "call")
		if err != nil || row.Status != domain.RunnerCallSent || row.Output != "" {
			t.Fatal(row, err)
		}
		fresh := testHub(t, s, clk, "new")
		c.at, err = s.ConnectRunner(ctx, "new", r)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []runnerproto.Result{{ID: "call", Output: strings.Repeat("x", 129<<10)}, {ID: "expired"}, {ID: "bogus id"}} {
			if err := fresh.acceptResult(ctx, c, bad); err == nil {
				t.Fatal("accepted invalid result")
			}
		}
		if err := fresh.acceptResult(ctx, c, result); err != nil {
			t.Fatal(err)
		}
		row, err = s.RunnerDispatch(ctx, "call")
		if err != nil || row.Output != "late" || row.ClaimedBy != "r" {
			t.Fatal(row, err)
		}
	})
}

func TestResultMustBelongToAuthenticatedHost(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		h := testHub(t, s, clk, "r")
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		a := enroll(t, h, issue(t, h, "one"), pk, 200)
		other, _, _ := ed25519.GenerateKey(rand.Reader)
		b := enroll(t, h, issue(t, h, "two"), other, 200)
		target, _ := s.Runner(ctx, b.RunnerID)
		at, err := s.ConnectRunner(ctx, "r", target)
		if err != nil {
			t.Fatal(err)
		}
		row := domain.RunnerCall{ID: "call", RunnerID: b.RunnerID, Tool: "host_info", Args: []byte("{}"), DeadlineAt: clk.Now().Add(time.Minute)}
		if err := s.QueueRunnerCall(ctx, row); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.ClaimRunnerCall(ctx, row.ID, "r", at); err != nil || !ok {
			t.Fatal(err)
		}
		srv := listen(t, h)
		for _, raw := range []string{
			`{"version":1,"type":"result","result":{"id":"call","output":"wrong runner"}}`,
			`{"version":2,"type":"result","result":{"id":"call"}}`,
			`{"version":1,"type":"result","result":{"id":"call","output":"` + "\xff" + `"}}`,
			`{"version":1,"type":"result","result":{"id":"call","extra":1}}`,
			strings.Repeat("x", runnerproto.MaxFrame+1),
		} {
			conn := connect(t, srv.URL, a.RunnerID, sk, "ready")
			deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
			_ = conn.Write(deadline, websocket.MessageText, []byte(raw))
			_, _, err := conn.Read(deadline)
			if err == nil || deadline.Err() != nil {
				t.Fatal("expected disconnect")
			}
			cancel()
		}
		got, err := s.RunnerDispatch(ctx, "call")
		if err != nil || got.Status != domain.RunnerCallSent || got.Output != "" {
			t.Fatal(got, err)
		}
	})
}
