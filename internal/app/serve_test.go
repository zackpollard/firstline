package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/loop"
)

// eventually waits for something the background work does.
func eventually(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited too long for " + what)
		}
	}
}

// A message on its way when the server stops has to be written down as sent, or the
// next start sends it again.
func TestStoppingWhileAMessageIsOnItsWay(t *testing.T) {
	// open starts the server, opens an incident, and stops it as soon as someone is told.
	open := func(s *server, tell func(url string)) (incident domain.Incident, told []string) {
		ctx, stop := context.WithCancel(s.t.Context())
		defer stop()
		var mu sync.Mutex
		provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			stop()
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			told = append(told, string(body))
			mu.Unlock()
			time.Sleep(300 * time.Millisecond)
		}))
		defer provider.Close()
		tell(provider.URL)
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
		must(s.t, err)
		stopped := make(chan error, 1)
		go func() { stopped <- s.app.Serve(ctx, listener) }()
		eventually(s.t, "subscribers to take their place", func() bool {
			_, ok, err := s.app.store.Cursor(ctx, "subscribers")
			return err == nil && ok
		})
		s.call("POST", "/api/v1/incidents", map[string]any{"title": "disk full", "severity": "critical"}, &incident)
		must(s.t, <-stopped)
		mu.Lock()
		defer mu.Unlock()
		return incident, told
	}
	t.Run("page", func(t *testing.T) {
		servers(t, func(s *server) {
			incident, _ := open(s, func(url string) {
				config, _ := json.Marshal(map[string]string{"url": url, "secret": strings.Repeat("s", 40)})
				_, err := s.app.paging.Channels().Create(s.t.Context(), domain.UserActor(s.admin.ID), domain.Channel{UserID: s.admin.ID, Kind: "webhook", Name: "phone", Enabled: true}, config)
				must(s.t, err)
			})
			pages, err := s.app.store.IncidentPages(s.t.Context(), incident.ID)
			must(s.t, err)
			if len(pages) != 1 || len(pages[0].Deliveries) != 1 || pages[0].Deliveries[0].Status != domain.DeliverySent {
				s.t.Fatalf("%+v", pages)
			}
		})
	})
	t.Run("subscriber", func(t *testing.T) {
		servers(t, func(s *server) {
			_, told := open(s, func(url string) {
				s.call("POST", "/api/v1/webhooks", map[string]any{"url": url, "internal": true}, &api.CreatedWebhook{})
			})
			unsent, err := s.app.store.DueNotifications(s.t.Context(), s.app.clock.Now().Add(time.Hour), 10)
			must(s.t, err)
			// Other news may have been queued meanwhile. It goes out after the next start.
			for _, n := range unsent {
				var e domain.Event
				must(s.t, json.Unmarshal(n.Payload, &e))
				if slices.ContainsFunc(told, func(body string) bool { return strings.Contains(body, `"type":"`+e.Type+`"`) }) {
					s.t.Fatalf("%s would be sent again", e.Type)
				}
			}
			if len(told) == 0 {
				s.t.Fatal("nobody was told")
			}
		})
	})
}

// A downgrade, or a version without some provider, still finds it in the database.
func TestStartingWithIntegrationsThatAreGone(t *testing.T) {
	servers(t, func(s *server) {
		ctx, stop := context.WithCancel(s.t.Context())
		defer stop()
		told := make(chan struct{}, 10)
		provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { told <- struct{}{} }))
		defer provider.Close()
		config, _ := json.Marshal(map[string]string{"url": provider.URL, "secret": strings.Repeat("s", 40)})
		_, err := s.app.paging.Channels().Create(ctx, domain.UserActor(s.admin.ID), domain.Channel{UserID: s.admin.ID, Kind: "webhook", Name: "phone", Enabled: true}, config)
		must(s.t, err)
		must(s.t, s.app.store.PutChannel(ctx, &domain.Channel{UserID: s.admin.ID, Name: "Pager", Kind: "gone", Enabled: true}))
		must(s.t, s.app.store.CreateSource(ctx, &domain.Source{Name: "Old", Kind: "gone", Enabled: true}, "hash"))
		must(s.t, s.app.store.PutSetting(ctx, "responder", json.RawMessage(`{"enabled":true,"engine":"gone"}`), false))
		must(s.t, s.app.store.PutSetting(ctx, "publish", json.RawMessage(`{"targets":[{"id":"copy","kind":"gone","enabled":true}]}`), false))

		s.app.Close()
		s.app, err = New(ctx, s.app.cfg, quiet)
		must(s.t, err)
		s.t.Cleanup(s.app.Close)
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
		must(s.t, err)
		stopped := make(chan error, 1)
		go func() { stopped <- s.app.Serve(ctx, listener) }()

		var overview api.Overview
		s.call("GET", "/api/v1/overview", nil, &overview)
		if n := strings.Count(overview.ProviderProblem, `called "gone"`); n != 4 {
			s.t.Error(overview.ProviderProblem)
		}
		s.call("POST", "/api/v1/incidents", map[string]any{"title": "disk full", "severity": "critical"}, &domain.Incident{})
		select {
		case <-told:
		case err := <-stopped:
			s.t.Fatal("the server stopped:", err)
		case <-time.After(10 * time.Second):
			s.t.Error("the other channel wasn't used")
		}
		stop()
		must(s.t, <-stopped)
	})
}

type stuck struct{ began chan struct{} }

func (stuck) Name() string    { return "stuck" }
func (stuck) Wakes() []string { return nil }
func (t stuck) Tick(ctx context.Context) (time.Time, error) {
	close(t.began)
	<-ctx.Done()
	return time.Time{}, ctx.Err()
}

// A server whose own monitors have stopped looks healthy in every other way.
func TestStoppedMonitorsAreNoticed(t *testing.T) {
	servers(t, func(s *server) {
		ctx := s.t.Context()
		clk := clock.NewFake(s.app.clock.Now())
		s.app.clock = clk
		_, held, err := s.app.store.AcquireLease(ctx, "leader", s.app.replica, time.Hour)
		must(s.t, err)
		if !held {
			s.t.Fatal("another replica leads")
		}
		alive := func(want int) {
			s.t.Helper()
			if w := s.call("GET", "/healthz", nil, nil); w.Code != want {
				s.t.Errorf("/healthz says %d, want %d: %s", w.Code, want, w.Body)
			}
		}
		s.call("POST", "/api/v1/monitors", map[string]any{"name": "Web", "kind": "tcp", "config": map[string]any{"address": "192.0.2.1:80"}, "intervalSeconds": 60}, nil)

		clk.Advance(6 * time.Minute)
		report, err := s.app.watch(httptest.NewRequest("GET", "/watch", nil))
		must(s.t, err)
		if report.OK || report.Monitors != "late" {
			s.t.Errorf("%+v", report)
		}
		clk.Advance(10 * time.Minute)
		alive(200) // another replica may lead, and restarting this one wouldn't help
		led := clk.Now()
		s.app.leadingSince.Store(&led)
		s.app.health = loop.NewHealth()
		ended := make(chan struct{})
		work, stop := context.WithCancel(ctx)
		go func() {
			defer close(ended)
			loop.Run(work, clk, s.app.bus, quiet, s.app.health, failing{})
		}()
		eventually(s.t, "the loop failed", func() bool { return s.app.health.Snapshot()["monitors"].Failures > 0 })
		stop()
		<-ended
		clk.Advance(9 * time.Minute)
		alive(200)
		clk.Advance(2 * time.Minute)
		alive(503) // it hasn't come back from its last round

		// It goes round again, and nothing comes of it.
		work, stop = context.WithCancel(ctx)
		defer stop()
		seen := s.app.health.Snapshot()["monitors"].LastEnd
		go loop.Run(work, clk, s.app.bus, quiet, s.app.health, failing{})
		eventually(s.t, "the loop ran again", func() bool { return s.app.health.Snapshot()["monitors"].LastEnd.After(seen) })
		alive(503)
		list, err := s.app.store.Monitors(ctx)
		must(s.t, err)
		m, before := list[0], list[0].NextRunAt
		m.LastRunAt = new(clk.Now())
		if ok, err := s.app.store.FinishMonitor(ctx, m, before); err != nil || !ok {
			s.t.Fatal(ok, err)
		}
		alive(200)
	})
}

type failing struct{}

func (failing) Name() string    { return "monitors" }
func (failing) Wakes() []string { return nil }
func (failing) Tick(context.Context) (time.Time, error) {
	return time.Time{}, errors.New("one bad heartbeat")
}

// A loop that never finishes its first round has nothing to show for itself, which is the problem.
func TestWatchSeesALoopThatNeverFinishes(t *testing.T) {
	servers(t, func(s *server) {
		ctx, stop := context.WithCancel(s.t.Context())
		defer stop()
		now := clock.NewFake(s.app.clock.Now())
		work := stuck{began: make(chan struct{})}
		s.app.clock, s.app.tickers = now, []core.Ticker{work}
		_, held, err := s.app.store.AcquireLease(ctx, "leader", s.app.replica, time.Hour)
		must(s.t, err)
		if !held {
			s.t.Fatal("another replica leads")
		}
		healthy := func() bool {
			s.t.Helper()
			report, err := s.app.watch(httptest.NewRequest("GET", "/watch", nil))
			must(s.t, err)
			return report.OK
		}
		now.Advance(time.Hour) // as a follower, before it led
		led := make(chan struct{})
		go func() { defer close(led); s.app.lead(ctx, 1) }()
		<-work.began
		if !healthy() {
			s.t.Error("unhealthy before it had a chance")
		}
		now.Advance(2*loopStale + time.Second)
		if healthy() {
			s.t.Error("healthy although it hangs")
		}
		report, err := s.app.watch(httptest.NewRequest("GET", "/watch", nil))
		must(s.t, err)
		if want := int64((2*loopStale + time.Second).Seconds()); report.Leader.HeldForSeconds != want {
			s.t.Errorf("says it has led for %d seconds, want %d", report.Leader.HeldForSeconds, want)
		}
		stop()
		<-led
	})
}
