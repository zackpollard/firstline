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

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

const requestMarker = "pencil+cactus/934"

func TestRequestCapabilities(t *testing.T) {
	v := runnerproto.Capabilities{OS: "linux", Arch: "amd64", Version: "1"}
	if specs, err := capabilities(&v); err != nil || len(specs) != 0 {
		t.Fatal("a runner that can't send requests seems to", specs, err)
	}
	v.Tools = []string{runnerproto.RequestTool} // which isn't how it says so
	if specs, err := capabilities(&v); err != nil || len(specs) != 0 {
		t.Fatal(specs, err)
	}
	v.Requests = []string{"http://app:8080", "https://status.internal"}
	specs, err := capabilities(&v)
	if err != nil || len(specs) != 1 || specs[0].Class != domain.ClassPlatform || len(specs[0].Requests) != 2 || specs[0].CommandSecrets {
		t.Fatal(specs, err)
	}
	for _, bad := range [][]string{{"http://App:8080"}, {"http://app/"}, {"http://*"}, {"app"}, make([]string, runnerproto.MaxRequests+1)} {
		v.Requests = bad
		if _, err := capabilities(&v); err == nil {
			t.Error("accepted", bad)
		}
	}
}

// settle waits until a call's fate is known, and returns what the runner's row says about it.
func settle(t *testing.T, s *store.Store, callID string) (domain.RunnerCall, error) {
	t.Helper()
	var row domain.RunnerCall
	eventually(t, func() bool {
		var err error
		row, err = s.RunnerDispatch(t.Context(), callID)
		return err == nil && row.Status != domain.RunnerCallQueued
	})
	_, err := requests.FromRunner(result(row))
	return row, err
}

// Something happens to a request between its approval and the moment it goes to the runner.
func TestRequestLoss(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		caller, owner := testHub(t, s, clk, "caller"), testHub(t, s, clk, "sender")
		server := listen(t, owner)
		var resolved atomic.Bool
		owner.d.Ready = func(context.Context, domain.ToolCall) error {
			if resolved.Load() {
				return requests.Stopped("the incident is resolved")
			}
			return nil
		}
		for n, tc := range []struct {
			name string
			do   func(service *requests.Service, settings requests.Settings, r domain.Runner, c *connection) error
			why  string // empty when it waits for the runner to connect again
		}{
			{"edited", func(service *requests.Service, v requests.Settings, _ domain.Runner, _ *connection) error {
				next := v.Catalog
				next.Secrets = append([]requests.RequestSecret{}, next.Secrets...)
				next.Secrets[0].Hosts = append(next.Secrets[0].Hosts, "new.example")
				_, err := service.Save(ctx, domain.System, v, next)
				return err
			}, "the request's settings changed"},
			{"refused", func(*requests.Service, requests.Settings, domain.Runner, *connection) error {
				resolved.Store(true)
				return nil
			}, "the incident is resolved"},
			{"gone", func(_ *requests.Service, _ requests.Settings, r domain.Runner, c *connection) error {
				_, err := s.DisconnectRunner(ctx, r.ID, "sender", c.at)
				return err
			}, ""},
			{"connected elsewhere", func(_ *requests.Service, _ requests.Settings, r domain.Runner, _ *connection) error {
				_, err := s.ConnectRunner(ctx, "caller", r)
				return err
			}, ""},
			{"nothing", func(*requests.Service, requests.Settings, domain.Runner, *connection) error { return nil }, "sent"},
		} {
			for _, when := range []string{"before its secret is read", "meanwhile"} {
				t.Run(tc.name+" "+when, func(t *testing.T) {
					check := func(err error) {
						t.Helper()
						if err != nil {
							t.Fatal(err)
						}
					}
					name := fmt.Sprintf("host-%d-%d", n, len(when))
					pub, priv, _ := ed25519.GenerateKey(rand.Reader)
					identity := enroll(t, owner, issue(t, owner, name), pub, 200)
					peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", runnerproto.Capabilities{Requests: []string{"http://app:8080"}, CommandSecrets: true})
					var c *connection
					eventually(t, func() bool {
						owner.mu.Lock()
						defer owner.mu.Unlock()
						c = owner.connections[identity.RunnerID]
						return c != nil
					})
					gate := &pausedRead{resume: make(chan struct{})}
					service := &requests.Service{DB: s, Secrets: gate}
					resolved.Store(false)
					owner.d.Requests = service
					_, err := service.Save(ctx, domain.System, requests.Settings{}, requests.Catalog{
						Secrets: []requests.RequestSecret{{Name: "key", Hosts: []string{"app:8080"}, Runners: []string{name}}},
						Requests: []requests.Request{{Name: "jobs", Method: "POST", Class: "operate", Description: "Start a job", URL: "http://app:8080/{job}", Runner: name,
							Headers: map[string]string{"X-Key": "{{secret.key}}"}, Args: map[string]requests.Argument{"job": {Description: "Job", Pattern: ".+"}}}},
					})
					check(err)
					settings, err := service.Load(ctx)
					check(err)
					now, end := clk.Now(), clk.Now().Add(time.Minute)
					call := domain.ToolCall{Tool: "request_jobs", RunnerID: &identity.RunnerID, Actor: domain.UserActor("user"), Class: domain.ClassOperate, Decision: domain.EffectAsk,
						DecidedBy: "user", DecidedAt: &now, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &end, Args: fmt.Appendf(nil, `{"job":"a/b","_version":%q}`, settings.Version("jobs"))}
					check(s.InsertToolCall(ctx, &call))
					order, err := requests.OrderOf(call)
					check(err)
					raw, err := json.Marshal(order)
					check(err)
					_, err = caller.queue(ctx, domain.RunnerCall{ID: call.ID, RunnerID: identity.RunnerID, Tool: runnerproto.RequestTool, Args: raw, DeadlineAt: end})
					check(err)
					if when != "meanwhile" {
						check(tc.do(service, settings, c.runner, c))
					}
					check(owner.sendQueued(ctx, c))
					if when == "meanwhile" {
						eventually(t, func() bool { return gate.reads.Load() > 0 })
						check(tc.do(service, settings, c.runner, c))
					}
					close(gate.resume)
					eventually(t, func() bool { _, busy := c.fetching.Load(call.ID); return !busy })
					switch tc.why {
					case "sent":
					case "":
						row, err := s.RunnerDispatch(ctx, call.ID)
						if err != nil || row.Status != domain.RunnerCallQueued {
							t.Fatal(row, err)
						}
						return
					default:
						_, err := settle(t, s, call.ID)
						if err == nil || err.Error() != tc.why || !errors.As(err, new(requests.Stopped)) {
							t.Fatal(err)
						}
						return
					}
					msg, err := runnerproto.Read(ctx, peer)
					check(err)
					var got exchange.Request
					if msg.Call == nil || !msg.Call.Authentic(identity.PublicKey, identity.RunnerID) || msg.Call.Values["key"] != "private-command-marker" || json.Unmarshal(msg.Call.Args, &got) != nil || got.Args["job"] != "a/b" || got.URL != "http://app:8080/{job}" {
						t.Fatal(msg.Call)
					}
					check(owner.acceptResult(ctx, c, runnerproto.Result{ID: call.ID, Output: "HTTP 200 in 3 ms\nprivate-command-marker"}))
					if row, err := settle(t, s, call.ID); err != nil || row.Output != "HTTP 200 in 3 ms\n[redacted]" {
						t.Fatal("the server didn't mask what the runner missed", row, err)
					}
				})
			}
		}
	})
}

// The runner takes a request and is never heard of again, or comes back without remembering it.
// Whoever asked has to hear that it may have run, and it isn't sent a second time.
func TestRequestNeverAnswered(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		hub := testHub(t, s, clk, "core")
		service := &requests.Service{DB: s, Secrets: vault.New(s, nil, map[string]string{"key": requestMarker}), Runners: hub}
		hub.d.Requests = service
		serve(t, hub)
		server := listen(t, hub)
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		identity := enroll(t, hub, issue(t, hub, "web-1"), pub, 200)
		can := runnerproto.Capabilities{Requests: []string{"http://app:8080"}, CommandSecrets: true}
		peer := connectAs(t, server.URL, identity.RunnerID, priv, "ready", can)
		saved, err := service.Save(t.Context(), domain.System, requests.Settings{}, requests.Catalog{
			Secrets:  []requests.RequestSecret{{Name: "key", Hosts: []string{"app:8080"}, Runners: []string{"web-1"}}},
			Requests: []requests.Request{{Name: "jobs", Method: "POST", Class: "operate", Description: "Start the jobs", URL: "http://app:8080", Runner: "web-1", Headers: map[string]string{"X-Key": "{{secret.key}}"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		ended := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			_, err := service.Try(ctx, domain.System, "lost", "jobs", saved.Revision, nil)
			ended <- err
		}()
		if m, err := runnerproto.Read(t.Context(), peer); err != nil || m.Call == nil || m.Call.ID != "lost" {
			t.Fatal(m, err)
		}
		_ = peer.CloseNow()
		again := connectAs(t, server.URL, identity.RunnerID, priv, "ready", can)
		got := make(chan string, 1)
		go func() {
			if m, err := runnerproto.Read(t.Context(), again); err == nil {
				got <- m.Type
			}
		}()
		if err := <-ended; !errors.Is(err, requests.ErrLost) {
			t.Fatal(err)
		}
		if row, err := s.RunnerDispatch(t.Context(), "lost"); err != nil || row.Status != domain.RunnerCallSent || strings.Contains(string(row.Args), "cactus") {
			t.Fatal(row, err)
		}
		select {
		case kind := <-got:
			t.Fatal("sent it again:", kind)
		default:
		}
	})
}

// A real runner in a process of its own, connected to another replica than the one that's asked.
func TestRequestThroughARunner(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, s *store.Store, clk *clock.Fake, _ storetest.Exec) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for the runner's own clock, as in TestCrossReplicaRunner
		ctx := t.Context()
		var sent atomic.Int32
		var during atomic.Pointer[func(http.ResponseWriter)]
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sent.Add(1)
			if r.Header.Get("X-Key") != requestMarker || r.URL.EscapedPath() != "/jobs/a%2Fb" {
				t.Error("wrong request", r.URL)
			}
			if f := during.Load(); f != nil {
				(*f)(w)
				return
			}
			fmt.Fprintf(w, `{"state":"stuck","echo":%q,"drop":"private-detail"}`, requestMarker)
		}))
		defer app.Close()
		caller, owner := testHub(t, s, clk, "caller"), testHub(t, s, clk, "owner")
		service := func() *requests.Service {
			return &requests.Service{DB: s, Secrets: vault.New(s, nil, map[string]string{"key": requestMarker}), Runners: caller}
		}
		caller.d.Requests, owner.d.Requests = service(), service()
		serve(t, caller)
		serve(t, owner)
		older := atomic.Bool{}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if older.Load() {
				w = &olderCore{ResponseWriter: w}
			}
			owner.Handler().ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		dir := t.TempDir()
		file := filepath.Join(dir, "runner.yaml")
		write := func(yaml string) {
			if err := os.WriteFile(file, []byte(yaml), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write("requests: ['" + app.URL + "']")
		lines := startProcess(t, map[string]string{"URL": server.URL, "HOST_ROOT": dir, "TOKEN": issue(t, caller, "web-1"), "CONFIG": file, "DATA": filepath.Join(dir, "data")})
		saved, err := caller.d.Requests.Save(ctx, domain.System, requests.Settings{}, requests.Catalog{
			Secrets: []requests.RequestSecret{{Name: "key", Hosts: []string{app.Listener.Addr().String()}, Runners: []string{"web-1"}}},
			Requests: []requests.Request{{Name: "jobs", Method: "POST", Class: "operate", Description: "Jobs", URL: app.URL + "/jobs/{job}", Runner: "web-1", Headers: map[string]string{"X-Key": "{{secret.key}}"},
				Args: map[string]requests.Argument{"job": {Description: "Job", Pattern: ".+"}}, Answer: requests.Answer{Fields: []requests.AnswerField{{Name: "state", Path: "state"}, {Name: "echo", Path: "echo"}, {Name: "age", Path: "age"}}}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		settings, err := caller.d.Requests.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		try := func() (requests.RequestResult, error) {
			calls++
			return caller.d.Requests.Try(ctx, domain.UserActor("admin"), fmt.Sprintf("try-%d", calls), "jobs", saved.Revision, map[string]string{"job": "a/b"})
		}
		reachable := func(want string) {
			t.Helper()
			eventually(t, func() bool {
				_, err := caller.d.Requests.Reach(ctx, settings, settings.Requests[0])
				return want == "" && err == nil || want != "" && err != nil && strings.Contains(err.Error(), want)
			})
		}
		reachable("")
		out, err := try()
		if err != nil || out.Failed || !strings.HasPrefix(out.Output, "HTTP 200 in ") || !strings.HasSuffix(out.Output, "\n{\"echo\":\"[redacted]\",\"state\":\"stuck\"}\nOther fields left out.\nNo match for age") || sent.Load() != 1 {
			t.Fatal(out, err, sent.Load())
		}
		if used, err := s.Audit(ctx, 0, 1); err != nil || len(used) != 1 || used[0].Action != "secret.use" || used[0].Actor.ID != "admin" || string(used[0].Data) != `{"call":"try-1","request":"jobs","runner":"web-1"}` {
			t.Fatal("no record of who used the secret, and where it went", used, err)
		}
		row, err := s.RunnerDispatch(ctx, "try-1")
		if err != nil || row.Output != "" || strings.Contains(string(row.Args), app.URL) || strings.Contains(string(row.Args), "secret") {
			t.Fatal("the queue keeps more than it needs", row, err)
		}

		write("requests: ['http://other:8080']")
		reachable("doesn't list " + app.URL)
		if _, err := try(); err == nil || !strings.Contains(err.Error(), "the runner web-1 doesn't list "+app.URL) || sent.Load() != 1 {
			t.Fatal(err)
		}
		// The server hasn't heard of the edit yet when it hands over the request.
		stale := &requests.Service{DB: s, Secrets: caller.d.Requests.Secrets, Runners: unlisted{caller, func() { write("requests: []") }}}
		write("requests: ['" + app.URL + "']")
		reachable("")
		if _, err := stale.Try(ctx, domain.System, "stale", "jobs", saved.Revision, map[string]string{"job": "a/b"}); err == nil || !errors.As(err, new(requests.Stopped)) || sent.Load() != 1 {
			t.Fatal("the runner went by the server's word", err)
		}

		write("requests: ['" + app.URL + "']")
		reachable("")
		reconnect := func() { t.Helper(); eventually(t, func() bool { return drop(ctx, s, owner) }) }
		older.Store(true)
		reconnect()
		reachable("too old")
		older.Store(false)
		reconnect()
		reachable("")

		// The connection goes while the app is working, and the answer comes with the next one.
		again := func(w http.ResponseWriter) {
			if !drop(ctx, s, owner) {
				t.Error("nothing to drop")
			}
			time.Sleep(100 * time.Millisecond)
			fmt.Fprint(w, `{"state":"later"}`)
		}
		during.Store(&again)
		sent.Store(0)
		if out, err = try(); err != nil || !strings.Contains(out.Output, `"state":"later"`) || sent.Load() != 1 {
			t.Fatal(out, err, sent.Load())
		}
		reachable("")
		cut := func(http.ResponseWriter) { panic(http.ErrAbortHandler) }
		during.Store(&cut)
		sent.Store(0)
		if _, err = try(); !errors.Is(err, requests.ErrLost) || sent.Load() != 1 {
			t.Fatal(err, sent.Load())
		}

		if err := owner.Revoke(ctx, domain.System, mustRunner(t, s).ID); err != nil {
			t.Fatal(err)
		}
		if _, err = try(); err == nil || err.Error() != "there's no runner named web-1" {
			t.Fatal(err)
		}
		state, err := os.ReadFile(filepath.Join(dir, "data/runner.json"))
		if err != nil || strings.Contains(string(state), "cactus") {
			t.Fatal("the runner's state has the secret", err)
		}
		for {
			select {
			case line := <-lines:
				if strings.Contains(line, "cactus") || strings.Contains(line, "private-detail") {
					t.Fatal("logged", line)
				}
			default:
				return
			}
		}
	})
}

func mustRunner(t *testing.T, s *store.Store) domain.Runner {
	t.Helper()
	r, err := s.RunnerByName(t.Context(), "web-1")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// drop ends the runner's connection. It returns false while the hub doesn't list the one in the
// database yet, which is there a moment earlier.
func drop(ctx context.Context, s *store.Store, h *Hub) bool {
	r, err := s.RunnerByName(ctx, "web-1")
	if err != nil || r.ConnectedAt == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	c := h.connections[r.ID]
	if c == nil || !c.at.Equal(*r.ConnectedAt) {
		return false
	}
	c.cancel()
	return true
}

// unlisted has the host's owner take an address off the list right before a call is queued.
type unlisted struct {
	*Hub
	edit func()
}

func (u unlisted) Call(ctx context.Context, runnerID, callID, tool string, args json.RawMessage, timeout time.Duration) (core.RunnerResult, error) {
	u.edit()
	return u.Hub.Call(ctx, runnerID, callID, tool, args, timeout)
}

// olderCore answers like a server from before runners could send requests.
type olderCore struct{ http.ResponseWriter }

func (o *olderCore) WriteHeader(code int) {
	o.Header().Del("Firstline-Requests")
	o.ResponseWriter.WriteHeader(code)
}

func (o *olderCore) Unwrap() http.ResponseWriter { return o.ResponseWriter }
