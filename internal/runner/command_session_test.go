package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// fakeCore is the server's end of one session.
type fakeCore struct {
	t        *testing.T
	e        enrolled
	socket   *websocket.Conn
	revision string
	results  chan runnerproto.Result
	ended    chan error
	shutDown context.CancelFunc
}

// connected starts a session of the runner with a server that supports commands.
func (e enrolled) connected(t *testing.T) *fakeCore {
	t.Helper()
	f := &fakeCore{t: t, e: e, results: make(chan runnerproto.Result, 8), ended: make(chan error, 1)}
	ready := make(chan bool)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Firstline-Commands", "1")
		w.Header().Set("Firstline-Containers", "1")
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.CloseNow()
		_ = runnerproto.Write(r.Context(), socket, runnerproto.Message{Type: "challenge", Nonce: strings.Repeat("x", 32)})
		auth, err := runnerproto.Read(r.Context(), socket)
		if err != nil {
			t.Error(err)
			return
		}
		_ = runnerproto.Write(r.Context(), socket, runnerproto.Message{Type: "ready"})
		f.socket, f.revision = socket, auth.Host.CommandRevision
		close(ready)
		for {
			m, err := runnerproto.Read(r.Context(), socket)
			if err != nil {
				return
			}
			if m.Result != nil {
				f.results <- *m.Result
				_ = runnerproto.Write(r.Context(), socket, runnerproto.Message{Type: "ack", Ack: m.Result.ID})
			}
		}
	}))
	t.Cleanup(srv.Close)
	e.url = srv.URL
	ctx, cancel := context.WithCancel(t.Context())
	f.shutDown = cancel
	var session sync.WaitGroup
	t.Cleanup(func() { cancel(); session.Wait(); e.workers.Wait() }) // both write to the test's folder
	session.Go(func() {
		_, err := e.session(ctx)
		f.ended <- err
	})
	select {
	case <-ready:
	case err := <-f.ended:
		t.Fatal(err)
	}
	return f
}

// send hands the runner a script for the host.
func (f *fakeCore) send(id, script string, seconds int) {
	f.t.Helper()
	args, err := json.Marshal(map[string]any{"command": script, "expected": "ok", "seconds": seconds, "uid": strconv.Itoa(os.Geteuid())})
	if err != nil {
		f.t.Fatal(err)
	}
	call := runnerproto.Call{ID: id, Tool: "run_command", Class: runnerproto.Builtins["run_command"].Class, Args: args, Reason: "repair", Revision: f.revision, Deadline: f.e.clk.Now().Add(time.Minute)}
	call.Sign(f.e.core, f.e.state.ID)
	if err := runnerproto.Write(f.t.Context(), f.socket, runnerproto.Message{Type: "call", Call: &call}); err != nil {
		f.t.Fatal(err)
	}
}

// outcome waits for what became of a call, whether or not the server is still there to hear it.
func (f *fakeCore) outcome(id string) string {
	f.t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		select {
		case r := <-f.results:
			if r.ID == id {
				return r.Output
			}
		default:
		}
		for _, r := range f.e.state.pending() {
			if r.ID == id && len(f.ended) > 0 {
				return r.Output
			}
		}
	}
	f.t.Fatal("no result of", id)
	return ""
}

func exists(t *testing.T, path string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the script didn't start")
		}
	}
}

// An app can come up, or go away, because of the script. That changes which tools the host has.
func TestSettingsThatChangeWhileACommandRuns(t *testing.T) {
	const allowed = "commands: {host: true}\n"
	for name, tc := range map[string]struct {
		settings string
		goesOn   bool
	}{
		"a comment":          {allowed + "# a note", true},
		"other tools":        {allowed + "tools: {disable: [host_info]}", true},
		"another script":     {allowed + "scripts: {tidy: {class: operate, command: [/bin/true]}}", true},
		"commands off":       {"tools: {disable: [host_info]}", false},
		"only in containers": {"commands: {containers: [app]}", false},
		"broken":             {"commands: [", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := enrolledClient(t)
			put(t, e.host.configFile, allowed)
			f := e.connected(t)
			began, goOn := filepath.Join(e.host.root, "began"), filepath.Join(e.host.root, "go-on")
			f.send("one", fmt.Sprintf("echo > '%s'; while ! test -e '%s'; do sleep .05; done; echo finished", began, goOn), 20)
			exists(t, began)
			put(t, e.host.configFile, tc.settings)
			if !tc.goesOn {
				if got := f.outcome("one"); !strings.HasPrefix(got, "Killed the command, because the runner's settings changed.") {
					t.Error(got)
				}
				return
			}
			select {
			case err := <-f.ended:
				t.Fatal("the session ended while the script ran: ", err)
			case <-time.After(4500 * time.Millisecond): // it looks every two seconds
			}
			put(t, goOn, "")
			if got := f.outcome("one"); !strings.HasPrefix(got, "Exit code 0 ") || !strings.HasSuffix(got, "finished\n") {
				t.Error(got)
			}
			select {
			case err := <-f.ended:
				if !errors.Is(err, errConfigChanged) {
					t.Error(err)
				}
			case <-time.After(10 * time.Second):
				t.Error("it never told the server about the new settings")
			}
		})
	}
}

func TestWhyACommandStopped(t *testing.T) {
	for name, tc := range map[string]struct {
		seconds int
		stop    func(*fakeCore)
		want    string
	}{
		"the server stops it": {20, func(f *fakeCore) {
			_ = runnerproto.Write(t.Context(), f.socket, runnerproto.Message{Type: "stop", Ack: "one"})
		}, "Firstline stopped it"},
		"the server goes away": {20, func(f *fakeCore) { _ = f.socket.CloseNow() }, "the connection to Firstline was lost"},
		"the runner ends":      {20, func(f *fakeCore) { f.shutDown() }, "the runner was shut down"},
		"its own limit":        {1, func(*fakeCore) {}, "its time was up"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := enrolledClient(t)
			put(t, e.host.configFile, "commands: {host: true}")
			f := e.connected(t)
			began := filepath.Join(e.host.root, "began")
			f.send("one", fmt.Sprintf("echo > '%s'; echo before; sleep 30", began), tc.seconds)
			exists(t, began)
			tc.stop(f)
			got := f.outcome("one")
			if !strings.HasPrefix(got, "Killed the command, because "+tc.want+". What it did before that stays, so check before repeating it.\n") || !strings.HasSuffix(got, "before\n") {
				t.Error(got)
			}
			if strings.Count(got, "because") != 1 {
				t.Errorf("it gives two reasons: %s", got)
			}
		})
	}
}

// One that waits for another call to end hasn't started.
func TestStoppedBeforeItsTurn(t *testing.T) {
	e := enrolledClient(t)
	put(t, e.host.configFile, "commands: {host: true}")
	f := e.connected(t)
	e.slots <- struct{}{} // the only one
	f.send("one", "echo ran >> '"+e.ran+"'", 5)
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, waits := e.commands.Load("one"); waits {
			break
		}
	}
	if err := runnerproto.Write(t.Context(), f.socket, runnerproto.Message{Type: "stop", Ack: "one"}); err != nil {
		t.Fatal(err)
	}
	if got := f.outcome("one"); got != "It didn't run, because Firstline stopped it." {
		t.Error(got)
	}
	<-e.slots
	if e.runs() != 0 {
		t.Error("it ran")
	}
}

// Nobody may take a command that never started for one that didn't help.
func TestCommandsThatNeverStart(t *testing.T) {
	cid, nid, image := strings.Repeat("a", 64), strings.Repeat("b", 64), "sha256:"+strings.Repeat("c", 64)
	const settings = "commands: {host: true, containers: [app], docker: true, networks: [edge]}"
	script := func() map[string]any {
		return map[string]any{"command": "true", "expected": "ok", "seconds": 2}
	}
	inside := func() map[string]any {
		return map[string]any{"command": "true", "expected": "ok", "seconds": 2, "container": "app", "containerId": cid, "image": image, "user": "root"}
	}
	network := func() map[string]any {
		return map[string]any{"container": "app", "containerId": cid, "image": image, "network": "edge", "expected": "ok"}
	}
	const no = runnerproto.DidNotRun
	for name, tc := range map[string]struct {
		tool     string
		args     func() map[string]any
		settings string // instead of the usual ones, after the call was made
		status   int    // Docker's answer to the step that would start it, and 1 when it hangs up
		want     string // the whole output, or how it starts when it ends with "…"
	}{
		"host commands off":     {"run_command", script, "commands: {containers: [app]}", 0, no + ", because …"},
		"another session":       {"run_command", script, settings + "\n# edited", 0, no + ", because …"},
		"broken settings":       {"run_command", script, "commands: [", 0, no + ", because this host's runner configuration is invalid, and the runner's log says why."},
		"container not allowed": {"run_command", inside, "commands: {host: true, containers: [other], docker: true, networks: [edge]}", 0, no + ", because …"},
		"container paused":      {"run_command", inside, "", http.StatusConflict, no + ", because the Docker Engine returned HTTP 409: container app is paused, unpause the container before exec."},
		"docker fails":          {"run_command", inside, "", http.StatusInternalServerError, no + ", because the Docker Engine returned HTTP 500: container app is paused, unpause the container before exec."},
		"docker hangs up":       {"run_command", inside, "", 1, no + ", because the runner got no answer from the Docker Engine."},
		"network refused":       {"docker_network_connect", network, "", http.StatusForbidden, no + ", because the Docker Engine returned HTTP 403: container app is paused, unpause the container before exec."},
		"network fails":         {"docker_network_connect", network, "", http.StatusInternalServerError, runnerproto.OutcomeUnknown + ", because the Docker Engine returned HTTP 500: container app is paused, unpause the container before exec. Check with docker_inspect before repeating it."},
		"network hangs up":      {"docker_network_connect", network, "", 1, runnerproto.OutcomeUnknown + ", because the runner got no answer from the Docker Engine. Check with docker_inspect before repeating it."},
	} {
		t.Run(name, func(t *testing.T) {
			h := engineHost(t, settings, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/containers/app/json":
					fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Name":"/app","Config":{}}`, cid, image)
				case "/networks/edge":
					fmt.Fprintf(w, `{"Id":%q,"Name":"edge"}`, nid)
				case "/containers/" + cid + "/exec", "/networks/" + nid + "/connect":
					if tc.status == 1 {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(tc.status)
					fmt.Fprint(w, `{"message":"container app is paused, unpause the container before exec"}`)
				default:
					t.Error("unexpected request", r.URL.Path)
				}
			})
			ctx, call := commandCall(t, h, tc.tool, tc.args())
			if tc.settings != "" {
				put(t, h.configFile, tc.settings)
			}
			r := h.execute(ctx, call, time.Now())
			start, _, open := strings.Cut(tc.want, "…")
			if !r.IsError || !strings.HasPrefix(r.Output, start) || !open && r.Output != tc.want {
				t.Errorf("%t %s", r.IsError, r.Output)
			}
		})
	}

	// Without Docker nothing can have happened either.
	h := testHost(t, settings)
	ctx, call := commandCall(t, h, "docker_network_connect", network())
	if r := h.execute(ctx, call, time.Now()); !r.IsError || !strings.HasPrefix(r.Output, no) {
		t.Error(r.Output)
	}
	// It ran out of time, or was stopped, before anything began.
	ctx, call = commandCall(t, h, "run_command", script())
	stopped, stop := context.WithCancelCause(ctx)
	stop(errStopped)
	if r := h.execute(stopped, call, time.Now()); r.Output != no+", because Firstline stopped it." {
		t.Error(r.Output)
	}
	late, cancel := context.WithTimeout(ctx, 0)
	defer cancel()
	if r := h.execute(late, call, time.Now()); r.Output != no+", because its time was up before it could start." {
		t.Error(r.Output)
	}
}
