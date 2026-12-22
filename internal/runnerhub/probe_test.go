package runnerhub

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

func TestProbes(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		public, private, _ := ed25519.GenerateKey(rand.Reader)
		me := enroll(t, h, issue(t, h, "attic"), public, 200)
		m := domain.Monitor{Kind: domain.MonitorTCP, Config: domain.MonitorConfig{Address: "nas:22"}, RunnerID: &me.RunnerID, TimeoutSeconds: 10}
		if _, err := h.Probe(ctx, m); !errors.Is(err, core.ErrRunnerGone) || len(h.Connected()) != 0 {
			t.Fatal("asked a runner that isn't here:", err)
		}

		// One that doesn't allow monitors would hang up over a message that it doesn't know.
		connect(t, srv.URL, me.RunnerID, private, "ready")
		eventually(t, func() bool { return len(h.Connected()) == 1 })
		if r, err := h.Probe(ctx, m); err != nil || !strings.Contains(r.NotChecked, "attic doesn't allow monitors") {
			t.Fatal(r, err)
		}
		old := h.connections[me.RunnerID]
		conn := connectAs(t, srv.URL, me.RunnerID, private, "ready", runnerproto.Capabilities{Tools: []string{"host_info", "monitors"}})
		eventually(t, func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.connections[me.RunnerID] != old })

		// asks starts a probe and returns what the runner is sent.
		type outcome struct {
			domain.ProbeResult
			err error
		}
		asks := func(m domain.Monitor) (runnerproto.Call, <-chan outcome) {
			t.Helper()
			done := make(chan outcome, 1)
			go func() {
				r, err := h.Probe(ctx, m)
				done <- outcome{r, err}
			}()
			got, err := runnerproto.Read(ctx, conn)
			if err != nil || got.Type != runnerproto.TypeProbe || got.Call == nil {
				t.Fatal(got, err)
			}
			return *got.Call, done
		}
		answer := func(callID, output string) {
			t.Helper()
			if err := runnerproto.Write(ctx, conn, runnerproto.Message{Type: runnerproto.TypeProbed, Result: &runnerproto.Result{ID: callID, Output: output}}); err != nil {
				t.Fatal(err)
			}
		}

		call, done := asks(m)
		var p runnerproto.Probe
		if err := json.Unmarshal(call.Args, &p); err != nil || p.Kind != m.Kind || p.Config.Address != "nas:22" || p.TimeoutSeconds != 10 {
			t.Error(p, err)
		}
		if !call.Verify(me.PublicKey, me.RunnerID, clk.Now()) || call.Tool != "monitors" || call.Class != domain.ClassRead {
			t.Errorf("%+v", call)
		}
		answer("someone-elses", `{"problem":"no"}`)
		answer(call.ID, `{"latencyMs":-5,"problem":"password=hunter2hunter2 `+strings.Repeat("x", 9000)+`","certificate":{"notBefore":"2026-01-01T00:00:00Z","notAfter":"2027-01-01T00:00:00Z"},"new":1}`)
		if r := <-done; r.err != nil || strings.Contains(r.Problem, "hunter2") || len(r.Problem) > 600 || r.LatencyMS != 0 || r.Certificate == nil || r.NotChecked != "" {
			t.Errorf("%+v", r)
		}
		call, done = asks(m)
		answer(call.ID, `{"notChecked":"nas:22 isn't listed"}`)
		if r := <-done; r.err != nil || r.NotChecked != "attic didn't check this: nas:22 isn't listed" {
			t.Errorf("%+v", r)
		}
		call, done = asks(m)
		answer(call.ID, `[]`)
		if r := <-done; r.err != nil || r.NotChecked == "" {
			t.Errorf("%+v", r)
		}
		soon := m
		soon.TimeoutSeconds = -4 // leaves a second to answer
		_, done = asks(soon)
		if r := <-done; r.err != nil || r.NotChecked != "attic didn't answer in time" {
			t.Errorf("%+v", r)
		}
		_, done = asks(m)
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if r := <-done; !errors.Is(r.err, core.ErrRunnerGone) {
			t.Errorf("%+v", r)
		}
	})
}

func TestARealRunnerChecksAnAddress(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		photos := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))
		defer photos.Close()
		file := filepath.Join(t.TempDir(), "runner.yaml")
		write := func(text string) {
			if err := os.WriteFile(file, []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write("network: ['" + photos.Listener.Addr().String() + "']\n")
		startProcess(t, map[string]string{"URL": srv.URL, "TOKEN": issue(t, h, "attic"), "DATA": t.TempDir(), "CONFIG": file, "HOST_ROOT": t.TempDir()})
		eventually(t, func() bool { return len(h.Connected()) == 1 })
		runnerID := h.Connected()[0]
		probe := func(url string) domain.ProbeResult {
			r, err := h.Probe(ctx, domain.Monitor{Kind: domain.MonitorHTTP, Config: domain.MonitorConfig{URL: url, Method: "GET"}, RunnerID: &runnerID, TimeoutSeconds: 10})
			if err != nil && !errors.Is(err, core.ErrRunnerGone) {
				t.Error(err)
			}
			return r
		}
		if r := probe(photos.URL); !strings.Contains(r.NotChecked, "doesn't allow monitors") {
			t.Errorf("%+v", r)
		}
		write("monitors: true\nnetwork: ['" + photos.Listener.Addr().String() + "']\n") // it notices by itself
		eventually(t, func() bool { return probe(photos.URL).Problem == "unexpected HTTP status 418" })
		if r := probe("http://192.0.2.1"); r.NotChecked != "attic didn't check this: 192.0.2.1:80 isn't on the network list in its configuration" {
			t.Errorf("%+v", r)
		}
	})
}
