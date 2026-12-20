package monitor

import (
	"context"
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
	timeout := time.After(10 * time.Second)
	for range cap(s.slots) {
		select {
		case s.slots <- struct{}{}:
		case <-timeout:
			t.Fatal("monitor workers did not return")
		}
	}
	for range cap(s.slots) {
		<-s.slots
	}
}

func TestBoundedNonblockingTick(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		var requests atomic.Int32
		started := make(chan struct{}, 40)
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			started <- struct{}{}
			<-release
		}))
		defer server.Close()
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		for i := range 20 {
			m := httpMonitor(server.URL)
			m.Name = fmt.Sprintf("Web %d", i)
			_, _, err := s.Create(ctx, domain.System, m, core.CheckSettings{})
			must(t, err)
		}
		if cap(s.slots) != 16 {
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
		for range 16 {
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("checks did not run in parallel")
			}
		}
		tick(t, s)
		if requests.Load() != 16 {
			t.Fatal(requests.Load())
		}
		unblock()
		waitForWorkers(t, s)
		if requests.Load() != 20 {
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
		_, err = s.Update(ctx, domain.System, *m)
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
