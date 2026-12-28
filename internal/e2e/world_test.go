// Package e2e runs game days: a whole Firstline with a real runner, broken on
// purpose, with only the model, Docker and the phone replaced.
package e2e

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/app"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runner"
	"github.com/zackpollard/firstline/internal/web"
)

const password = "correct horse battery"

var fakeClaude string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakeclaude")
	if err != nil {
		panic(err)
	}
	fakeClaude = filepath.Join(dir, "claude")
	build := exec.Command("go", "build", "-buildvcs=false", "-o", fakeClaude, "./fakeclaude")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		panic(err)
	}
	// The stand-in keeps its sessions where Claude Code does, but not in a real one's folder.
	if os.Getenv("FIRSTLINE_EVAL_CLAUDE") == "" {
		os.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, "config"))
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// world is one installation and everything around it.
type world struct {
	pages *web.Reader
	// knownFix is the command a person said had worked, which the model may ask to run.
	knownFix string
	// mayLook allows it to ask for a command that only looks, where nothing says what the cause is.
	mayLook    bool
	runnerDirs []string
	runnerYAML string // what outage adds to its runner's configuration
	logs       testLog
	t          *testing.T
	url        string
	claude     string // its directory: play.json, trace.log
	client     *http.Client
	env        map[string]string
	docker     *docker
	phone      *phone
	servers    []*server
}

type server struct {
	url  string
	stop func()
}

type options struct {
	pages    *web.Reader
	play     string
	agent    string // a real Claude Code to use instead of the stand-in
	database string
	settings map[string]any // section -> fields to change
}

func newWorld(t *testing.T, o options) *world {
	t.Helper()
	w := &world{pages: o.pages, t: t, claude: t.TempDir(), phone: newPhone(t), docker: newDocker(t)}
	w.logs.t = t
	if o.play == "" {
		o.play = `{"rules": []}`
	}
	w.setPlay(o.play)
	if err := os.Link(fakeClaude, filepath.Join(w.claude, "claude")); err != nil {
		data, readErr := os.ReadFile(fakeClaude)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err := os.WriteFile(filepath.Join(w.claude, "claude"), data, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	data := t.TempDir()
	if o.database == "" {
		o.database = "sqlite://" + filepath.Join(data, "firstline.db")
	}
	w.env = map[string]string{
		"FIRSTLINE_DATA_DIR": data, "FIRSTLINE_DATABASE_URL": o.database, "FIRSTLINE_SECRET_KEY": strings.Repeat("k", 40),
		"FIRSTLINE_SETUP_TOKEN": "setup-token", "FIRSTLINE_WATCH_TOKEN": "watch-token", "FIRSTLINE_CLAUDE_BIN": filepath.Join(w.claude, "claude"),
	}
	if o.agent != "" {
		w.env["FIRSTLINE_CLAUDE_BIN"] = o.agent
	}
	jar, _ := cookiejar.New(nil)
	w.client = &http.Client{Jar: jar, Timeout: 20 * time.Second}
	w.url = w.startServer().url
	w.call("POST", "/auth/setup", map[string]any{"token": "setup-token", "name": "Ada", "email": "ada@example.com", "password": password}, nil)
	settings := map[string]any{
		"correlation": map[string]any{"graceSeconds": 0, "groupSeconds": 300, "reopenSeconds": 900, "resolveSeconds": 1},
		"responder":   map[string]any{"enabled": true, "mode": "assist"},
	}
	for section, fields := range o.settings {
		merged, _ := settings[section].(map[string]any)
		if merged == nil {
			merged = map[string]any{}
		}
		for k, v := range fields.(map[string]any) {
			merged[k] = v
		}
		settings[section] = merged
	}
	for section, fields := range settings {
		w.changeSettings(section, fields.(map[string]any))
	}
	return w
}

func (w *world) changeSettings(section string, fields map[string]any) {
	w.t.Helper()
	var all map[string]map[string]any
	w.call("GET", "/settings", nil, &all)
	for k, v := range fields {
		all[section][k] = v
	}
	w.call("PUT", "/settings/"+section, all[section], nil)
}

func (w *world) setPlay(play string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.claude, "play.json"), []byte(play), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) trace() string {
	data, _ := os.ReadFile(filepath.Join(w.claude, "trace.log"))
	return string(data)
}

// startServer runs another server process over the same database.
func (w *world) startServer() *server {
	w.t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		w.t.Fatal(err)
	}
	address := listener.Addr().String()
	env := map[string]string{"FIRSTLINE_LISTEN": address, "FIRSTLINE_PUBLIC_URL": "http://" + address, "FIRSTLINE_REPLICA_ID": address}
	if w.url != "" {
		env["FIRSTLINE_PUBLIC_URL"] = w.url
	}
	for k, v := range w.env {
		env[k] = v
	}
	cfg, err := config.Load(func(name string) (string, bool) { v, ok := env[name]; return v, ok })
	if err != nil {
		w.t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(&w.logs, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if w.pages == nil {
		w.pages = web.New(web.Options{})
	}
	a, err := app.NewWithReader(context.Background(), cfg, log, w.pages)
	if err != nil {
		w.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := a.Serve(ctx, listener); err != nil {
			w.t.Error(err)
		}
		a.Close()
	}()
	var once sync.Once
	s := &server{url: "http://" + address, stop: func() { once.Do(func() { cancel(); <-done }) }}
	w.t.Cleanup(s.stop)
	w.servers = append(w.servers, s)
	return s
}

// startRunner enrols a host and runs the real runner for it.
func (w *world) startRunner(name, url, yaml string) (stop func()) {
	w.t.Helper()
	var created struct{ Secret string }
	w.call("POST", "/runner-tokens", map[string]any{"name": name}, &created)
	dir := w.t.TempDir()
	w.runnerDirs = append(w.runnerDirs, dir)
	path := filepath.Join(dir, "runner.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		w.t.Fatal(err)
	}
	env := map[string]string{
		"FIRSTLINE_RUNNER_URL": url, "FIRSTLINE_RUNNER_TOKEN": created.Secret, "FIRSTLINE_RUNNER_DATA": dir, "FIRSTLINE_RUNNER_CONFIG": path,
		// Never this machine's own Docker: these tests restart and stop containers.
		"FIRSTLINE_RUNNER_DOCKER_SOCKET": w.docker.socket, "FIRSTLINE_RUNNER_HOST_ROOT": dir, "FIRSTLINE_RUNNER_ALLOW_HTTP": "true",
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = runner.Main(ctx, nil, func(k string) (string, bool) { v, ok := env[k]; return v, ok }, slog.New(slog.NewTextHandler(&w.logs, nil)))
	}()
	stop = sync.OnceFunc(func() { cancel(); <-done })
	w.t.Cleanup(stop)
	w.eventually("the runner connects", func() bool {
		var list []domain.Runner
		w.call("GET", "/runners", nil, &list)
		for _, r := range list {
			if r.Name == name && r.Online && len(r.Tools) > 0 {
				return true
			}
		}
		return false
	})
	return stop
}

// call makes a console request as Ada and fails the test on an error.
func (w *world) call(method, path string, body, out any) {
	w.t.Helper()
	status, data := w.try(method, path, body)
	if status >= 300 {
		w.t.Fatalf("%s %s: %d %s", method, path, status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			w.t.Fatalf("%s %s: %v in %s", method, path, err, data)
		}
	}
}

func (w *world) try(method, path string, body any) (int, []byte) {
	w.t.Helper()
	var payload io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			w.t.Fatal(err)
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, w.url+"/api/v1"+path, payload)
	if err != nil {
		w.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", w.url)
	if method == "PUT" && (path == "/policy/rules" || path == "/requests") {
		req.Header.Set("If-Match", "*")
	}
	resp, err := w.client.Do(req)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	return resp.StatusCode, data
}

// get fetches a public page the way a visitor would.
func (w *world) get(path string) (int, string) {
	w.t.Helper()
	resp, err := http.Get(w.url + path)
	if err != nil {
		w.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func (w *world) eventually(what string, ok func() bool) {
	w.t.Helper()
	deadline := time.Now().Add(time.Minute) // a whole story takes 8 seconds here, and over 20 on a small busy machine
	if strings.Contains(what, "second attempt") {
		deadline = deadline.Add(25 * time.Second) // the real delay before an engine is tried again is 30 seconds
	}
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	w.dump()
	w.t.Fatalf("waited too long until %s", what)
}

// never checks that something stays untrue for a while.
func (w *world) never(what string, d time.Duration, happened func() bool) {
	w.t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if happened() {
			w.dump()
			w.t.Fatalf("this must not happen: %s", what)
		}
	}
}

func (w *world) dump() {
	for _, i := range w.incidents("") {
		w.t.Logf("incident #%d %q %s %s public=%v", i.Number, i.Title, i.Status, i.Severity, i.Public)
		var timeline []domain.TimelineEntry
		w.call("GET", "/incidents/"+i.ID+"/timeline", nil, &timeline)
		for _, e := range timeline {
			w.t.Logf("    %s %-10s %-7s %s %s", e.CreatedAt.Format("15:04:05.000"), e.Kind, e.Actor.Kind, e.Title, strings.ReplaceAll(e.Body, "\n", " "))
		}
	}
	w.t.Logf("agent trace:\n%s", w.trace())
}

func (w *world) incidents(status string) []domain.Incident {
	w.t.Helper()
	var list []domain.Incident
	w.call("GET", "/incidents?"+url.Values{"status": {status}}.Encode(), nil, &list)
	if status == "" {
		w.call("GET", "/incidents", nil, &list)
	}
	return list
}

type room struct {
	Messages  []domain.Message
	ToolCalls []domain.ToolCall
	Questions []domain.Question
	Runs      []domain.Run
	Pages     []domain.Page
}

func (w *world) room(incidentID string) (r room) {
	w.t.Helper()
	w.call("GET", "/incidents/"+incidentID+"/room", nil, &r)
	return r
}

func (w *world) component(slug, name string, public bool, dependsOn ...string) domain.Component {
	w.t.Helper()
	var c domain.Component
	w.call("POST", "/components", map[string]any{"slug": slug, "name": name, "public": public, "dependsOn": append([]string{}, dependsOn...)}, &c)
	return c
}

// webhook connects a generic source whose checks map to components by name.
func (w *world) webhook(rules ...map[string]any) (send func(key, status string)) {
	w.t.Helper()
	var created struct{ URL string }
	w.call("POST", "/sources", map[string]any{"kind": "webhook", "name": "monitoring"}, &created)
	w.call("PUT", "/check-rules", rules, nil)
	return func(key, status string) {
		w.t.Helper()
		body, _ := json.Marshal(map[string]any{"key": key, "name": key, "status": status, "summary": key + " is " + status, "time": time.Now().UTC().Format(time.RFC3339Nano)})
		target, _ := url.Parse(created.URL)
		resp, err := http.Post(w.url+target.Path, "application/json", bytes.NewReader(body))
		if err != nil {
			w.t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			data, _ := io.ReadAll(resp.Body)
			w.t.Fatalf("ingest: %s %s", resp.Status, data)
		}
	}
}

// givePhone lets Ada be paged through the fake ntfy server.
func (w *world) givePhone() {
	w.t.Helper()
	var me struct{ User domain.User }
	w.call("GET", "/me", nil, &me)
	w.call("POST", "/users/"+me.User.ID+"/channels", map[string]any{"kind": "ntfy", "name": "Phone", "config": map[string]any{"server": w.phone.url, "topic": "ada"}}, nil)
}

// phone is an ntfy server that remembers what it was sent.
type phone struct {
	url string
	mu  sync.Mutex
	got []string
}

func newPhone(t *testing.T) *phone {
	p := &phone{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		defer p.mu.Unlock()
		p.got = append(p.got, fmt.Sprintf("%v\n%s", r.Header, body))
		io.WriteString(w, `{"id":"m1"}`)
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

func (p *phone) messages() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.got...)
}

// docker is a Docker engine whose containers are made up.
type docker struct {
	repair        string
	authenticated bool
	repaired      bool
	verified      bool
	socket        string
	mu            sync.Mutex
	calls         []string
	boxes         map[string]*box
}

// box is one made-up container.
type box struct {
	labels          map[string]string
	id, state, logs string
	networks        map[string]any
	exitCode        int
	restarts        int
	startedAt       time.Time
	// onRestart runs after the container is restarted or started.
	onRestart func()
}

const appLogs = "panic: too many open files; DB_PASSWORD=hunter2hunter2 was used\n"

func newDocker(t *testing.T) *docker {
	// Socket paths are limited to about 100 characters, so not t.TempDir.
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	d := &docker{socket: filepath.Join(dir, "d.sock"), boxes: map[string]*box{"app": {id: "c0ffee00c0ffee00", state: "running", logs: appLogs, restarts: 4, startedAt: time.Now().Add(-2 * time.Hour)}}}
	listener, err := net.Listen("unix", d.socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(d.serve)}
	go srv.Serve(listener)
	t.Cleanup(func() { srv.Close() })
	return d
}

func (d *docker) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/v1.") {
		path = path[strings.Index(path[1:], "/")+1:]
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, r.Method+" "+path)
	w.Header().Set("Content-Type", "application/json")
	switch path {
	case "/exec/" + strings.Repeat("e", 64) + "/start":
		if d.repair == "" {
			w.WriteHeader(404)
			return
		}
		d.repaired = true
		d.boxes["app"].logs = "INFO index healthy, requests accepted\n"
		const output = "42\nIndex rebuilt\n"
		binary.Write(w, binary.BigEndian, []uint32{1 << 24, uint32(len(output))})
		io.WriteString(w, output)
		return
	case "/exec/" + strings.Repeat("e", 64) + "/json":
		io.WriteString(w, `{"Running":false,"ExitCode":0}`)
		return
	case "/_ping":
		w.Header().Set("Api-Version", "1.47")
		io.WriteString(w, "OK")
		return
	case "/version":
		io.WriteString(w, `{"ApiVersion":"1.47","MinAPIVersion":"1.24","Version":"28.0.0"}`)
		return
	case "/networks/edge":
		json.NewEncoder(w).Encode(map[string]string{"Name": "edge", "Id": strings.Repeat("d", 64)})
		return
	case "/networks/" + strings.Repeat("d", 64) + "/connect":
		var body struct{ Container string }
		app := d.boxes["app"]
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Container != app.id || app.networks == nil || r.Method != "POST" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		app.networks["edge"] = map[string]any{}
		app.logs = "ERROR edge is reachable but the connection pool is disabled until startup\n"
		w.WriteHeader(http.StatusOK)
		return
	case "/containers/json":
		list := []any{}
		for name, b := range d.boxes {
			list = append(list, map[string]any{"Id": b.id, "Names": []string{"/" + name}, "Image": "example/" + name + ":1", "State": b.state, "Status": b.status(), "Labels": b.labels, "Created": 1})
		}
		json.NewEncoder(w).Encode(list)
		return
	}
	name, action, _ := strings.Cut(strings.TrimPrefix(path, "/containers/"), "/")
	b, full := d.boxes[name], name
	for n, candidate := range d.boxes {
		if candidate.id == name {
			b, full = candidate, n
		}
	}
	if b == nil {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"message":"No such container"}`)
		return
	}
	switch action {
	case "exec":
		var body struct{ Cmd, Env []string }
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Cmd) != 5 || strings.TrimSpace(body.Cmd[4]) != d.repair || d.authenticated && (len(body.Env) != 1 || body.Env[0] != "TOKEN="+queueKey) {
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"Id": strings.Repeat("e", 64)})
	case "json":
		started := ""
		if !b.startedAt.IsZero() {
			started = b.startedAt.UTC().Format(time.RFC3339Nano)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"Image": "sha256:" + strings.Repeat("b", 64), "Id": b.id, "Name": "/" + full, "RestartCount": b.restarts,
			"State":      map[string]any{"Status": b.state, "Running": b.state == "running", "Restarting": b.state == "restarting", "ExitCode": b.exitCode, "StartedAt": started},
			"Config":     map[string]any{"Image": "example/" + full + ":1", "Env": []string{"DB_PASSWORD=hunter2hunter2", "PORT=80"}, "Labels": b.labels, "Tty": false},
			"HostConfig": map[string]any{"RestartPolicy": map[string]string{"Name": "always"}}, "Mounts": []any{}, "NetworkSettings": map[string]any{"Networks": b.networks},
		})
	case "logs":
		if d.repaired && full == "app" {
			d.verified = true
		}
		for line := range strings.Lines(b.logs) {
			binary.Write(w, binary.BigEndian, []uint32{1 << 24, uint32(len(line))})
			io.WriteString(w, line)
		}
	case "restart", "start":
		b.restarts++
		b.startedAt = time.Now()
		if b.onRestart != nil {
			go b.onRestart()
		}
		w.WriteHeader(http.StatusNoContent)
	case "stop":
		b.state = "exited"
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"message":"page not found"}`)
	}
}

func (b *box) status() string {
	switch b.state {
	case "running":
		if up := time.Since(b.startedAt); up < 2*time.Hour {
			return "Up " + up.Round(time.Second).String()
		}
		return "Up 2 hours"
	case "restarting":
		return fmt.Sprintf("Restarting (%d) 5 seconds ago", b.exitCode)
	default:
		return fmt.Sprintf("Exited (%d) 10 minutes ago", b.exitCode)
	}
}

func (d *docker) count(call string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, c := range d.calls {
		if strings.Contains(c, call) {
			n++
		}
	}
	return n
}

// testLog writes server logs to the test, and stops when the test has ended.
type testLog struct {
	captured strings.Builder
	t        *testing.T
	mu       sync.Mutex
	over     bool
}

func (l *testLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.over {
		l.captured.Write(p)
		l.t.Log(strings.TrimRight(string(p), "\n"))
	}
	return len(p), nil
}
