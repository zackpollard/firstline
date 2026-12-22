package runnerhub

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

var _ api.RunnerAdmin = (*Hub)(nil)

func testHub(t *testing.T, s *store.Store, clk *clock.Fake, replica string) *Hub {
	t.Helper()
	box, err := secretbox.New(strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	b := bus.New(s, log)
	if err := s.TouchReplica(t.Context(), replica, "v1"); err != nil {
		t.Fatal(err)
	}
	ready := func(context.Context, domain.ToolCall) error { return nil }
	return New(Deps{Ready: ready, Store: s, Publisher: b, Subscriber: b, Secrets: vault.New(s, box, nil), Clock: clk, Log: log, ReplicaID: replica})
}

func serve(t *testing.T, h *Hub) {
	t.Helper()
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(t.Context())
	wg.Go(func() { _ = h.Run(ctx) })
	wg.Go(func() { _ = h.d.Publisher.(*bus.Bus).Run(ctx) })
	t.Cleanup(func() { cancel(); wg.Wait() })
}

func issue(t *testing.T, h *Hub, name string) string {
	t.Helper()
	tok, raw, err := h.CreateToken(t.Context(), domain.UserActor("admin"), name, map[string]string{"zone": "west"}, time.Hour)
	if err != nil || tok.TokenHash != id.Hash(raw) {
		t.Fatal(err)
	}
	return raw
}

func enroll(t *testing.T, h *Hub, raw string, key []byte, want int) runnerproto.Identity {
	t.Helper()
	data, _ := json.Marshal(runnerproto.Enrollment{Version: 1, Token: raw, Name: "spoofed", PublicKey: key})
	w := httptest.NewRecorder()
	h.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/runner/enroll", bytes.NewReader(data)))
	if w.Code != want {
		t.Fatalf("enrolment status %d, want %d", w.Code, want)
	}
	var identity runnerproto.Identity
	if want == 200 && json.Unmarshal(w.Body.Bytes(), &identity) != nil {
		t.Fatal("invalid identity")
	}
	return identity
}

func TestEnrollment(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		h := testHub(t, s, clk, "one")
		token := issue(t, h, "db")
		key, _, _ := ed25519.GenerateKey(rand.Reader)
		enroll(t, h, token, key[:31], 400)
		identity := enroll(t, h, token, key, 200)
		row, err := s.Runner(ctx, identity.RunnerID)
		if err != nil || row.Name != "db" || row.Labels["zone"] != "west" || row.PublicKey != base64.StdEncoding.EncodeToString(key) {
			t.Fatal(row, err)
		}
		other := testHub(t, s, clk, "two")
		private, err := other.key(ctx)
		if err != nil || !bytes.Equal(identity.PublicKey, private.Public().(ed25519.PublicKey)) {
			t.Fatal("replicas use different signing keys")
		}
		another := issue(t, h, "db")
		newKey, _, _ := ed25519.GenerateKey(rand.Reader)
		enroll(t, other, token, newKey, 403)
		enroll(t, other, another, newKey, 409)
		rows, err := s.RunnerTokens(ctx)
		if err != nil || len(rows) != 2 || rows[0].UsedAt != nil || rows[1].UsedAt == nil || *rows[1].RunnerID != row.ID {
			t.Fatal(rows, err)
		}
		original, _ := s.Runner(ctx, row.ID)
		if original.PublicKey != row.PublicKey {
			t.Fatal("replaced key")
		}
		if err := h.Delete(ctx, domain.System, row.ID); err != nil {
			t.Fatal(err)
		}
		enroll(t, h, another, newKey, 200)
		expiring := issue(t, h, "expired")
		clk.Advance(time.Hour)
		enroll(t, h, expiring, key, 403)
	})
}

func TestCapabilities(t *testing.T) {
	v := runnerproto.Capabilities{OS: "linux", Arch: "amd64", Version: "1.2.3+build.4", Tools: []string{"shell", "shell", "made_up", "script_fake"}, Scripts: map[string]domain.ToolClass{"go": domain.ClassOperate, "bad": domain.ClassPlatform, "BAD": domain.ClassWrite}}
	specs, err := capabilities(&v)
	if err != nil || len(specs) != 2 || specs[0].Name != "script_go" || specs[0].Class != domain.ClassOperate || specs[1].Class != domain.ClassDangerous || specs[1].Description != runnerproto.Builtins["shell"].Description {
		t.Fatal(specs, err)
	}
	for _, edit := range []func(*runnerproto.Capabilities){
		func(v *runnerproto.Capabilities) { v.Tools = make([]string, 129) },
		func(v *runnerproto.Capabilities) { v.OS = "bad\x00" },
		func(v *runnerproto.Capabilities) { v.Arch = strings.Repeat("x", 97) },
		func(v *runnerproto.Capabilities) { v.Tools = []string{"\xff"} },
	} {
		w := v
		edit(&w)
		if _, err := capabilities(&w); err == nil {
			t.Fatal("invalid capabilities accepted")
		}
	}
}

// listen serves a hub until the test ends. It waits for the handlers, which record the
// disconnects, because closing the server doesn't wait for WebSockets.
func listen(t *testing.T, h *Hub) *httptest.Server {
	t.Helper()
	var handlers sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		h.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(func() { srv.Close(); handlers.Wait() })
	return srv
}

func connect(t *testing.T, url, runnerID string, priv ed25519.PrivateKey, want string) *websocket.Conn {
	t.Helper()
	return connectAs(t, url, runnerID, priv, want, runnerproto.Capabilities{Tools: []string{"host_info"}})
}

func connectAs(t *testing.T, url, runnerID string, priv ed25519.PrivateKey, want string, host runnerproto.Capabilities) *websocket.Conn {
	t.Helper()
	host.OS, host.Arch, host.Version = "linux", "amd64", "test"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, url+"/runner/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.CloseNow() })
	m, err := runnerproto.Read(ctx, conn)
	if err != nil || m.Type != "challenge" {
		t.Fatal(m, err)
	}
	sig := ed25519.Sign(priv, runnerproto.Auth(m.Nonce, runnerID))
	err = runnerproto.Write(ctx, conn, runnerproto.Message{Type: "auth", Signature: sig, RunnerID: runnerID, Host: &host})
	if err != nil {
		t.Fatal(err)
	}
	m, err = runnerproto.Read(ctx, conn)
	if err != nil || m.Type != want {
		t.Fatal(m, err)
	}
	return conn
}

func eventually(t *testing.T, fn func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for !fn() {
		select {
		case <-ctx.Done():
			t.Fatal("timed out waiting for background work")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestReplacementAndLiveness(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		srv := listen(t, h)
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		_, bad, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), pk, 200)
		connect(t, srv.URL, r.RunnerID, bad, "rejected")
		connect(t, srv.URL, "unknown", sk, "rejected")
		first := connect(t, srv.URL, r.RunnerID, sk, "ready")
		second := connect(t, srv.URL, r.RunnerID, sk, "ready")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := runnerproto.Read(ctx, first); err == nil || ctx.Err() != nil {
			t.Fatal("old connection remained open")
		}
		check := func(want bool) {
			t.Helper()
			online, err := s.OnlineRunners(ctx)
			if err != nil || (len(online) == 1) != want {
				t.Fatal("store", online, err)
			}
			v, err := h.List(ctx)
			if err != nil || len(v) != 1 || v[0].Online != want {
				t.Fatal("online", v, err)
			}
		}
		check(true)
		clk.Advance(30 * time.Second)
		check(true)
		clk.Advance(time.Millisecond)
		check(false)
		if err := s.TouchReplica(ctx, "one", "v1"); err != nil {
			t.Fatal(err)
		}
		check(true)
		clk.Advance(30 * time.Second)
		check(false)
		if err := h.Revoke(ctx, domain.System, r.RunnerID); err != nil {
			t.Fatal(err)
		}
		if _, err := runnerproto.Read(ctx, second); err == nil || ctx.Err() != nil {
			t.Fatal("revoked connection remained open")
		}
		connect(t, srv.URL, r.RunnerID, sk, "rejected")
		check(false)
	})
}

func TestRecoveryAndDuplicateResults(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		old := testHub(t, s, clk, "old")
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, old, issue(t, old, "db"), pk, 200)
		r, _ := s.Runner(ctx, identity.RunnerID)
		at, err := s.ConnectRunner(ctx, "old", r)
		if err != nil {
			t.Fatal(err)
		}
		row := domain.RunnerCall{RunnerID: r.ID, ID: "lost", Tool: "host_info", Args: []byte("{}"), DeadlineAt: clk.Now().Add(time.Minute)}
		if err := s.QueueRunnerCall(ctx, row); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.ClaimRunnerCall(ctx, row.ID, "old", at); !ok || err != nil {
			t.Fatal(ok, err)
		}
		fresh := testHub(t, s, clk, "new")
		srv := listen(t, fresh)
		conn := connect(t, srv.URL, r.ID, sk, "ready")
		row.ID = "next"
		if err := s.QueueRunnerCall(ctx, row); err != nil {
			t.Fatal(err)
		}
		eventually(t, func() bool { fresh.mu.Lock(); defer fresh.mu.Unlock(); return fresh.connections[r.ID] != nil })
		if ok, err := s.ClaimRunnerCall(ctx, row.ID, "old", at); ok || err != nil {
			t.Fatal("old socket claimed work", err)
		}
		for range 2 {
			if _, err := fresh.Tick(ctx); err != nil {
				t.Fatal(err)
			}
		}
		read, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		m, err := runnerproto.Read(read, conn)
		if err != nil || m.Call == nil || m.Call.ID != "next" || !m.Call.Verify(identity.PublicKey, r.ID, clk.Now()) {
			t.Fatal(m, err)
		}
		for _, out := range []string{"token=hidden\n" + strings.Repeat("a", 60000) + "end", "replaced"} {
			if err := runnerproto.Write(ctx, conn, runnerproto.Message{Type: "result", Result: &runnerproto.Result{ID: "next", Output: out}}); err != nil {
				t.Fatal(err)
			}
			m, err = runnerproto.Read(read, conn)
			if err != nil || m.Ack != "next" {
				t.Fatal(m, err)
			}
		}
		got, err := s.RunnerDispatch(ctx, "next")
		if err != nil || got.Status != domain.RunnerCallDone || !got.Truncated || len(got.Output) > runnerproto.MaxOutput || strings.Contains(got.Output, "hidden") || !strings.HasSuffix(got.Output, "end") {
			t.Fatal("invalid result", err)
		}
		events, _ := s.EventsAfter(ctx, 0, 100)
		n := 0
		for _, e := range events {
			if e.Type == core.EventRunnerResult {
				n++
			}
		}
		if n != 1 {
			t.Fatal("result published", n)
		}
		lost, err := s.RunnerDispatch(ctx, "lost")
		if err != nil || lost.Status != domain.RunnerCallSent || lost.ClaimedBy != "old" {
			t.Fatal(lost, err)
		}
		if result, err := fresh.Call(ctx, r.ID, "lost", "host_info", row.Args, time.Minute); !errors.Is(err, domain.ErrConflict) || result.NotSent {
			t.Fatal(err)
		}
	})
}

func TestScriptBudgets(t *testing.T) {
	v := &runnerproto.Capabilities{OS: "linux", Arch: "amd64", Version: "dev", Scripts: map[string]domain.ToolClass{"backup": domain.ClassOperate}, Tools: []string{"host_info"}}
	for _, tc := range []struct{ ms, want int64 }{
		{0, 300000}, {900000, 900000}, {1234, 1234}, {-1, 0}, {900001, 0},
	} {
		v.ScriptTimeoutsMS = map[string]int64{"host_info": 900000}
		if tc.ms != 0 {
			v.ScriptTimeoutsMS["backup"] = tc.ms
		}
		specs, err := capabilities(v)
		if tc.want == 0 {
			if err == nil {
				t.Fatal("accepted invalid timeout", tc)
			}
			continue
		}
		if err != nil || len(specs) != 2 || specs[0].ScriptTimeoutMS != 0 || specs[1].ScriptTimeoutMS != tc.want {
			t.Fatal(specs, err)
		}
	}
}

func TestCommandCapabilities(t *testing.T) {
	v := runnerproto.Capabilities{OS: "linux", Arch: "amd64", Version: "1", Tools: []string{"run_command"}, CommandRevision: strings.Repeat("a", 64), CommandUID: "1000"}
	specs, err := capabilities(&v)
	if err != nil || len(specs) != 1 || strings.Contains(string(specs[0].Schema), "secrets") || strings.Contains(string(specs[0].Schema), "container") {
		t.Fatal("unexpected old client capabilities")
	}
	v.CommandSecrets = true
	v.CommandUID = ""
	v.CommandContainers = []string{"app-*"}
	specs, err = capabilities(&v)
	if err != nil || len(specs) != 1 || !strings.Contains(string(specs[0].Schema), "secrets") || !slices.Equal(specs[0].CommandContainers, v.CommandContainers) {
		t.Fatal("missing container support")
	}
	if strings.Contains(specs[0].Description, "app-*") {
		t.Error("a host's own words are among Firstline's: ", specs[0].Description)
	}
}
