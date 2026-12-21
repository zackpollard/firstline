package runner

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/runnerproto"
)

// engineHost is a host whose Docker socket answers with handler.
func engineHost(t *testing.T, yaml string, handler http.HandlerFunc) host {
	t.Helper()
	h := testHost(t, yaml)
	dir, err := os.MkdirTemp("", "e") // t.TempDir is too long for a socket address
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h.socket = filepath.Join(dir, "docker.sock")
	listener, err := net.Listen("unix", h.socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Close() })
	return h
}

const webID = "4f5e6d"

// webEngine knows one container, "web", and leaves everything but its details to next.
func webEngine(tty bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/containers/web/json" {
			fmt.Fprintf(w, `{"Id":%q,"Name":"/web","Config":{"Tty":%t}}`, webID, tty)
			return
		}
		r.URL.Path = strings.Replace(r.URL.Path, "/containers/"+webID+"/", "/containers/web/", 1)
		next(w, r)
	}
}

func frame(stream byte, text string) string {
	header := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(header[4:], uint32(len(text)))
	return string(header) + text
}

// Docker resolves "cafe" to any container whose ID starts with cafe when nothing has
// that name, so an allowed name can point at a container nobody listed.
func TestDockerRefusesAContainerFoundByID(t *testing.T) {
	var touched atomic.Int32
	h := engineHost(t, "containers: [cafe]\ntools: {enable: ['docker_*']}", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/json") {
			fmt.Fprint(w, `{"Id":"cafe0123","Name":"/payments","Config":{"Image":"payments:1"}}`)
			return
		}
		touched.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	for _, tool := range []string{"docker_restart", "docker_stop", "docker_start", "docker_logs", "docker_stats", "docker_inspect"} {
		if out := execute(t, h, tool, `{"container":"cafe"}`, true); strings.Contains(out, "payments") {
			t.Errorf("%s described another container: %s", tool, out)
		}
	}
	if touched.Load() != 0 {
		t.Fatal("reached a container that isn't listed")
	}
}

func TestDockerStartOfARunningContainer(t *testing.T) {
	h := engineHost(t, "containers: [web]\ntools: {enable: [docker_start]}", webEngine(false, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotModified)
	}))
	if out := execute(t, h, "docker_start", `{"container":"web"}`, false); !strings.Contains(out, "already") {
		t.Fatal(out)
	}
}

func TestDockerErrorsSayWhy(t *testing.T) {
	h := engineHost(t, "containers: [web]\ntools: {enable: [docker_start]}", webEngine(false, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"message":"Bind for 0.0.0.0:80 failed: port is already allocated"}`)
	}))
	if out := execute(t, h, "docker_start", `{"container":"web"}`, true); !strings.Contains(out, "port is already allocated") {
		t.Fatal(out)
	}
}

// The Engine carries on with a restart after the runner stops waiting for it.
func TestDockerTimeoutIsNotAnUnreachableEngine(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	h := engineHost(t, "containers: [web]\ntools: {enable: [docker_restart]}", webEngine(false, func(http.ResponseWriter, *http.Request) { <-release }))
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	call := runnerproto.Call{ID: "one", Tool: "docker_restart", Class: "operate", Args: []byte(`{"container":"web"}`)}
	result := h.execute(ctx, call, time.Unix(1000, 0))
	if !result.IsError || strings.Contains(result.Output, "cannot reach") || !strings.Contains(result.Output, "may still") {
		t.Fatal(result)
	}
}

func TestDockerStatsCanShowCPU(t *testing.T) {
	h := engineHost(t, "containers: [web]", webEngine(false, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("stream") != "false" || q.Has("one-shot") { // one-shot leaves out the earlier sample that CPU use is measured from
			t.Error(q)
		}
		fmt.Fprint(w, `{}`)
	}))
	execute(t, h, "docker_stats", `{"container":"web"}`, false)
}

func TestDockerLogFormats(t *testing.T) {
	for _, tc := range []struct {
		name, body, args, want string
		tty, fail              bool
	}{
		{name: "a terminal that prints a frame header", tty: true, body: "\x01\x00\x00\x00\xff\xff\xff\xffhidden\nafter\n", want: "after\n"},
		{name: "frames", body: frame(1, "out\n") + frame(2, "err\n"), want: "out\nerr\n"},
		{name: "a stream that breaks off", body: frame(1, "kept\n") + frame(1, "lost")[:9], want: "kept\n", fail: true},
		{name: "a huge line before the match", body: frame(1, strings.Repeat("x", 3<<20)+"\n") + frame(1, "needle\n"), args: `,"grep":"needle"`, want: "needle\n"},
		{name: "a match that may be cut in two", body: frame(1, strings.Repeat("x", 1<<20-3)+"needle\n"), args: `,"grep":"needle"`, want: "searched in pieces"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := engineHost(t, "containers: [web]", webEngine(tc.tty, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tc.body) }))
			if out := execute(t, h, "docker_logs", `{"container":"web"`+tc.args+`}`, tc.fail); !strings.Contains(out, tc.want) {
				t.Fatalf("got %.200q", out)
			}
		})
	}
}

func TestDockerPointsToTheAllowedName(t *testing.T) {
	h := engineHost(t, "containers: [web]\ntools: {enable: [docker_restart]}", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/json":
			fmt.Fprint(w, `[{"Id":"cafe1234","Names":["/web"],"Image":"app"}]`)
		case "/containers/cafe/json", "/containers/web/json":
			fmt.Fprint(w, `{"Id":"cafe1234","Name":"/web"}`)
		default:
			t.Error(r.URL)
		}
	})
	if got := execute(t, h, "docker_restart", `{"container":"cafe"}`, true); !strings.Contains(got, "web") || !strings.Contains(got, "ID") {
		t.Fatal(got)
	}
	if got := execute(t, h, "docker_list", "{}", false); !strings.HasPrefix(got, "web\t") {
		t.Fatal(got)
	}
	if got := execute(t, h, "docker_inspect", `{"container":"web"}`, false); !strings.HasPrefix(got, `{"Name":"web"`) {
		t.Fatal(got)
	}
}

func TestDockerLostAnswer(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		uncertain bool
	}{
		{"disconnect", 0, true}, {"server error", 500, true}, {"refused", 403, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := engineHost(t, "containers: [web]\ntools: {enable: ['docker_*']}", webEngine(false, func(w http.ResponseWriter, _ *http.Request) {
				if tc.status == 0 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(tc.status)
			}))
			for _, tool := range []string{"docker_restart", "docker_stop", "docker_start", "docker_stats"} {
				out := execute(t, h, tool, `{"container":"web"}`, true)
				uncertain := tc.uncertain && tool != "docker_stats"
				if strings.Contains(out, "may have taken effect") != uncertain || strings.Contains(out, "docker_inspect") != uncertain {
					t.Errorf("%s: %s", tool, out)
				}
			}
		})
	}
}

func TestDockerConnectionRefused(t *testing.T) {
	dir, err := os.MkdirTemp("", "e")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := host{socket: filepath.Join(dir, "docker.sock")}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: h.socket})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.engine(t.Context(), http.MethodPost, "/containers/web/start"); err == nil || !strings.Contains(err.Error(), "didn't run") || strings.Contains(err.Error(), "may have") {
		t.Fatal(err)
	}
}

func TestDockerStopsAnswering(t *testing.T) {
	hang := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("stream") { // only the headers and the start of the answer arrive
			fmt.Fprint(w, "{")
			_ = http.NewResponseController(w).Flush()
		}
		<-r.Context().Done()
	}
	for _, tc := range []struct {
		name, tool string
		engine     http.HandlerFunc
		want       string
	}{
		{"while finding the container", "docker_restart", func(w http.ResponseWriter, r *http.Request) { r.URL.RawQuery = "stream"; hang(w, r) }, "didn't run"},
		{"before it starts to answer a look", "docker_inspect", hang, "took too long"},
		{"halfway through a look", "docker_stats", webEngine(false, hang), "took too long"},
		{"during a restart", "docker_restart", webEngine(false, hang), "may still take effect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := engineHost(t, "containers: [web]\ntools: {enable: ['docker_*']}", tc.engine)
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			call := runnerproto.Call{ID: "one", Tool: tc.tool, Class: runnerproto.Builtins[tc.tool].Class, Args: []byte(`{"container":"web"}`)}
			out := h.execute(ctx, call, time.Unix(1000, 0)).Output
			if !strings.Contains(out, tc.want) || strings.Contains(out, "context deadline") ||
				strings.Contains(out, "may still take effect") != (tc.want == "may still take effect") {
				t.Fatal(out)
			}
		})
	}
}

func TestReadOnlyDeployment(t *testing.T) {
	const labels = `{"cd.doco.deployment.target.sha":"abc123","org.opencontainers.image.revision":"def456","cd.doco.deployment.target.SHA":"never","proxy.auth":"never","org.opencontainers.image.version":"`
	h := engineHost(t, "containers: ['*']\nread_only: {containers: ['we*']}\ntools: {enable: ['docker_*']}", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("sent action")
		}
		fields := labels + strings.Repeat("x", 500) + `"}`
		if r.URL.Path == "/containers/json" {
			fmt.Fprintf(w, `[{"Names":["/web"],"Created":1000,"Labels":%s}]`, fields)
			return
		}
		fmt.Fprintf(w, `{"Id":"cafe123","Name":"/web","Created":"1970-01-01T00:16:40Z","Config":{"Labels":%s}}`, fields)
	})
	for tool, args := range map[string]string{"docker_list": "{}", "docker_inspect": `{"container":"web"}`} {
		out := execute(t, h, tool, args, false)
		for _, want := range []string{"1970", "abc123", "def456", "deployedRevision", "imageRevision", map[string]string{"docker_list": "read-only", "docker_inspect": "ReadOnly"}[tool]} {
			if !strings.Contains(out, want) {
				t.Error(out)
			}
		}
		if strings.Contains(out, "never") || strings.Contains(out, "proxy") || strings.Contains(out, strings.Repeat("x", 129)) {
			t.Fatal(out)
		}
	}
	for _, name := range []string{"web", "cafe", "old"} {
		for _, tool := range []string{"docker_start", "docker_stop", "docker_restart"} {
			if got := execute(t, h, tool, fmt.Sprintf(`{"container":%q}`, name), true); !strings.Contains(got, "read_only.containers") {
				t.Error(got)
			}
		}
	}
}

func TestDockerListFits(t *testing.T) {
	var labels []string
	for _, field := range deploymentLabels {
		labels = append(labels, fmt.Sprintf("%q:%q", field.key, strings.Repeat("a", 200)))
	}
	for name, tc := range map[string]struct {
		image  string
		count  int
		detail string // what still fits on every line
	}{
		"payments-production-worker": {"registry.example.com/payments/production/worker:2026.12.21-0123456789ab", 80, "deployedRevision="},
		"payments-worker":            {"registry.example.com/payments/production/worker@sha256:" + strings.Repeat("0123456789abcdef", 4), 400, "\t..."},
	} {
		t.Run(name, func(t *testing.T) {
			var list []string
			for i := range tc.count {
				list = append(list, fmt.Sprintf(`{"Names":["/%s-%d"],"Image":%q,"Status":"Up 3 hours (healthy)","Created":1000,"Labels":{%s}}`, name, i, tc.image, strings.Join(labels, ",")))
			}
			h := engineHost(t, "read_only: {containers: ['payments-*']}\ntools: {enable: [docker_restart]}", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "["+strings.Join(list, ",")+"]") })
			out := execute(t, h, "docker_list", "{}", false)
			lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
			if len(lines) != tc.count || len(out) > runnerproto.MaxOutput {
				t.Fatalf("%d lines in %d bytes", len(lines), len(out))
			}
			for i, line := range lines {
				if !strings.HasPrefix(line, fmt.Sprintf("%s-%d\t", name, i)) || !strings.Contains(line, "\tread-only\t") || !strings.Contains(line, tc.detail) {
					t.Fatal(line)
				}
			}
			if out := execute(t, h, "docker_restart", fmt.Sprintf(`{"container":"%s-1"}`, name), true); !strings.Contains(out, "read_only.containers") {
				t.Fatal(out)
			}
		})
	}
}

// A long list first loses the dots at the end of each line, then nothing else until the names
// themselves are too much.
func TestDockerListKeepsEveryNameThatFits(t *testing.T) {
	const other = len("\tread-only\n")
	for _, tc := range []struct {
		line, count int
		want        string
	}{
		{121, 390, "..."}, {121, 400, "Only the names fit"}, {121, 406, "Only the names fit"}, {121, 407, "output truncated"},
		{128, 384, ""}, // to the last byte
	} {
		t.Run(fmt.Sprint(tc.count, " of ", tc.line), func(t *testing.T) {
			var list []string
			for i := range tc.count {
				list = append(list, fmt.Sprintf(`{"Names":["/%0*d"],"Image":"registry.example.com/app:1","Status":"Up 3 hours","Created":1000}`, tc.line-other, i))
			}
			h := engineHost(t, "read_only: {containers: ['*']}", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "["+strings.Join(list, ",")+"]") })
			out := execute(t, h, "docker_list", "{}", false)
			fits := tc.count*tc.line <= runnerproto.MaxOutput
			if named := strings.Count(out, "\tread-only"); (named == tc.count) != fits || !strings.Contains(out, tc.want) {
				t.Errorf("%d names in %d bytes, ending in %q", named, len(out), out[len(out)-60:])
			}
		})
	}
}
