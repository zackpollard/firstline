package monitor

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func waitForWorkers(t *testing.T, s *Service) {
	t.Helper()
	for _, slots := range []chan struct{}{s.slots, s.appSlots} {
		timeout := time.After(10 * time.Second)
		for range cap(slots) {
			select {
			case slots <- struct{}{}:
			case <-timeout:
				t.Fatal("monitor workers did not return")
			}
		}
		for range cap(slots) {
			<-slots
		}
	}
}

func TestBoundedNonblockingTick(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		var requests atomic.Int32
		started := make(chan struct{}, 80)
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			started <- struct{}{}
			<-release
		}))
		defer server.Close()
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		for i := range 40 {
			m := httpMonitor(server.URL)
			m.Name = fmt.Sprintf("Web %d", i)
			_, _, err := s.Create(ctx, domain.System, m, core.CheckSettings{})
			must(t, err)
		}
		if cap(s.slots) != 32 {
			t.Fatal("wrong concurrency limit")
		}
		done := make(chan error, 1)
		go func() { _, err := s.Tick(ctx); done <- err }()
		select {
		case err := <-done:
			must(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("Tick waited on the network")
		}
		for range 32 {
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("checks did not run in parallel")
			}
		}
		tick(t, s)
		if requests.Load() != 32 {
			t.Fatal(requests.Load())
		}
		unblock()
		waitForWorkers(t, s)
		if requests.Load() != 40 {
			t.Fatal(requests.Load())
		}
		list, err := s.List(ctx)
		must(t, err)
		for _, m := range list {
			checkState(t, db, m.CheckID, domain.CheckOK)
		}
	})
}

func TestCompetingLeadersAndStaleResult(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s, other := service(t, db, clk), service(t, db, clk)
		started := make(chan struct{}, 2)
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started <- struct{}{}
			<-release
			w.WriteHeader(503)
		}))
		defer server.Close()
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		m, _, err := s.Create(ctx, domain.System, httpMonitor(server.URL), core.CheckSettings{})
		must(t, err)
		var wg sync.WaitGroup
		for _, leader := range []*Service{s, other} {
			wg.Go(func() {
				if _, err := leader.Tick(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("probe never started")
		}
		saved, err := db.Monitor(ctx, m.ID)
		must(t, err)
		if !saved.NextRunAt.After(clk.Now()) || saved.LastRunAt != nil {
			t.Fatal("probe was not claimed first")
		}
		m.Enabled = false
		_, err = s.Update(ctx, domain.System, *m, nil, nil)
		must(t, err)
		unblock()
		waitForWorkers(t, s)
		waitForWorkers(t, other)
		if len(started) > 0 {
			t.Fatal("two requests for one run")
		}
		saved, err = db.Monitor(ctx, m.ID)
		must(t, err)
		if saved.Enabled || saved.LastRunAt != nil || saved.Failures != 0 {
			t.Fatal(saved)
		}
		checkState(t, db, m.CheckID, domain.CheckUnknown)
	})
}

func TestLostLeaderAndFailedResultCommit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if calls.Add(1) == 1 {
				cancel()
				<-r.Context().Done()
				return
			}
			w.WriteHeader(503)
		}))
		defer server.Close()
		m, _, err := s.Create(ctx, domain.System, httpMonitor(server.URL), core.CheckSettings{})
		must(t, err)
		_, err = s.Tick(ctx)
		must(t, err)
		waitForWorkers(t, s)
		if calls.Load() != 1 {
			t.Fatal(calls.Load())
		}
		s = service(t, db, clk)
		if next := tick(t, s); !next.Equal(clk.Now().Add(30 * time.Second)) {
			t.Fatal(next)
		}
		waitForWorkers(t, s)
		if calls.Load() != 1 {
			t.Fatal("repeated claimed request")
		}
		clk.Advance(30 * time.Second)
		s.Sink = failingSink{s.Sink}
		tick(t, s)
		waitForWorkers(t, s)
		saved, err := db.Monitor(t.Context(), m.ID)
		must(t, err)
		if saved.LastRunAt != nil || saved.Failures != 0 || calls.Load() != 2 {
			t.Fatal(saved)
		}
		for i := range 2 {
			clk.Advance(30 * time.Second)
			s = service(t, db, clk)
			tick(t, s)
			waitForWorkers(t, s)
			saved, err = db.Monitor(t.Context(), m.ID)
			must(t, err)
			if saved.Failures != i+1 {
				t.Fatal(saved)
			}
		}
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

// The first tick asks to run again after one interval. A probe that's still waiting
// for a hung target then must keep its claim, or its failure is thrown away every time.
func TestHungTargetFires(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		started, release := make(chan chan struct{}, 4), make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			answer := make(chan struct{})
			started <- answer
			select {
			case <-answer:
			case <-release:
			}
			w.WriteHeader(503)
		}))
		defer server.Close()
		defer close(release)
		h := httpMonitor(server.URL)
		h.IntervalSeconds, h.TimeoutSeconds, h.FailuresToFire = 10, 10, 1
		m, _, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
		must(t, err)
		if next := tick(t, s); next.After(clk.Now().Add(time.Second)) {
			t.Error("nothing looks for the next run of a probe that outlasts its interval until", next)
		}
		first := <-started
		clk.Advance(10 * time.Second)
		tick(t, s)
		select {
		case <-started:
		case <-time.After(200 * time.Millisecond):
		}
		close(first)
		for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			saved, err := db.Monitor(ctx, m.ID)
			must(t, err)
			if saved.Failures == 1 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the next run took over, so the failure was never recorded")
			}
		}
		checkState(t, db, m.CheckID, domain.CheckFiring)
		next := tick(t, s)
		if next.After(clk.Now().Add(time.Second)) {
			t.Fatal(next)
		}
	})
}

type pickySink struct {
	core.SignalSink
	refuse string
}

func (p pickySink) Record(ctx context.Context, src, payload string, signals []domain.Signal) error {
	if signals[0].Name == p.refuse {
		return errors.New("record failed")
	}
	return p.SignalSink.Record(ctx, src, payload, signals)
}

func TestOneBadHeartbeatDoesNotStopTheRest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		tick(t, s)
		var checks []string
		for _, name := range []string{"bad", "good"} {
			h := heartbeat()
			h.Name, h.Config.HeartbeatGrace = name, 0
			m, link, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
			must(t, err)
			ping(t, s, "GET", link, 200)
			checks = append(checks, m.CheckID)
			clk.Advance(time.Second)
		}
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer server.Close()
		web, _, err := s.Create(ctx, domain.System, httpMonitor(server.URL), core.CheckSettings{})
		must(t, err)
		clk.Advance(time.Hour)
		s.Sink = pickySink{s.Sink, "bad"}
		if _, err := s.Tick(ctx); err == nil {
			t.Fatal("swallowed the failure")
		}
		waitForWorkers(t, s)
		checkState(t, db, checks[0], domain.CheckOK)
		checkState(t, db, checks[1], domain.CheckFiring)
		checkState(t, db, web.CheckID, domain.CheckOK)
	})
}

// A probe that finds nothing new mustn't wake every loop and console.
func TestUnchangedRunsAreQuiet(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer server.Close()
		m, _, err := s.Create(ctx, domain.System, httpMonitor(server.URL), core.CheckSettings{})
		must(t, err)
		_, err = s.RunNow(ctx, m.ID)
		must(t, err)
		before, err := db.LastEventSeq(ctx)
		must(t, err)
		for range 3 {
			clk.Advance(30 * time.Second)
			_, err = s.RunNow(ctx, m.ID)
			must(t, err)
		}
		after, err := db.LastEventSeq(ctx)
		must(t, err)
		if after != before {
			t.Fatalf("%d events for three runs that changed nothing", after-before)
		}
		c, err := db.Check(ctx, m.CheckID)
		must(t, err)
		if !c.LastSeenAt.Equal(clk.Now()) {
			t.Fatal(c.LastSeenAt)
		}
	})
}

// "Check now" shows what comes back, so it has to say that nobody looked.
func TestARunSaysWhyNobodyLooked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		x := newSite(t, db, "attic")
		x.connect()
		s.Runners = x
		m, _ := add(t, s, x.monitor())
		for _, result := range []domain.ProbeResult{{Problem: "connection refused"}, {NotChecked: "pings aren't allowed"}} {
			x.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) { return result, nil }
			got, err := s.run(t.Context(), reload(t, db, m))
			must(t, err)
			if got.LastError != result.Problem+result.NotChecked || (got.UncheckedSince != nil) != (result.NotChecked != "") {
				t.Errorf("%+v", got)
			}
			clk.Advance(time.Minute)
		}
	})
}

// Someone who asked for the run has to hear why there's no result.
func TestRunOvertakenByAnEditSaysSo(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		edit := func() {}
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { edit() }))
		defer server.Close()
		m, _, err := s.Create(ctx, domain.System, httpMonitor(server.URL), core.CheckSettings{})
		must(t, err)
		edit = func() {
			changed := *m
			changed.FailuresToFire = 5
			if _, err := s.Update(ctx, domain.System, changed, nil, nil); err != nil {
				t.Error(err)
			}
		}
		clk.Advance(time.Second)
		_, err = s.RunNow(ctx, m.ID)
		if conflict, ok := errors.AsType[*domain.ConflictError](err); !ok || conflict.Message == "" {
			t.Fatal(err)
		}
	})
}
