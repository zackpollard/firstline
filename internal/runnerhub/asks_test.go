package runnerhub

import (
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestAskingIsOffered(t *testing.T) {
	good := func() *runnerproto.Capabilities {
		return &runnerproto.Capabilities{OS: "linux", Arch: "amd64", Version: "test", Tools: []string{"read_file"}, CommandRevision: strings.Repeat("a", 64), Asks: &domain.HostList{Paths: []string{"/srv"}}}
	}
	specs, err := capabilities(good())
	if err != nil {
		t.Fatal(err)
	}
	list, revision, ok := runnerproto.Asking(specs)
	if !ok || revision != strings.Repeat("a", 64) || !slices.Equal(list.Paths, []string{"/srv"}) {
		t.Fatal(list, revision, ok)
	}
	if i := slices.IndexFunc(specs, func(s domain.ToolSpec) bool { return s.Name == runnerproto.AskTool }); specs[i].Class != domain.ClassPlatform {
		t.Error("an older core would offer it as a tool")
	}
	for name, edit := range map[string]func(*runnerproto.Capabilities){
		"no revision": func(v *runnerproto.Capabilities) { v.CommandRevision = "" },
		"too long":    func(v *runnerproto.Capabilities) { v.Asks.Paths = []string{strings.Repeat("a", 40<<10)} },
		"bad pattern": func(v *runnerproto.Capabilities) { v.Asks.Containers = []string{"["} },
	} {
		v := good()
		edit(v)
		if _, err := capabilities(v); err == nil {
			t.Error("took", name)
		}
	}
}

func TestACallOutsideTheList(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		h := testHub(t, s, clk, "one")
		serve(t, h)
		srv := listen(t, h)
		pk, sk, _ := ed25519.GenerateKey(rand.Reader)
		r := enroll(t, h, issue(t, h, "db"), pk, 200)
		revision := strings.Repeat("a", 64)
		conn := connectAs(t, srv.URL, r.RunnerID, sk, "ready", runnerproto.Capabilities{
			Tools: []string{"read_file", "list_dir", "docker_restart"}, CommandRevision: revision, Asks: &domain.HostList{Paths: []string{"/srv"}, ReadOnlyContainers: []string{"db"}}})

		sent := "" // another tool than the call has
		queue := func(tool, args, reason string, bind func(domain.ToolCall) string, queued string) string {
			t.Helper()
			now := clk.Now()
			deadline := now.Add(time.Minute)
			call := &domain.ToolCall{Actor: domain.UserActor("usr_1"), Tool: tool, Class: runnerproto.Builtins[tool].Class, Args: []byte(args), RunnerID: &r.RunnerID, Reason: reason,
				Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &deadline}
			if err := s.InsertToolCall(t.Context(), call); err != nil {
				t.Fatal(err)
			}
			if err := s.BindScript(t.Context(), *call, bind(*call)); err != nil {
				t.Fatal(err)
			}
			if err := s.QueueRunnerCall(t.Context(), domain.RunnerCall{ID: call.ID, RunnerID: r.RunnerID, Tool: cmp.Or(sent, tool), Args: []byte(queued), DeadlineAt: deadline}); err != nil {
				t.Fatal(err)
			}
			return call.ID
		}
		const listed, outside = `{"path":"/srv/a"}`, `{"path":"/etc/exports"}`
		bound := func(c domain.ToolCall) string { return c.Bound(revision) }
		none := func(domain.ToolCall) string { return "" }
		for name, id := range map[string]string{
			// As a core of an earlier version leaves it, which takes it for a read like any other.
			"not bound":          queue("read_file", outside, "why", none, outside),
			"another session":    queue("read_file", outside, "why", func(c domain.ToolCall) string { return c.Bound(strings.Repeat("b", 64)) }, outside),
			"another call":       queue("read_file", outside, "why", func(c domain.ToolCall) string { c.ID = "other"; return c.Bound(revision) }, outside),
			"other arguments":    queue("read_file", listed, "why", bound, outside),
			"listed by now":      queue("read_file", listed, "why", bound, listed),
			"no reason":          queue("read_file", outside, "", bound, outside),
			"ruled out":          queue("docker_restart", `{"container":"db"}`, "why", bound, `{"container":"db"}`),
			"a tool that is off": queue("docker_restart", `{"container":"web"}`, "why", none, `{"container":"web"}`),
		} {
			t.Log(name)
			h.wantUnsent(t, id, "needs a person's approval on this host")
		}
		sent = "list_dir"
		h.wantUnsent(t, queue("read_file", outside, "why", bound, outside), "needs a person's approval on this host")
		sent = ""
		received := func(id string) *runnerproto.Call {
			t.Helper()
			m, err := runnerproto.Read(t.Context(), conn)
			if err != nil || m.Call == nil || m.Call.ID != id {
				t.Fatal(m, err)
			}
			return m.Call
		}
		if c := received(queue("read_file", listed, "", none, listed)); c.Reason != "" || c.Revision != "" {
			t.Error("a listed call carries more than before", c)
		}
		if c := received(queue("read_file", outside, "why", bound, outside)); c.Reason != "why" || c.Revision != revision {
			t.Error("no proof", c)
		}
	})
}

// A real runner and a real hub, also when either of them is from before this.
func TestAskingEndToEnd(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		clk.Set(clock.System.Now().Add(time.Minute)) // room for the runner's own clock, as in TestCrossReplicaRunner
		h := testHub(t, s, clk, "one")
		serve(t, h)
		var older atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if older.Load() {
				w = &beforeAsking{ResponseWriter: w}
			}
			h.Handler().ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		dir := t.TempDir()
		write := func(name, text string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
				t.Fatal(err)
			}
		}
		write("runner.yaml", "ask_for_the_rest: true\npaths: [/srv]")
		write("exports", "/data *(ro)")
		startProcess(t, map[string]string{"URL": server.URL, "HOST_ROOT": dir, "TOKEN": issue(t, h, "web-1"), "CONFIG": filepath.Join(dir, "runner.yaml"), "DATA": filepath.Join(dir, "data")})
		var revision string
		connected := func(asks bool) domain.Runner {
			t.Helper()
			var r domain.Runner
			eventually(t, func() bool {
				var err error
				if r, err = s.RunnerByName(t.Context(), "web-1"); err != nil || r.ReplicaID == nil {
					return false
				}
				_, now, ok := runnerproto.Asking(r.Tools)
				changed := now != revision
				if ok == asks && changed {
					revision = now
				}
				return ok == asks && changed
			})
			return r
		}
		read := func(r domain.Runner, bind bool) (string, bool) {
			t.Helper()
			now := clk.Now()
			deadline := now.Add(time.Minute)
			call := &domain.ToolCall{Actor: domain.UserActor("usr_1"), Tool: "read_file", Class: domain.ClassRead, Args: json.RawMessage(`{"path":"/exports"}`), RunnerID: &r.ID, Reason: "to see",
				Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &deadline}
			if err := s.InsertToolCall(t.Context(), call); err != nil {
				t.Fatal(err)
			}
			if bind {
				if err := s.BindScript(t.Context(), *call, call.Bound(revision)); err != nil {
					t.Fatal(err)
				}
			}
			out, err := h.Call(t.Context(), r.ID, call.ID, call.Tool, call.Args, 20*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			return out.Output, out.IsError
		}
		r := connected(true)
		if out, bad := read(r, true); bad || out != "/data *(ro)" {
			t.Fatal(out)
		}
		if out, bad := read(r, false); !bad || !strings.Contains(out, "needs a person's approval") {
			t.Fatal(out)
		}
		// Every connection has its own revision, so an approval doesn't outlive the one it was for.
		was := revision
		eventually(t, func() bool { return drop(t.Context(), s, h) })
		r = connected(true)
		now := revision
		revision = was
		if out, bad := read(r, true); !bad || strings.Contains(out, "/data") {
			t.Fatal(out)
		}
		revision = now
		// A core from before this gets a runner from before this.
		older.Store(true)
		eventually(t, func() bool { return drop(t.Context(), s, h) })
		r = connected(false)
		if slices.ContainsFunc(r.Tools, func(s domain.ToolSpec) bool { return s.Name == "http_check" || domain.IsCommand(s.Name) }) {
			t.Error("offers what an older core can't ask for")
		}
		if out, bad := read(r, false); !bad || !strings.Contains(out, "lists these paths: /srv") {
			t.Fatal(out)
		}
	})
}

// beforeAsking answers like a server of 0.14.0.
type beforeAsking struct{ http.ResponseWriter }

func (o *beforeAsking) WriteHeader(code int) {
	o.Header().Del("Firstline-Asks")
	o.ResponseWriter.WriteHeader(code)
}

func (o *beforeAsking) Unwrap() http.ResponseWriter { return o.ResponseWriter }
