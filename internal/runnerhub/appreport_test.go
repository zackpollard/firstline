package runnerhub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// runnerAppMonitor makes an app monitor that names the request and reads id/message entries.
func runnerAppMonitor(name, request string) domain.Monitor {
	return domain.Monitor{
		Name: name, Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: 30,
		Config: domain.MonitorConfig{
			Request: request,
			Read:    &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}},
		},
	}
}

// askResult is what a goroutine asking from a runner sends back.
type askResult struct {
	answer core.AppAnswer
	err    error
}

// hubPair sets up a caller and an owner hub on one store, with the requests service wired.
func hubPair(t *testing.T, s *store.Store, clk *clock.Fake, secrets map[string]string) (*Hub, *Hub) {
	t.Helper()
	caller, owner := testHub(t, s, clk, "caller"), testHub(t, s, clk, "owner")
	service := func() *requests.Service {
		return &requests.Service{DB: s, Secrets: vault.New(s, nil, secrets), Runners: caller, Clock: clk}
	}
	caller.d.Requests, owner.d.Requests = service(), service()
	serve(t, caller)
	serve(t, owner)
	return caller, owner
}

// saveRunnerRequest saves a request that names the runner.
func saveRunnerRequest(t *testing.T, ctx context.Context, s *requests.Service, r requests.Request) {
	t.Helper()
	old, err := s.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	next := old.Catalog
	next.Requests = append(next.Requests, r)
	if _, err := s.Save(ctx, domain.System, old, next); err != nil {
		t.Fatal(err)
	}
}

// connOf returns the owner's connection for a runner.
func connOf(h *Hub, runnerID string) *connection {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.connections[runnerID]
}

// TestAskThroughRunner sends a monitor's ask through a runner connected to another
// replica. The runner side is simulated on the websocket: it reads the call, sends the
// request to a real HTTP server, and answers with the report as JSON, as the real runner does.
func TestAskThroughRunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for signed deadlines
		ctx := t.Context()
		caller, owner := hubPair(t, s, clk, nil)

		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[{"id":"1","message":"Disk full"},{"id":"2","message":"Cert soon"}]`)
		}))
		defer app.Close()
		server := listen(t, owner)

		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})

		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})

		// A report with newer rules says so, because an older runner has to refuse it: it reads calls as here,
		// without the field, and would find nothing wrong.
		named := runnerAppMonitor("Lines", "status")
		named.Config.Read.Only = map[string][]string{"downtime": {"@any"}}
		refused := make(chan askResult, 1)
		go func() {
			answer, err := caller.d.Requests.Ask(ctx, named)
			refused <- askResult{answer, err}
		}()
		first, err := runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		var known map[string]json.RawMessage
		if err := json.Unmarshal(first.Call.Args, &known); err != nil || string(known["newer"]) != "true" {
			t.Fatalf("%v %s", err, first.Call.Args)
		}
		// Neither does a replica from before those rules take it from the queue.
		waiting, err := s.RunnerDispatch(ctx, first.Call.ID)
		if err != nil {
			t.Fatal(err)
		}
		var newer requests.Order
		if err := json.Unmarshal(waiting.Args, &newer); err != nil || newer.Version+newer.ReportVersion != "" || newer.NewerVersion == "" {
			t.Fatalf("queued: %v %s", err, waiting.Args)
		}
		if err := owner.acceptResult(ctx, connOf(owner, identity.RunnerID), runnerproto.Result{
			ID: first.Call.ID, Output: runnerproto.NotRun("this runner doesn't know that kind of request. It may be too old"), IsError: true,
		}); err != nil {
			t.Fatal(err)
		}
		if got := <-refused; got.answer.Report != nil || !strings.Contains(got.answer.NotAsked, "too old") {
			t.Fatalf("%+v %v", got.answer, got.err)
		}

		answerCh := make(chan askResult, 1)
		go func() {
			answer, err := caller.d.Requests.Ask(ctx, runnerAppMonitor("Library", "status"))
			answerCh <- askResult{answer, err}
		}()

		// The runner side: read the call, check it carries the rules, and answer.
		msg, err := runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Call == nil || msg.Call.Tool != runnerproto.RequestTool {
			t.Fatalf("call: %+v", msg.Call)
		}
		if !msg.Call.Authentic(identity.PublicKey, identity.RunnerID) {
			t.Fatal("the call isn't authentic")
		}
		// What waited in the queue has no version, so a replica from before app reports refuses it
		// instead of sending the request as an ordinary one.
		queued, err := s.RunnerDispatch(ctx, msg.Call.ID)
		if err != nil {
			t.Fatal(err)
		}
		var order requests.Order
		if err := json.Unmarshal(queued.Args, &order); err != nil || order.Version != "" || order.ReportVersion == "" {
			t.Fatalf("queued: %v %s", err, queued.Args)
		}
		if err := caller.d.Requests.Unchanged(ctx, order); !errors.Is(err, requests.ErrChanged) {
			t.Fatal("a replica without app reports would send it:", err)
		}
		var req exchange.Request
		if err := json.Unmarshal(msg.Call.Args, &req); err != nil {
			t.Fatal(err)
		}
		if req.Read == nil || req.Newer {
			t.Fatalf("the request has no read rules, or an older runner would refuse it for nothing: %+v", req)
		}
		if req.URL != app.URL {
			t.Errorf("url %q, want %q", req.URL, app.URL)
		}
		if req.TimeoutSeconds != 30 {
			t.Errorf("timeout %d, want 30", req.TimeoutSeconds)
		}

		// Send the request to the app and read the report, as the runner would.
		res, err := req.SendReport(ctx, msg.Call.Values, outbound.Options{NoLocalNames: true})
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(res)
		conn := connOf(owner, identity.RunnerID)
		if conn == nil {
			t.Fatal("no connection")
		}
		if err := owner.acceptResult(ctx, conn, runnerproto.Result{
			ID: msg.Call.ID, Output: string(raw),
		}); err != nil {
			t.Fatal(err)
		}

		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatal(got.err)
			}
			if got.answer.NotAsked != "" || got.answer.Problem != "" {
				t.Fatalf("answer: %+v", got.answer)
			}
			if got.answer.Report == nil || len(got.answer.Report.Problems) != 2 {
				t.Fatalf("report: %+v", got.answer.Report)
			}
			if got.answer.Report.Problems[0].Text != "Disk full" {
				t.Errorf("problem: %+v", got.answer.Report.Problems[0])
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the ask didn't come back")
		}

		// The answer is cleared from the runner's row afterwards, like a trial's.
		eventually(t, func() bool {
			row, err := s.RunnerDispatch(ctx, msg.Call.ID)
			return err == nil && row.Output == ""
		})
	})
}

// TestAskThroughRunnerRefused: a runner that doesn't know the read field refuses the
// call, and that is NotAsked, not a Problem.
func TestAskThroughRunnerRefused(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		caller, owner := hubPair(t, s, clk, nil)
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		server := listen(t, owner)

		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})

		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})

		answerCh := make(chan askResult, 1)
		go func() {
			answer, err := caller.d.Requests.Ask(ctx, runnerAppMonitor("Library", "status"))
			answerCh <- askResult{answer, err}
		}()

		msg, err := runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Call == nil {
			t.Fatal("no call")
		}
		conn := connOf(owner, identity.RunnerID)
		refusal := runnerproto.NotRun("this runner doesn't know that kind of request. It may be too old")
		if err := owner.acceptResult(ctx, conn, runnerproto.Result{
			ID: msg.Call.ID, Output: refusal, IsError: true,
		}); err != nil {
			t.Fatal(err)
		}

		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatal(got.err)
			}
			if !strings.Contains(got.answer.NotAsked, "doesn't know that kind of request") {
				t.Errorf("NotAsked %q", got.answer.NotAsked)
			}
			if got.answer.Problem != "" {
				t.Errorf("Problem %q, want empty", got.answer.Problem)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the ask didn't come back")
		}
	})
}

// callRefused fails the test if a call goes out, for the tests that must not send one.
type callRefused struct{ t *testing.T }

func (f callRefused) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	f.t.Error("a call went to the runner")
	return core.RunnerResult{}, errors.New("refused")
}

// An order too long for a call is refused before it goes to the runner.
func TestAskNotAskedTooLongForARunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})
		// Rules that make the order longer than a call may carry.
		monitor := runnerAppMonitor("Library", "status")
		monitor.Config.Read.Text = []string{strings.Repeat("x", runnerproto.MaxArgs)}
		caller.d.Requests.Runners = callRefused{t}
		answer, err := caller.d.Requests.Ask(ctx, monitor)
		if err != nil {
			t.Fatal(err)
		}
		want := "the request is too long to send to a runner"
		if answer.NotAsked != want {
			t.Errorf("NotAsked %q, want %q", answer.NotAsked, want)
		}
		if answer.Problem != "" || answer.Report != nil {
			t.Errorf("answer: %+v", answer)
		}
	})
}

// TestAskNotAskedRunnerOffline: the runner is enrolled but never connects. NotAsked.
func TestAskNotAskedRunnerOffline(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		// Enroll the runner but never connect it.
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})
		answer, err := caller.d.Requests.Ask(ctx, runnerAppMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(answer.NotAsked, "offline") {
			t.Errorf("NotAsked %q, want it to contain 'offline'", answer.NotAsked)
		}
		if answer.Problem != "" {
			t.Errorf("Problem %q, want empty", answer.Problem)
		}
	})
}

// TestAskNotAskedAddressNotListed: the runner lists a different address. NotAsked.
func TestAskNotAskedAddressNotListed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{"http://other.example:8080"},
		})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})
		answer, err := caller.d.Requests.Ask(ctx, runnerAppMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(answer.NotAsked, "doesn't list") {
			t.Errorf("NotAsked %q, want it to contain \"doesn't list\"", answer.NotAsked)
		}
		if answer.Problem != "" {
			t.Errorf("Problem %q, want empty", answer.Problem)
		}
	})
}

// editBeforeCall wraps a hub and runs edit right before a call is queued, so the
// settings change after the order was built but before the owner reads them again.
type editBeforeCall struct {
	*Hub
	edit func()
}

func (e editBeforeCall) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	e.edit()
	return e.Hub.Call(ctx, runnerID, callID, tool, args, timeout)
}

// TestAskNotAskedSettingsChanged: the settings change after the order is built but
// before the owner reads them to send. The hub refuses the call; NotAsked, not Problem.
func TestAskNotAskedSettingsChanged(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})

		// The caller's hub changes the settings right before the call is queued.
		var once atomic.Bool
		caller.d.Requests.Runners = editBeforeCall{caller, func() {
			if !once.CompareAndSwap(false, true) {
				return
			}
			v, err := caller.d.Requests.Load(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			next := v.Catalog
			next.Requests[0].URL = app.URL + "/changed"
			if _, err := caller.d.Requests.Save(ctx, domain.System, v, next); err != nil {
				t.Error(err)
			}
		}}

		answer, err := caller.d.Requests.Ask(ctx, runnerAppMonitor("Library", "status"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(answer.NotAsked, "changed") {
			t.Errorf("NotAsked %q, want it to contain 'changed'", answer.NotAsked)
		}
		if answer.Problem != "" {
			t.Errorf("Problem %q, want empty", answer.Problem)
		}
	})
}

// shortCall wraps a hub and ends the wait for the runner's answer after a moment, the way
// a runner that took the call and went away without answering leaves it. The caller's own
// context stays alive.
type shortCall struct {
	core.Runners
	wait time.Duration
}

func (s shortCall) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	ctx, cancel := context.WithTimeout(ctx, s.wait)
	defer cancel()
	return s.Runners.Call(ctx, runnerID, callID, tool, args, timeout)
}

// TestAskNotAskedRunnerGone: the runner takes the call and goes away without
// answering. The wait for its answer ends, and the ask comes back NotAsked;
// never a Problem, never a bare error while the caller's own context is alive.
func TestAskNotAskedRunnerGone(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})

		// The wait for the runner's answer is cut short here, while the caller's own
		// context stays alive: the sent call is never answered.
		caller.d.Requests.Runners = shortCall{Runners: caller, wait: 2 * time.Second}
		answerCh := make(chan askResult, 1)
		go func() {
			answer, err := caller.d.Requests.Ask(ctx, runnerAppMonitor("Library", "status"))
			answerCh <- askResult{answer, err}
		}()

		msg, err := runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Call == nil {
			t.Fatal("no call")
		}
		// The runner goes away without answering.
		peer.CloseNow()
		drop(ctx, s, owner)

		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatalf("bare error: %v", got.err)
			}
			if !strings.Contains(got.answer.NotAsked, "went away") {
				t.Errorf("NotAsked %q, want it to contain 'went away'", got.answer.NotAsked)
			}
			if got.answer.Problem != "" {
				t.Errorf("Problem %q, want empty", got.answer.Problem)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the ask didn't come back")
		}
	})
}

// recordCall wraps a hub and records the timeout and the context's deadline a call gets.
type recordCall struct {
	*Hub
	timeout     time.Duration
	ctxDeadline time.Time
}

func (r *recordCall) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	r.timeout = timeout
	r.ctxDeadline, _ = ctx.Deadline()
	return r.Hub.Call(ctx, runnerID, callID, tool, args, timeout)
}

// Rule 7: the call's deadline is the app's own time plus what an app report needs beside
// it, and the context that waits for the answer outlasts the deadline, so the claim of the
// run (built on the same constant) always lasts longest.
func TestAskDeadlineCoversTheAsk(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for signed deadlines
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})

		rec := &recordCall{Hub: caller}
		caller.d.Requests.Runners = rec
		monitor := runnerAppMonitor("Library", "status") // TimeoutSeconds: 30
		answerCh := make(chan askResult, 1)
		started := time.Now() // the context's deadline is real time, the row's is the hub's clock
		go func() {
			answer, err := caller.d.Requests.Ask(ctx, monitor)
			answerCh <- askResult{answer, err}
		}()

		msg, err := runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Call == nil {
			t.Fatal("no call")
		}
		want := 30*time.Second + core.AppReportOverhead
		if rec.timeout != want {
			t.Errorf("the call's timeout is %s, want %s", rec.timeout, want)
		}
		if row, err := s.RunnerDispatch(ctx, msg.Call.ID); err != nil {
			t.Fatal(err)
		} else if want := clk.Now().Add(30*time.Second + core.AppReportOverhead); !row.DeadlineAt.Equal(want) {
			t.Errorf("the call's deadline is %s, want %s", row.DeadlineAt, want)
		}
		if left := rec.ctxDeadline.Sub(started); left <= want || left > want+6*time.Second {
			t.Errorf("the context ends %s after the ask began, want more than the deadline's %s", left, want)
		}

		// Answer the call so the ask comes back.
		conn := connOf(owner, identity.RunnerID)
		if conn == nil {
			t.Fatal("no connection")
		}
		raw, _ := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{}})
		if err := owner.acceptResult(ctx, conn, runnerproto.Result{ID: msg.Call.ID, Output: string(raw)}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatal(got.err)
			}
			if got.answer.NotAsked != "" || got.answer.Problem != "" {
				t.Errorf("answer: %+v", got.answer)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the ask didn't come back")
		}
	})
}

// A try through a runner gives the app what's left of the caller's own wait after the way
// there and back, and the call a deadline just before the caller's own, so the runner's
// side says which it was. The wait for the answer still ends with the caller's context.
func TestTryAskThroughRunnerCutsTheAppToWhatIsLeft(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for signed deadlines
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `[]`)
		}))
		defer app.Close()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{
			Requests: []string{app.URL},
		})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
		})

		rec := &recordCall{Hub: caller}
		caller.d.Requests.Runners = rec
		// The caller's own wait is 40 seconds and the monitor's own time 30. The way there
		// and back is AppReportOverhead and a second stays in hand, so the app gets 8.
		tryCtx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		started := time.Now()
		answerCh := make(chan askResult, 1)
		go func() {
			answer, err := caller.d.Requests.TryAsk(tryCtx, domain.UserActor("ada"), "try-1", runnerAppMonitor("Library", "status"))
			answerCh <- askResult{answer, err}
		}()

		msg, err := runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Call == nil {
			t.Fatal("no call")
		}
		var head struct {
			TimeoutSeconds int64 `json:"timeoutSeconds"`
		}
		if err := json.Unmarshal(msg.Call.Args, &head); err != nil {
			t.Fatal(err)
		}
		if head.TimeoutSeconds != 8 {
			t.Errorf("the app gets %d seconds, want 8: what's left of 40 after the way there and back and a second in hand", head.TimeoutSeconds)
		}
		if rec.timeout <= 38*time.Second || rec.timeout > 39*time.Second {
			t.Errorf("the call's timeout is %s, want over 38 and at most 39 seconds", rec.timeout)
		}
		if left := rec.ctxDeadline.Sub(started); left < 39*time.Second || left > 41*time.Second {
			t.Errorf("the wait for the answer ends %s after the try began, want the caller's own 40 seconds", left)
		}

		// The runner's side answers within the caller's wait, in its own words.
		conn := connOf(owner, identity.RunnerID)
		if conn == nil {
			t.Fatal("no connection")
		}
		if err := owner.acceptResult(ctx, conn, runnerproto.Result{ID: msg.Call.ID, Output: runnerproto.NotRun("the host was busy with other calls until the deadline")}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatal(got.err)
			}
			if !strings.Contains(got.answer.NotAsked, "busy") {
				t.Errorf("NotAsked %q, want the runner's own words", got.answer.NotAsked)
			}
			if got.answer.Problem != "" {
				t.Errorf("Problem %q, want empty", got.answer.Problem)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the try didn't come back")
		}

		// When the caller's own wait is long enough for the runner's side to finish, nothing
		// is cut: the app keeps its own setting, and never gets more than it.
		m := runnerAppMonitor("Library", "status")
		m.TimeoutSeconds = 15
		fitCtx, fitCancel := context.WithTimeout(ctx, 60*time.Second)
		defer fitCancel()
		go func() {
			answer, err := caller.d.Requests.TryAsk(fitCtx, domain.UserActor("ada"), "try-2", m)
			answerCh <- askResult{answer, err}
		}()
		msg, err = runnerproto.Read(ctx, peer)
		if err != nil {
			t.Fatal(err)
		}
		if msg.Call == nil {
			t.Fatal("no call")
		}
		if err := json.Unmarshal(msg.Call.Args, &head); err != nil {
			t.Fatal(err)
		}
		if head.TimeoutSeconds != 15 {
			t.Errorf("the app gets %d seconds, want its own 15: the wait fits, so nothing is cut", head.TimeoutSeconds)
		}
		if rec.timeout != 45*time.Second {
			t.Errorf("the call's timeout is %s, want the app's 15 seconds and the overhead's 30", rec.timeout)
		}
		raw, _ := json.Marshal(exchange.ReportAnswer{Report: &appreport.Report{}})
		if err := owner.acceptResult(ctx, conn, runnerproto.Result{ID: msg.Call.ID, Output: string(raw)}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatal(got.err)
			}
			if got.answer.Report == nil || got.answer.NotAsked != "" || got.answer.Problem != "" {
				t.Errorf("answer: %+v", got.answer)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the try didn't come back")
		}
	})
}

// TestAskThroughRealRunner uses a real runner process, as TestRequestThroughARunner
// does. It covers: a report through the runner asked from another replica; a secret in
// a text and a link, masked, with the same key as a server ask; a report too large for
// MaxOutput, with problems off the end counted in LeftOut; and a timeout above 20
// seconds that really holds.
func TestAskThroughRealRunner(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, _ storetest.Exec) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for the runner's own clock
		ctx := t.Context()
		const secret = "pencil+cactus/934"

		// The app: it echoes the secret in a text and a link, and can be slow or large.
		var mode atomic.Value
		mode.Store("normal")
		var sent atomic.Int32
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent.Add(1)
			if r.Header.Get("X-Key") != secret {
				t.Error("wrong key", r.Header.Get("X-Key"))
			}
			switch mode.Load().(string) {
			case "slow":
				time.Sleep(25 * time.Second)
				fmt.Fprint(w, `[{"id":"1","message":"Disk full"}]`)
			case "large":
				// Enough problems with long texts to exceed MaxOutput as JSON.
				var b strings.Builder
				b.WriteByte('[')
				for i := 0; i < 200; i++ {
					if i > 0 {
						b.WriteByte(',')
					}
					fmt.Fprintf(&b, `{"id":"%d","message":%q}`, i, strings.Repeat("x", 500)+fmt.Sprint(i))
				}
				b.WriteByte(']')
				fmt.Fprint(w, b.String())
			default:
				fmt.Fprintf(w, `[{"id":"1","message":"Disk full, key %s","link":"https://example.org/?key=%s"},{"id":"2","message":"Cert soon"}]`, secret, secret)
			}
		}))
		defer app.Close()

		caller, owner := hubPair(t, s, clk, map[string]string{"key": secret})
		server := listen(t, owner)

		// A real runner process, listing the app's address. The log check is registered
		// before startProcess so it runs after the process exits (cleanups run LIFO).
		var lines <-chan string
		t.Cleanup(func() {
			if lines == nil {
				return
			}
			for line := range lines {
				if strings.Contains(line, "cactus") {
					t.Error("secret in runner log:", line)
				}
			}
		})
		dir := t.TempDir()
		file := filepath.Join(dir, "runner.yaml")
		if err := os.WriteFile(file, []byte("requests: ['"+app.URL+"']\n"), 0600); err != nil {
			t.Fatal(err)
		}
		lines = startProcess(t, map[string]string{
			"URL": server.URL, "HOST_ROOT": dir, "TOKEN": issue(t, caller, "web-1"),
			"CONFIG": file, "DATA": filepath.Join(dir, "data"),
		})

		// Save the secret and the request, naming the runner.
		old, err := caller.d.Requests.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := old.Catalog
		next.Secrets = []requests.RequestSecret{{
			Name: "key", Hosts: []string{strings.TrimPrefix(app.URL, "http://")}, Runners: []string{"web-1"},
		}}
		next.Requests = []requests.Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: app.URL, Class: domain.ClassRead, Runner: "web-1",
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := caller.d.Requests.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}

		// Wait for the runner to be reachable.
		eventually(t, func() bool {
			v, err := caller.d.Requests.Load(ctx)
			if err != nil || len(v.Requests) == 0 {
				return false
			}
			_, err = caller.d.Requests.Reach(ctx, v, v.Requests[0])
			return err == nil
		})

		monitor := runnerAppMonitor("Library", "status")
		monitor.Config.Read.Link = "link"

		t.Run("report with secret masked, same key as server", func(t *testing.T) {
			mode.Store("normal")
			t.Cleanup(func() { mode.Store("normal") })
			sent.Store(0)
			answer, err := caller.d.Requests.Ask(ctx, monitor)
			if err != nil {
				t.Fatal(err)
			}
			if answer.NotAsked != "" || answer.Problem != "" {
				t.Fatalf("answer: %+v", answer)
			}
			if answer.Report == nil || len(answer.Report.Problems) != 2 {
				t.Fatalf("report: %+v", answer.Report)
			}
			first := answer.Report.Problems[0]
			if strings.Contains(first.Text, secret) {
				t.Errorf("secret in text: %q", first.Text)
			}
			if strings.Contains(first.Link, secret) {
				t.Errorf("secret in link: %q", first.Link)
			}
			if sent.Load() != 1 {
				t.Errorf("sent %d times, want 1", sent.Load())
			}

			// The same ask from the server must give the same key. The catalog is
			// restored afterwards so the following sub-tests still use the runner.
			serverSvc := &requests.Service{DB: s, Secrets: vault.New(s, nil, map[string]string{"key": secret}), Clock: clk}
			oldSrv, err := serverSvc.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			nextSrv := oldSrv.Catalog
			nextSrv.Requests[0].Runner = "" // the server sends it itself
			if _, err := serverSvc.Save(ctx, domain.System, oldSrv, nextSrv); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				v2, err := serverSvc.Load(ctx)
				if err != nil {
					return
				}
				n2 := v2.Catalog
				n2.Requests[0].Runner = "web-1"
				_, _ = serverSvc.Save(ctx, domain.System, v2, n2)
			})
			serverAnswer, err := serverSvc.Ask(ctx, monitor)
			if err != nil {
				t.Fatal(err)
			}
			if serverAnswer.Report == nil || len(serverAnswer.Report.Problems) != 2 {
				t.Fatalf("server report: %+v", serverAnswer.Report)
			}
			if serverAnswer.Report.Problems[0].Key != first.Key {
				t.Errorf("key differs: runner %q, server %q", first.Key, serverAnswer.Report.Problems[0].Key)
			}
		})

		t.Run("report too large, problems off the end counted in LeftOut", func(t *testing.T) {
			mode.Store("large")
			t.Cleanup(func() { mode.Store("normal") })
			answer, err := caller.d.Requests.Ask(ctx, monitor)
			if err != nil {
				t.Fatal(err)
			}
			if answer.NotAsked != "" || answer.Problem != "" {
				t.Fatalf("answer: %+v", answer)
			}
			if answer.Report == nil {
				t.Fatal("no report")
			}
			kept := len(answer.Report.Problems)
			if kept == 0 || kept >= 200 {
				t.Errorf("kept %d problems, want some but not all 200", kept)
			}
			if answer.Report.LeftOut != 200-kept {
				t.Errorf("LeftOut %d, want %d", answer.Report.LeftOut, 200-kept)
			}
		})

		t.Run("timeout above 20 seconds holds", func(t *testing.T) {
			mode.Store("slow")
			t.Cleanup(func() { mode.Store("normal") })
			// The app takes 25 seconds; the monitor allows 30. The default 20-second
			// limit must not cut it short.
			start := time.Now()
			answer, err := caller.d.Requests.Ask(ctx, monitor)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatal(err)
			}
			if answer.NotAsked != "" || answer.Problem != "" {
				t.Fatalf("answer after %s: %+v", elapsed, answer)
			}
			if elapsed < 20*time.Second {
				t.Errorf("answered in %s; the app takes 25s, so the 20s default was not exceeded", elapsed)
			}
			if answer.Report == nil || len(answer.Report.Problems) != 1 {
				t.Errorf("report: %+v", answer.Report)
			}
		})
	})
}
