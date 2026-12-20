package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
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
		if next := tick(t, s); !next.Equal(clk.Now().Add(15 * time.Second)) {
			t.Fatal(next)
		}
		clk.Advance(14 * time.Second)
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
		if _, err := s.RunNow(ctx, m.ID); !errors.Is(err, domain.ErrConflict) {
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
		clk.Advance(time.Minute)
		s.Sink = failingSink{s.Sink}
		if _, err := s.Tick(ctx); err == nil {
			t.Fatal("missed sink failure")
		}
		before, err := db.Monitor(ctx, m.ID)
		must(t, err)
		if before.Failures != 0 || !before.NextRunAt.Equal(clk.Now()) {
			t.Fatal(before)
		}
		s = service(t, db, clk)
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
