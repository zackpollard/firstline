package runnerhub

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runner"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/version"
)

func TestRunnerProcess(t *testing.T) {
	if os.Getenv("FIRSTLINE_TEST_RUNNER_CHILD") != "1" {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _ = io.Copy(io.Discard, os.Stdin); cancel() }()
	if err := runner.Main(ctx, nil, os.LookupEnv, slog.New(slog.NewTextHandler(os.Stdout, nil))); err != nil {
		t.Fatal(err)
	}
}

func startProcess(t *testing.T, env map[string]string) <-chan string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestRunnerProcess$")
	cmd.Env = []string{"FIRSTLINE_TEST_RUNNER_CHILD=1", "PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir()}
	for key, value := range env {
		cmd.Env = append(cmd.Env, "FIRSTLINE_RUNNER_"+key+"="+value)
	}
	cmd.Stderr = os.Stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 32)
	done := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
		done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		input.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			t.Error("runner did not stop")
		}
	})
	return lines
}

func TestCrossReplicaRunner(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		// The subprocess uses the system clock. Give signed deadlines room for
		// scheduler delays while the database clock remains fixed.
		clk.Set(clock.System.Now().Add(time.Minute))
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		caller := testHub(t, s, clk, "caller")
		owner := testHub(t, s, clk, "owner")
		serve(t, caller)
		serve(t, owner)
		var destination atomic.Pointer[Hub]
		destination.Store(owner)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			destination.Load().Handler().ServeHTTP(w, r)
		}))
		t.Cleanup(server.Close)
		root, err := os.MkdirTemp("", "r")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(root) })
		if err := os.Mkdir(filepath.Join(root, "run"), 0700); err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("unix", filepath.Join(root, "run/docker.sock"))
		if err != nil {
			t.Fatal(err)
		}
		var actions atomic.Int32
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		engine := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/containers/web-id/restart":
				if r.Method != "POST" {
					t.Error("expected POST")
				}
				actions.Add(1)
				select {
				case started <- struct{}{}:
				default:
				}
				<-release
				w.WriteHeader(204)
			case "/containers/web/json":
				fmt.Fprint(w, `{"Id":"web-id","Name":"/web","Config":{"Env":["VISIBLE=never-print-this","FOO=bar"]},"Other":{"Env":["other-secret"]}}`)
			case "/containers/web-id/logs":
				q := r.URL.Query()
				if q.Get("tail") != "5" || q.Get("since") != "100" || q.Get("follow") != "0" || q.Get("stdout") != "1" || q.Get("stderr") != "1" {
					t.Error(q)
				}
				for i, line := range []string{"discard\nkeep token=private\n", "keep stderr\n"} {
					header := []byte{byte(i + 1), 0, 0, 0, 0, 0, 0, 0}
					binary.BigEndian.PutUint32(header[4:], uint32(len(line)))
					w.Write(header)
					io.WriteString(w, line)
				}
			case "/containers/json":
				fmt.Fprint(w, `[{"Names":["/web"],"Status":"running"},{"Names":["/blocked"],"Status":"failed"}]`)
			case "/containers/web-id/stats":
				if r.URL.Query().Get("stream") != "false" {
					t.Error("streaming stats")
				}
				fmt.Fprint(w, `{"memory":321}`)
			default:
				t.Errorf("unexpected Docker request %s", r.URL.Path)
				w.WriteHeader(500)
			}
		})}
		go func() { _ = engine.Serve(listener) }()
		t.Cleanup(func() { resume(); engine.Close() })
		data := t.TempDir()
		file := filepath.Join(root, "runner.yml")
		tokenFile := filepath.Join(root, "token")
		if err := os.WriteFile(file, []byte("commands: {host: true}\ncontainers: [web]\ntools:\n  enable: [docker_restart]\n"), 0600); err != nil {
			t.Fatal(err)
		}
		token := issue(t, caller, "db")
		if err := os.WriteFile(tokenFile, []byte(token+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		lines := startProcess(t, map[string]string{"URL": server.URL, "HOST_ROOT": root, "TOKEN_FILE": tokenFile, "CONFIG": file, "DATA": data})
		var r domain.Runner
		eventually(t, func() bool {
			rows, err := caller.List(ctx)
			if err != nil || len(rows) != 1 || !rows[0].Online {
				return false
			}
			r = rows[0]
			return true
		})
		if *r.ReplicaID != "owner" || r.Version != version.Version {
			t.Fatal(r)
		}
		now := clk.Now()
		limit := now.Add(time.Minute)
		incident := domain.Incident{Title: "Command", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
		if err := s.CreateIncident(ctx, &incident); err != nil {
			t.Fatal(err)
		}
		command := domain.ToolCall{IncidentID: &incident.ID, Tool: "run_command", RunnerID: &r.ID, Actor: domain.UserActor("user"), Class: domain.ClassDangerous,
			Decision: domain.EffectAsk, DecidedBy: "user", DecidedAt: &now, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &limit,
			Reason: "check execution", Args: fmt.Appendf(nil, `{"command":"echo ready","expected":"ready","seconds":2,"uid":"%d"}`, os.Geteuid())}
		if err := s.InsertToolCall(ctx, &command); err != nil {
			t.Fatal(err)
		}
		for _, spec := range r.Tools {
			if spec.Name == command.Tool {
				if err := s.BindScript(ctx, command, command.RunnerVersion(spec.ScriptRevision)); err != nil {
					t.Fatal(err)
				}
			}
		}
		result, err := caller.Call(ctx, r.ID, command.ID, command.Tool, command.Args, time.Minute)
		if err != nil || result.IsError || !strings.Contains(result.Output, "ready") {
			t.Fatalf("command: %+v %v", result, err)
		}
		for i, tc := range []struct {
			name, args, contains, forbidden string
			failed                          bool
		}{
			{"docker_list", "{}", "web", "blocked", false},
			{"docker_inspect", `{"container":"web"}`, "VISIBLE", "never-print-this", false},
			{"docker_stats", `{"container":"web"}`, "321", "", false},
			{"docker_logs", `{"container":"web","tail":5,"since":"1970-01-01T00:01:40Z","grep":"keep"}`, "keep token=[redacted]\nkeep stderr", "discard", false},
			{"docker_restart", `{"container":"blocked"}`, "not allowed", "", true},
			{"docker_restart", `{"container":"--help"}`, "invalid", "", true},
		} {
			got, err := caller.Call(ctx, r.ID, fmt.Sprintf("test%d", i), tc.name, []byte(tc.args), time.Minute)
			if err != nil || got.IsError != tc.failed || !strings.Contains(got.Output, tc.contains) || tc.forbidden != "" && strings.Contains(got.Output, tc.forbidden) {
				t.Fatalf("%s: %+v %v", tc.name, got, err)
			}
		}
		done := make(chan error, 1)
		go func() {
			result, err := caller.Call(ctx, r.ID, "restart", "docker_restart", []byte(`{"container":"web"}`), time.Minute)
			if err == nil && (result.IsError || !strings.Contains(result.Output, "204")) {
				err = errors.New("restart failed")
			}
			done <- err
		}()
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		owner.mu.Lock()
		old := owner.connections[r.ID]
		owner.mu.Unlock()
		destination.Store(caller)
		old.cancel()
		eventually(t, func() bool {
			owner.mu.Lock()
			defer owner.mu.Unlock()
			return owner.connections[r.ID] != old
		})
		resume()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		eventually(t, func() bool {
			var state struct {
				Pending map[string]any
				Seen    map[string]time.Time
			}
			b, err := os.ReadFile(filepath.Join(data, "runner.json"))
			return err == nil && json.Unmarshal(b, &state) == nil && len(state.Pending) == 0 && !state.Seen["restart"].IsZero()
		})
		events, _ := s.EventsAfter(ctx, 0, 500)
		n := 0
		for _, e := range events {
			if e.Type == core.EventRunnerResult && e.ObjectID == "restart" {
				n++
			}
		}
		if actions.Load() != 1 || n != 1 {
			t.Fatal("restart or result duplicated", actions.Load(), n)
		}
		current, err := s.Runner(ctx, r.ID)
		if err != nil || current.ReplicaID == nil || *current.ReplicaID != "caller" {
			t.Fatal("runner did not transfer to the other replica", err)
		}
		if err := owner.Revoke(ctx, domain.System, r.ID); err != nil {
			t.Fatal(err)
		}
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatal("runner exited after revocation")
				}
				if strings.Contains(line, token) || strings.Contains(line, "private") {
					t.Fatal("secret logged")
				}
				if strings.Contains(line, "unknown or revoked") {
					return
				}
			case <-ctx.Done():
				t.Fatal("runner did not notice revocation")
			}
		}
	})
}
