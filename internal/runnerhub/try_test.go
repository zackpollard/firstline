package runnerhub

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// Trying an app report before it's saved goes through a real runner in a process of its
// own, connected to another replica than the one that's asked: the answer is read on the
// runner, only the problems come back, and the use of the request's secret is recorded.
func TestTryMonitorThroughARunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		// The subprocess uses the system clock. Give signed deadlines room for
		// scheduler delays while the database clock remains fixed.
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx := t.Context()
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Key") != requestMarker {
				t.Error("wrong key", r.Header.Get("X-Key"))
			}
			fmt.Fprint(w, `[{"id":"1","message":"Disk full","wiki":"https://example.org/disk"},{"id":"2","message":"Cert soon"}]`)
		}))
		defer app.Close()
		caller, owner := testHub(t, s, clk, "caller"), testHub(t, s, clk, "owner")
		service := func() *requests.Service {
			return &requests.Service{DB: s, Secrets: vault.New(s, nil, map[string]string{"key": requestMarker}), Runners: caller, Clock: clk}
		}
		caller.d.Requests, owner.d.Requests = service(), service()
		serve(t, caller)
		serve(t, owner)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			owner.Handler().ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		dir := t.TempDir()
		file := filepath.Join(dir, "runner.yaml")
		if err := os.WriteFile(file, []byte("requests: ['"+app.URL+"']"), 0600); err != nil {
			t.Fatal(err)
		}
		lines := startProcess(t, map[string]string{"URL": server.URL, "HOST_ROOT": dir, "TOKEN": issue(t, caller, "web-1"), "CONFIG": file, "DATA": filepath.Join(dir, "data")})
		// The runner's own log must never hold the secret.
		go func() {
			for line := range lines {
				if strings.Contains(line, "cactus") {
					t.Error("logged", line)
				}
			}
		}()
		_, err := caller.d.Requests.Save(ctx, domain.System, requests.Settings{}, requests.Catalog{
			Secrets: []requests.RequestSecret{{Name: "key", Hosts: []string{app.Listener.Addr().String()}, Runners: []string{"web-1"}}},
			Requests: []requests.Request{{Name: "status", Method: http.MethodGet, Class: domain.ClassRead, Description: "What is wrong",
				URL: app.URL, Runner: "web-1", Headers: map[string]string{"X-Key": "{{secret.key}}"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		settings, err := caller.d.Requests.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// The runner is connected and lists the app before the try is made.
		eventually(t, func() bool {
			_, err := caller.d.Requests.Reach(ctx, settings, settings.Requests[0])
			return err == nil
		})

		ms := monitor.New(monitor.Deps{Store: s, Clock: clk, Log: slog.New(slog.DiscardHandler), Apps: caller.d.Requests})
		m := domain.Monitor{
			Name: "Library", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: 30,
			Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}, Link: "wiki"}},
		}
		answer, err := ms.Try(ctx, domain.UserActor("ada"), m)
		if err != nil {
			t.Fatal(err)
		}
		if answer.NotAsked != "" || answer.Problem != "" {
			t.Fatalf("answer: %+v", answer)
		}
		if answer.Report == nil || len(answer.Report.Problems) != 2 || answer.Report.Entries != 2 {
			t.Fatalf("report: %+v", answer.Report)
		}
		if answer.Report.Problems[0].Text != "Disk full" || answer.Report.Problems[0].Link != "https://example.org/disk" {
			t.Errorf("problem: %+v", answer.Report.Problems[0])
		}

		// The try and the use of the secret are in the audit log, under one call, by who
		// tried — as trying a request through a runner records them.
		entries, err := s.Audit(ctx, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var tried *domain.AuditEntry
		var used *domain.AuditEntry
		for i := range entries {
			switch entries[i].Action {
			case "monitor.try":
				tried = &entries[i]
			case "secret.use":
				used = &entries[i]
			}
		}
		if tried == nil || tried.Actor != domain.UserActor("ada") || tried.ObjectKind != "monitor" || tried.ObjectName != "Library" {
			t.Errorf("audit: %+v", entries)
		}
		if used == nil || used.Actor != domain.UserActor("ada") {
			t.Fatalf("no record of who used the secret: %+v", entries)
		}
		var data map[string]string
		if err := json.Unmarshal(used.Data, &data); err != nil {
			t.Fatal(err)
		}
		if data["request"] != "status" || data["runner"] != "web-1" || data["call"] == "" {
			t.Errorf("data: %s", used.Data)
		}
		if tried != nil && data["call"] != tried.ObjectID {
			t.Errorf("the try and the secret use name different calls: %q and %q", tried.ObjectID, data["call"])
		}

		// The answer is cleared from the queue afterwards, like a trial's, and nothing is
		// stored: no monitor, no check, no problem, no run.
		if data["call"] != "" {
			eventually(t, func() bool {
				row, err := s.RunnerDispatch(ctx, data["call"])
				return err == nil && row.Output == ""
			})
		}
		monitors, err := s.Monitors(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(monitors) != 0 {
			t.Errorf("a monitor was stored: %+v", monitors)
		}
	})
}

// A try through a runner that takes the call and says nothing ends with the try's own
// wait. The answer says the runner didn't answer in time, and never blames the app,
// which was never asked.
func TestTryThroughARunnerThatSaysNothing(t *testing.T) {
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

		ms := monitor.New(monitor.Deps{Store: s, Clock: clk, Log: slog.New(slog.DiscardHandler), Apps: caller.d.Requests})
		ms.TryWait = 3 * time.Second // the test doesn't wait out the real 50 seconds
		m := domain.Monitor{
			Name: "Library", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: 300,
			Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}}},
		}
		answerCh := make(chan askResult, 1)
		go func() {
			answer, err := ms.Try(ctx, domain.UserActor("ada"), m)
			answerCh <- askResult{answer, err}
		}()

		// The runner takes the call and says nothing. The app's time is cut to what's
		// left of the try's own wait, here clamped to a second.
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
		if head.TimeoutSeconds != 1 {
			t.Errorf("the app gets %d seconds, want 1: what's left of a 3 second try, at least a second", head.TimeoutSeconds)
		}

		select {
		case got := <-answerCh:
			if got.err != nil {
				t.Fatalf("bare error: %v", got.err)
			}
			if got.answer.NotAsked != "the runner web-1 didn't answer in time. It may be busy, or the app needs longer" {
				t.Errorf("NotAsked %q", got.answer.NotAsked)
			}
			if got.answer.Problem != "" {
				t.Errorf("Problem %q, want empty: the app was never asked", got.answer.Problem)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the try didn't come back")
		}
	})
}

// Through a runner an app has less than the whole wait of a try, so the answer says what the saved
// monitor will give it, whenever that's more.
func TestTryThroughARunnerSaysWhatTheSavedMonitorHas(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for signed deadlines
		ctx := t.Context()
		caller, owner := hubPair(t, s, clk, nil)
		server := listen(t, owner)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, owner, issue(t, owner, "web-1"), pub, 200)
		const address = "https://library.example.org"
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{Requests: []string{address}})
		saveRunnerRequest(t, ctx, caller.d.Requests, requests.Request{
			Name: "status", Description: "What is wrong", Method: "GET", URL: address + "/health", Class: domain.ClassRead, Runner: "web-1",
		})
		ms := monitor.New(monitor.Deps{Store: s, Clock: clk, Log: slog.New(slog.DiscardHandler), Apps: caller.d.Requests})
		for setting, later := range map[int64]string{15: "", 30: ". Once it's saved, it has 30", 300: ". Once it's saved, it has 300"} {
			answered := make(chan askResult, 1)
			go func() {
				answer, err := ms.Try(ctx, domain.UserActor("ada"), domain.Monitor{
					Name: "Library", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: setting,
					Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{Text: []string{"message"}}},
				})
				answered <- askResult{answer, err}
			}()
			msg, err := runnerproto.Read(ctx, peer)
			if err != nil {
				t.Fatal(err)
			}
			var head struct {
				TimeoutSeconds int64 `json:"timeoutSeconds"`
			}
			if err := json.Unmarshal(msg.Call.Args, &head); err != nil || head.TimeoutSeconds < 1 || head.TimeoutSeconds > min(setting, 20) {
				t.Fatalf("%v: the app gets %d of %d seconds", err, head.TimeoutSeconds, setting)
			}
			said := fmt.Sprintf("it didn't answer within %d seconds", head.TimeoutSeconds)
			raw, _ := json.Marshal(exchange.ReportAnswer{Problem: said})
			if err := owner.acceptResult(ctx, connOf(owner, identity.RunnerID), runnerproto.Result{ID: msg.Call.ID, IsError: true, Output: string(raw)}); err != nil {
				t.Fatal(err)
			}
			if got := <-answered; got.err != nil || got.answer.Problem != said+later {
				t.Errorf("%d: %v %+v", setting, got.err, got.answer)
			}
		}
	})
}
