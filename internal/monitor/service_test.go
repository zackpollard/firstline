package monitor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.MonitorService = (*Service)(nil)

type projector struct{}

func (projector) Recompute(context.Context, ...string) error { return nil }

func service(t *testing.T, db *store.Store, clk *clock.Fake) *Service {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	publisher := bus.New(db, log)
	sink := ingest.New(ingest.Deps{Store: db, Clock: clk, Publisher: publisher, Projector: projector{}, Settings: vault.New(db, nil, nil), Log: log})
	must(t, sink.EnsureBuiltin(t.Context()))
	return New(Deps{Store: db, Clock: clk, Log: log, Sink: sink, Publisher: publisher, PublicURL: &url.URL{Scheme: "https", Host: "fl.example"}})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func heartbeat() domain.Monitor {
	return domain.Monitor{Name: "Backup", Kind: domain.MonitorHeartbeat, Enabled: true, IntervalSeconds: 60, FailuresToFire: 1, Config: domain.MonitorConfig{HeartbeatGrace: 15}}
}

func ping(t *testing.T, s *Service, method, path string, want int) {
	t.Helper()
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(method, path, nil))
	if w.Code != want {
		t.Fatalf("%s got %d %s, want %d", method, w.Code, w.Body, want)
	}
}

func checkState(t *testing.T, db *store.Store, checkID string, want domain.CheckState) {
	t.Helper()
	c, err := db.Check(t.Context(), checkID)
	must(t, err)
	if c.State != want {
		t.Fatalf("got %+v, want %s", c, want)
	}
}

func tick(t *testing.T, s *Service) time.Time {
	t.Helper()
	next, err := s.Tick(t.Context())
	must(t, err)
	return next
}

func TestHeartbeat(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		if s.Name() != "monitors" {
			t.Fatal(s.Name())
		}
		m, link, err := s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{})
		must(t, err)
		token := strings.TrimPrefix(link, "https://fl.example/hb/")
		stored, err := db.HeartbeatByHash(ctx, id.Hash(token))
		must(t, err)
		if stored.ID != m.ID || stored.TokenHint != id.Hint(token) || stored.TokenHint == "" {
			t.Fatal(stored)
		}
		monitors, err := s.List(ctx)
		must(t, err)
		raw, err := json.Marshal(monitors)
		must(t, err)
		if len(monitors) != 1 || strings.Contains(string(raw), token) {
			t.Fatal("invalid monitor list")
		}
		ping(t, s, "GET", "/hb/bad?token="+token, 404)
		ping(t, s, "GET", link+"/other", 404)
		tick(t, s)
		clk.Advance(5 * time.Minute)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		ping(t, s, "POST", link+"/start", 200)
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		ping(t, s, "HEAD", link, 200)
		checkState(t, db, m.CheckID, domain.CheckOK)
		due := clk.Now().Add(75 * time.Second)
		clk.Advance(74 * time.Second)
		if next := tick(t, s); !next.Equal(due) {
			t.Fatal(next, due)
		}
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(time.Second)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		ping(t, s, "PUT", link+"/start", 200)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		ping(t, s, "GET", link, 200)
		checkState(t, db, m.CheckID, domain.CheckOK)
		ping(t, s, "POST", link+"/fail", 200)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		must(t, db.MarkCheckUnknown(ctx, m.CheckID, clk.Now()))
		ping(t, s, "HEAD", link+"/fail", 200)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		alerts, err := db.Alerts(ctx, 10, m.CheckID)
		must(t, err)
		if len(alerts) != 4 {
			t.Fatal(alerts)
		}
		rotated, err := s.Rotate(ctx, domain.System, m.ID)
		must(t, err)
		ping(t, s, "POST", link, 404)
		ping(t, s, "PATCH", rotated, 200)
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(time.Hour)
		s = service(t, db, clk)
		clk.Advance(time.Hour)
		if next := tick(t, s); !next.Equal(clk.Now().Add(75 * time.Second)) {
			t.Fatal(next)
		}
		clk.Advance(74 * time.Second)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(time.Second)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

func TestMonitorEdits(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{{MatchName: "Back*", Muted: true}}))
		m, link, err := s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{GraceSeconds: new(int64(7)), Impact: new(domain.ImpactDegraded)})
		must(t, err)
		ping(t, s, "POST", link+"/fail", 200)
		c, err := db.Check(ctx, m.CheckID)
		must(t, err)
		if !c.Configured || c.Muted || !c.Counts() || c.EffectiveImpact() != domain.ImpactDegraded || *c.GraceSeconds != 7 {
			t.Fatal(c)
		}
		m.Enabled = false
		m.Name = "Backup reports"
		edited, err := s.Update(ctx, domain.System, *m)
		must(t, err)
		checkState(t, db, c.ID, domain.CheckUnknown)
		c, err = db.Check(ctx, c.ID)
		must(t, err)
		if edited.CheckID != c.ID || c.Name != m.Name || c.Impact == nil || *c.GraceSeconds != 7 {
			t.Fatal(edited, c)
		}
		ping(t, s, "GET", link, 404)
		clk.Advance(time.Hour)
		tick(t, s)
		checkState(t, db, c.ID, domain.CheckUnknown)
		if _, err := s.RunNow(ctx, m.ID); err == nil || !strings.Contains(err.Error(), "switched off") {
			t.Fatal(err)
		}
		m.Enabled = true
		_, err = s.Update(ctx, domain.System, *m)
		must(t, err)
		ping(t, s, "POST", link+"/fail", 200)
		checkState(t, db, c.ID, domain.CheckFiring)
		must(t, s.Delete(ctx, domain.System, m.ID))
		ping(t, s, "HEAD", link, 404)
		if _, err := db.Check(ctx, c.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		if _, err := db.Monitor(ctx, m.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		other, _, err := s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{})
		must(t, err)
		c, err = db.Check(ctx, other.CheckID)
		must(t, err)
		if c.Configured || !c.Muted {
			t.Fatal(c)
		}
		if _, _, err := s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{}); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		checks, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if len(checks) != 1 {
			t.Fatal("orphaned check after failed create")
		}
		managed := *other
		managed.ID = id.New("mon")
		managed.Managed = true
		managed.Name = "managed"
		check := domain.Check{SourceID: domain.BuiltinSourceID, Name: managed.Name, ExternalKey: managed.ID}
		must(t, db.CreateCheck(ctx, &check))
		managed.CheckID = check.ID
		must(t, db.CreateMonitor(ctx, managed, nil))
		if _, err := s.Update(ctx, domain.System, managed); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if _, err := s.Rotate(ctx, domain.System, managed.ID); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, domain.System, managed.ID); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
	})
}

type failingSink struct{ core.SignalSink }

func (failingSink) Record(context.Context, string, string, []domain.Signal) error {
	return errors.New("record failed")
}

func TestHeartbeatRollbackAndPingRace(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.Config.HeartbeatGrace = 0
		m, link, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
		must(t, err)
		ping(t, s, "GET", link, 200)
		tick(t, s)
		clk.Advance(time.Minute)
		sink := s.Sink
		s.Sink = failingSink{sink}
		if _, err := s.Tick(ctx); err == nil {
			t.Fatal("missed sink failure")
		}
		before, err := db.Monitor(ctx, m.ID)
		must(t, err)
		if before.Failures != 0 || !before.NextRunAt.Equal(clk.Now()) {
			t.Fatal(before)
		}
		s.Sink = sink
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		stale, err := db.Monitor(ctx, m.ID)
		must(t, err)
		clk.Advance(time.Minute)
		ping(t, s, "GET", link, 200)
		must(t, s.missed(ctx, stale, clk.Now()))
		checkState(t, db, m.CheckID, domain.CheckOK)
	})
}

func httpMonitor(endpoint string) domain.Monitor {
	return domain.Monitor{Name: "Web", Enabled: true, Kind: domain.MonitorHTTP, IntervalSeconds: 30, FailuresToFire: 2, Config: domain.MonitorConfig{URL: endpoint}}
}

func TestFailureThresholdAndRecovery(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		status := make(chan int, 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clk.Advance(50 * time.Millisecond)
			w.WriteHeader(<-status)
		}))
		defer server.Close()
		s := service(t, db, clk)
		m, link, err := s.Create(ctx, domain.System, httpMonitor(server.URL), core.CheckSettings{})
		must(t, err)
		if link != "" {
			t.Fatal("HTTP got a heartbeat URL")
		}
		if _, err := s.Rotate(ctx, domain.System, m.ID); err == nil {
			t.Fatal("rotated a non-heartbeat")
		}
		for _, tc := range []struct {
			code, failures int
			state          domain.CheckState
		}{
			{503, 1, domain.CheckUnknown}, {200, 0, domain.CheckOK}, {500, 1, domain.CheckOK}, {503, 2, domain.CheckFiring}, {503, 3, domain.CheckFiring}, {200, 0, domain.CheckOK}, {200, 0, domain.CheckOK},
		} {
			status <- tc.code
			clk.Advance(time.Minute)
			result, err := service(t, db, clk).RunNow(ctx, m.ID)
			must(t, err)
			if result.Failures != tc.failures || *result.LastLatencyMS != 50 || !result.LastRunAt.Equal(clk.Now()) || (result.LastError == "") != (tc.code == 200) {
				t.Fatal(result)
			}
			checkState(t, db, m.CheckID, tc.state)
			if tc.failures == 2 {
				must(t, db.MarkCheckUnknown(ctx, m.CheckID, clk.Now()))
			}
		}
		alerts, err := db.Alerts(ctx, 20, m.CheckID)
		must(t, err)
		if len(alerts) != 4 {
			t.Fatal(alerts)
		}
	})
}

func TestMissesCountOncePerInterval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.FailuresToFire = 2
		m, link, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
		must(t, err)
		ping(t, s, "POST", link, 200)
		tick(t, s)
		clk.Advance(75 * time.Second)
		tick(t, s)
		tick(t, s)
		saved, err := db.Monitor(ctx, m.ID)
		must(t, err)
		if saved.Failures != 1 {
			t.Fatal(saved)
		}
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(time.Minute)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		ping(t, s, "POST", link, 200)
		checkState(t, db, m.CheckID, domain.CheckOK)
	})
}

func TestFailureBelowTheThresholdIsNotARecovery(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		var status atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(int(status.Load())) }))
		defer server.Close()
		s := service(t, db, clk)
		h := httpMonitor(server.URL)
		h.FailuresToFire = 1
		m, _, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
		must(t, err)
		run := func(code int32, want domain.CheckState) {
			t.Helper()
			status.Store(code)
			clk.Advance(time.Minute)
			_, err := s.RunNow(ctx, m.ID)
			must(t, err)
			checkState(t, db, m.CheckID, want)
		}
		run(200, domain.CheckOK)
		run(503, domain.CheckFiring)
		// Someone calms the monitor down in the middle of the outage.
		m.FailuresToFire = 5
		_, err = s.Update(ctx, domain.System, *m)
		must(t, err)
		run(503, domain.CheckFiring)
		run(200, domain.CheckOK)
		run(503, domain.CheckOK)
		// Nobody knows how a monitor is doing when it's switched back on.
		for _, on := range []bool{false, true} {
			m.Enabled = on
			_, err = s.Update(ctx, domain.System, *m)
			must(t, err)
		}
		run(503, domain.CheckUnknown)
		run(200, domain.CheckOK)
	})
}

func TestJobThatStartsButNeverFinishesIsMissed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.IntervalSeconds, h.Config.HeartbeatGrace = 86400, 3600
		m, link, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
		must(t, err)
		tick(t, s)
		ping(t, s, "POST", link+"/start", 200)
		clk.Advance(30 * time.Minute)
		ping(t, s, "POST", link, 200)
		for range 2 {
			clk.Advance(86400*time.Second - 30*time.Minute)
			tick(t, s)
			checkState(t, db, m.CheckID, domain.CheckOK)
			ping(t, s, "POST", link+"/start", 200)
			clk.Advance(30 * time.Minute)
			ping(t, s, "POST", link, 200)
		}
		clk.Advance(86400*time.Second - 30*time.Minute)
		ping(t, s, "POST", link+"/start", 200) // and crashes
		clk.Advance(86400 * time.Second)
		ping(t, s, "POST", link+"/start", 200) // and crashes again
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

func TestHeartbeatFiresOnTheFirstFailureByDefault(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.FailuresToFire = 0
		m, link, err := s.Create(ctx, domain.System, h, core.CheckSettings{})
		must(t, err)
		ping(t, s, "POST", link, 200)
		ping(t, s, "POST", link+"/fail", 200)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		web := httpMonitor("http://127.0.0.1:1")
		web.FailuresToFire = 0
		probe, _, err := s.Create(ctx, domain.System, web, core.CheckSettings{})
		must(t, err)
		if probe.FailuresToFire != 2 {
			t.Fatal(probe.FailuresToFire)
		}
	})
}

// Pings get lost while the database is down, and so does leadership.
func TestHeartbeatGraceStartsAgainWithLeadership(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		m, link, err := s.Create(t.Context(), domain.System, heartbeat(), core.CheckSettings{})
		must(t, err)
		ping(t, s, "GET", link, 200)
		term, lost := context.WithCancel(t.Context())
		_, err = s.Tick(term)
		must(t, err)
		lost()
		clk.Advance(10 * time.Minute)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)
		clk.Advance(75 * time.Second)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

// An upgrade takes a minute, and every job that pinged meanwhile was turned away.
func TestRestartLeavesTimeForTheNextPing(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		frequent, backup := heartbeat(), heartbeat()
		frequent.Config.HeartbeatGrace = 0
		backup.Name, backup.IntervalSeconds, backup.Config.HeartbeatGrace = "Nightly", 86400, 0
		f, link, err := s.Create(ctx, domain.System, frequent, core.CheckSettings{})
		must(t, err)
		b, nightly, err := s.Create(ctx, domain.System, backup, core.CheckSettings{})
		must(t, err)
		ping(t, s, "GET", nightly, 200)
		clk.Advance(86400*time.Second - 90*time.Second)
		ping(t, s, "GET", link, 200)
		clk.Advance(90 * time.Second)
		s = service(t, db, clk)
		tick(t, s)
		clk.Advance(30 * time.Second)
		tick(t, s)
		checkState(t, db, f.CheckID, domain.CheckOK)
		ping(t, s, "GET", link, 200)
		// Nobody waits another day to hear about the backup.
		clk.Advance(5 * time.Minute)
		tick(t, s)
		checkState(t, db, b.CheckID, domain.CheckFiring)
	})
}

func TestApplyingConfigKeepsAHeartbeatWaiting(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		m := heartbeat()
		m.Managed = true
		m.CreatedAt, m.UpdatedAt = clk.Now(), clk.Now()
		hash := id.Hash("flhb_token")
		must(t, db.ConfigPutMonitor(ctx, m, domain.Check{Name: m.Name, Managed: true}, &hash))
		tick(t, s)
		clk.Advance(5 * time.Minute)
		ping(t, s, "GET", "/hb/flhb_token", 200)
		clk.Advance(30 * time.Second)
		list, err := db.Monitors(ctx)
		must(t, err)
		c, err := db.Check(ctx, list[0].CheckID)
		must(t, err)
		m = list[0]
		m.Config.HeartbeatGrace = 20
		m.UpdatedAt = clk.Now()
		must(t, db.ConfigPutMonitor(ctx, m, c, &hash))
		tick(t, s)
		checkState(t, db, c.ID, domain.CheckOK)
	})
}

func TestFailuresAreLoggedWithTheirCause(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		var logs bytes.Buffer
		s.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		_, link, err := s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{})
		must(t, err)
		_, _, err = s.Create(ctx, domain.System, httpMonitor("http://127.0.0.1:1"), core.CheckSettings{})
		must(t, err)
		s.Sink = failingSink{s.Sink}
		ping(t, s, "GET", link, 500)
		tick(t, s)
		waitForWorkers(t, s)
		if strings.Count(logs.String(), "record failed") != 2 || strings.Contains(logs.String(), strings.TrimPrefix(link, "https://fl.example/hb/")) {
			t.Fatal(logs.String())
		}
	})
}

// Leadership can move to a replica whose clock is behind, and clocks get corrected.
func TestOutageRightAfterTheClockStepsBack(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		m, link, err := s.Create(ctx, domain.System, heartbeat(), core.CheckSettings{})
		must(t, err)
		ping(t, s, "GET", link, 200)
		clk.Advance(-3 * time.Second)
		for range 3 {
			clk.Advance(time.Second)
			ping(t, s, "GET", link+"/fail", 200)
		}
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}
