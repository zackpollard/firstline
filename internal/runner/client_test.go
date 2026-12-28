package runner

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// logBuffer collects log lines written from several goroutines.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *logBuffer) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(l.String(), text); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("log never said %q: %s", text, l.String())
		}
	}
}

type enrolled struct {
	*client
	core ed25519.PrivateKey
	clk  *clock.Fake
	log  *logBuffer
	ran  string // holds a line for each time script_fixed ran
}

// enrolledClient is a runner with one script that appends to a file.
func enrolledClient(t *testing.T) enrolled {
	t.Helper()
	h := testHost(t, "")
	ran := filepath.Join(h.root, "ran")
	script := filepath.Join(h.root, "script")
	executable(t, script, "echo ran >> "+ran+"\n")
	put(t, h.configFile, "scripts: {fixed: {class: operate, command: ["+script+"]}}")
	s, err := openState(filepath.Join(h.root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.dir.Close() })
	public, private, _ := ed25519.GenerateKey(rand.Reader)
	s.ID, s.CoreKey = "host", public
	log := &logBuffer{}
	clk := clock.NewFake(time.Unix(1000, 0))
	c := &client{host: h, state: s, clock: clk, log: slog.New(slog.NewTextHandler(log, nil)), ready: make(chan struct{}, 1), slots: make(chan struct{}, 1)}
	return enrolled{client: c, core: private, clk: clk, log: log, ran: ran}
}

func (e enrolled) call(id string, timeout time.Duration) runnerproto.Call {
	call := runnerproto.Call{ID: id, Tool: "script_fixed", Class: domain.ClassOperate, Args: []byte("{}"), Deadline: e.clk.Now().Add(timeout)}
	call.Sign(e.core, "host")
	return call
}

func (e enrolled) runs() int {
	b, _ := os.ReadFile(e.ran)
	return bytes.Count(b, []byte("\n"))
}

// A full disk is a likely reason to call a runner, so it has to say that's what's wrong.
func TestFullDiskIsReported(t *testing.T) {
	e := enrolledClient(t)
	if err := os.RemoveAll(e.state.dir.Name()); err != nil {
		t.Fatal(err)
	}
	e.start(t.Context(), e.call("one", time.Minute), nil)
	e.workers.Wait()
	if e.runs() != 0 {
		t.Fatal("ran a call it could not remember")
	}
	results := e.state.pending()
	if len(results) != 1 || !results[0].IsError || !strings.Contains(results[0].Output, "It didn't run, because") {
		t.Fatal(results)
	}
	if !strings.Contains(e.log.String(), "no such file") {
		t.Fatal(e.log.String())
	}
}

// With the host's clock ahead every call looks late, and the core would otherwise
// report that each one may have run.
func TestLateCallIsAnsweredOnce(t *testing.T) {
	e := enrolledClient(t)
	late := e.call("late", -time.Second)
	for range 2 {
		e.start(t.Context(), late, nil)
	}
	results := e.state.pending()
	if len(results) != 1 || !results[0].IsError || !strings.Contains(results[0].Output, "It didn't run, because") || !strings.Contains(results[0].Output, "clock") {
		t.Fatal(results)
	}
	done := e.call("done", time.Minute)
	e.start(t.Context(), done, nil)
	e.workers.Wait()
	for _, r := range e.state.pending() {
		if err := e.state.ack(r.ID); err != nil {
			t.Fatal(err)
		}
	}
	e.clk.Advance(time.Hour)
	e.start(t.Context(), done, nil)
	if p := e.state.pending(); len(p) != 0 || e.runs() != 1 {
		t.Fatal("answered for a call that had run", p)
	}
}

// An approval is for the connection it was given on. A call that anybody could make can start later.
func TestAnApprovedCallDoesNotOutliveItsConnection(t *testing.T) {
	for name, tc := range map[string]struct {
		revision string
		waits    bool // for a slot, when the connection ends
		runs     bool
	}{
		"approved, and it waits": {"r", true, false}, "approved, just too late": {"r", false, false}, "listed": {"", true, true},
	} {
		e := enrolledClient(t)
		put(t, e.host.configFile, "paths: ["+e.host.root+"]")
		put(t, filepath.Join(e.host.root, "note"), "hello")
		call := runnerproto.Call{ID: "one", Tool: "read_file", Class: domain.ClassRead, Args: []byte(`{"path":"` + filepath.Join(e.host.root, "note") + `"}`), Deadline: e.clk.Now().Add(time.Minute), Reason: "why", Revision: tc.revision}
		e.host.root = "/"
		call.Sign(e.core, "host")
		ended := make(chan struct{})
		if tc.waits {
			e.slots <- struct{}{} // the only one
			e.start(t.Context(), call, ended)
			close(ended)
			if tc.runs {
				<-e.slots
			}
		} else {
			close(ended)
			e.start(t.Context(), call, ended)
		}
		e.workers.Wait()
		p := e.state.pending()
		if len(p) != 1 || p[0].IsError == tc.runs || !tc.runs && !strings.Contains(p[0].Output, "the runner connected again while it waited") {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

func TestForgedCallIsLogged(t *testing.T) {
	e := enrolledClient(t)
	forged := e.call("one", time.Minute)
	forged.ID = "two"
	e.start(t.Context(), forged, nil)
	if len(e.state.pending()) != 0 || e.runs() != 0 || !strings.Contains(e.log.String(), "not signed") {
		t.Fatal(e.log.String())
	}
}

func TestInterruptedCallSaysItMayHaveRun(t *testing.T) {
	e := enrolledClient(t)
	put(t, e.host.configFile, "scripts: {fixed: {class: operate, command: [/bin/sleep, '30']}}")
	ctx, cancel := context.WithCancel(t.Context())
	e.start(ctx, e.call("one", time.Minute), nil)
	time.AfterFunc(50*time.Millisecond, cancel)
	e.workers.Wait()
	if p := e.state.pending(); len(p) != 1 || !strings.Contains(p[0].Output, "runner was shut down") {
		t.Fatal(p)
	}
}

func TestLogSaysWhyThereIsNoConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	start := func(e enrolled) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); _ = e.run(ctx, "flr_private") }()
		t.Cleanup(func() { cancel(); <-done })
	}
	unreachable := enrolledClient(t)
	unreachable.url = "http://" + address
	start(unreachable)
	unreachable.log.waitFor(t, "refused")

	unenrolled := enrolledClient(t)
	unenrolled.url, unenrolled.state.ID = "http://"+address, ""
	start(unenrolled)
	unenrolled.log.waitFor(t, "refused")
	if strings.Contains(unenrolled.log.String(), "flr_private") {
		t.Fatal("logged the token")
	}

	broken := enrolledClient(t)
	put(t, broken.host.configFile, "contaners: [web]")
	start(broken)
	broken.log.waitFor(t, "contaners")
}

func TestPlainHTTPHasToBeAllowed(t *testing.T) {
	_, _, err := serverURL("http://10.0.0.5:8080", false)
	if err == nil || !strings.Contains(err.Error(), "FIRSTLINE_RUNNER_ALLOW_HTTP=true") || !strings.Contains(err.Error(), "https") {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		url     string
		exposed bool
	}{{"http://10.0.0.5:8080", true}, {"ws://firstline:8080/runner/ws", true}, {"http://localhost:8080", false}, {"http://[::1]:8080", false}, {"https://example.org", false}} {
		if _, exposed, err := serverURL(tc.url, true); err != nil || exposed != tc.exposed {
			t.Errorf("%s: %v %v", tc.url, exposed, err)
		}
	}
	run := func(url, allow string) (string, error) {
		log := &logBuffer{}
		env := map[string]string{"FIRSTLINE_RUNNER_URL": url, "FIRSTLINE_RUNNER_ALLOW_HTTP": allow, "FIRSTLINE_RUNNER_DATA": t.TempDir()}
		err := Main(t.Context(), nil, func(k string) (string, bool) { v, ok := env[k]; return v, ok }, slog.New(slog.NewTextHandler(log, nil)))
		return log.String(), err // without a token, Main stops before it connects
	}
	if log, err := run("http://10.0.0.5", "true"); err == nil || !strings.Contains(err.Error(), "TOKEN") || !strings.Contains(log, "not encrypted") {
		t.Fatal(log, err)
	}
	if log, _ := run("https://example.org", "true"); log != "" {
		t.Fatal(log)
	}
	if _, err := run("http://10.0.0.5", "maybe"); err == nil || !strings.Contains(err.Error(), "true or false") {
		t.Fatal(err)
	}
}

// Reading a FIFO that nobody writes to blocks like a disk or mount that stopped answering:
// nothing can interrupt it.
func TestHungToolGivesBackItsSlot(t *testing.T) {
	e := enrolledClient(t)
	put(t, filepath.Join(e.host.root, "proc/uptime"), "60 1")
	fifo := filepath.Join(e.host.root, "proc/loadavg")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if f, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			f.Close() // let the reader go
		}
	})
	hung := runnerproto.Call{ID: "hung", Tool: "host_info", Class: domain.ClassRead, Args: []byte("{}"), Deadline: e.clk.Now().Add(100 * time.Millisecond)}
	hung.Sign(e.core, "host")
	e.start(t.Context(), hung, nil)
	finished := make(chan struct{})
	go func() { e.workers.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for the hung tool")
	}
	if p := e.state.pending(); len(p) != 1 || !strings.Contains(p[0].Output, "took too long") {
		t.Fatal(p)
	}
	e.start(t.Context(), e.call("next", time.Minute), nil)
	e.workers.Wait()
	if e.runs() != 1 {
		t.Fatal("the hung tool still holds the only slot")
	}
	e.hung.Store(maxHung)
	e.start(t.Context(), e.call("refused", time.Minute), nil)
	e.workers.Wait()
	if e.runs() != 1 || !strings.Contains(e.state.Pending["refused"].Output, "It didn't run, because") {
		t.Fatal("kept piling up hung tools", e.state.Pending)
	}
}
