package runner

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func commandCall(t *testing.T, h host, name string, args map[string]any) (context.Context, runnerproto.Call) {
	t.Helper()
	c, err := loadConfig(h.configFile)
	if err != nil {
		t.Fatal(err)
	}
	if name == "run_command" {
		args["uid"] = strconv.Itoa(os.Geteuid())
	}
	b, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return context.WithValue(t.Context(), commandSession{}, "nonce"), runnerproto.Call{Tool: name, Args: b, Class: runnerproto.Builtins[name].Class, Reason: "restore service", Revision: id.Hash("nonce" + c.revision)}
}

func TestHostCommand(t *testing.T) {
	t.Setenv("SHOULD_BE_ABSENT", "private")
	h := testHost(t, "commands: {host: true}")
	ctx, call := commandCall(t, h, "run_command", map[string]any{"command": "echo start; echo \"$SHOULD_BE_ABSENT\"; echo end >&2; exit 7", "expected": "output", "seconds": 2})
	r := h.execute(ctx, call, time.Now())
	if !r.IsError || !strings.Contains(r.Output, "Exit code 7") || !strings.Contains(r.Output, "start\n\nend") {
		t.Fatal(r)
	}
	if !h.execute(t.Context(), call, time.Now()).IsError {
		t.Fatal("old session")
	}
	put(t, h.configFile, "commands: {host: true}\n# edited")
	if _, err := h.run(ctx, call, time.Now()); err == nil || !strings.Contains(err.Error(), "session") {
		t.Fatal(err)
	}
	put(t, h.configFile, "tools: {enable: ['*']}")
	if h.available(config{}, "run_command") {
		t.Fatal("enabled by default")
	}
	if _, err := h.run(ctx, call, time.Now()); err == nil || !strings.Contains(err.Error(), "settings don't allow it") {
		t.Fatal(err)
	}
}

func TestCommandNetwork(t *testing.T) {
	cid, nid := strings.Repeat("a", 64), strings.Repeat("b", 64)
	image := "sha256:" + strings.Repeat("c", 64)
	const settings = "containers: [app]\ncommands: {containers: [app], docker: true, networks: [edge]}"
	h := engineHost(t, settings, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/app/json":
			fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Name":"/app","Config":{}}`, cid, image)
		case "/networks/edge":
			fmt.Fprintf(w, `{"Id":%q,"Name":"edge"}`, nid)
		case "/networks/" + nid + "/connect":
			b, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || string(b) != `{"Container":"`+cid+`"}` {
				t.Error(string(b))
			}
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	})
	args := map[string]any{"container": "app", "containerId": cid, "image": image, "network": "edge", "expected": "connected"}
	run := func() error {
		ctx, call := commandCall(t, h, "docker_network_connect", args)
		_, err := h.run(ctx, call, time.Now())
		return err
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	for key, bad := range map[string]string{"container": "../app", "containerId": nid, "image": "sha256:" + nid, "network": "other"} {
		old := args[key]
		args[key] = bad
		if run() == nil {
			t.Fatal(key)
		}
		args[key] = old
	}
	put(t, h.configFile, settings+"\nread_only: {containers: [app]}")
	if run() == nil {
		t.Fatal("read only")
	}
}

// Docker gives a connection only the container's own name. Compose adds the service's, and the
// neighbours use that one.
func TestANetworkConnectionHasItsComposeNames(t *testing.T) {
	cid, nid, image := strings.Repeat("a", 64), strings.Repeat("b", 64), "sha256:"+strings.Repeat("c", 64)
	compose := func(oneoff string) map[string]string {
		return map[string]string{"com.docker.compose.project": "shop", "com.docker.compose.service": "web", "com.docker.compose.oneoff": oneoff}
	}
	const forgotten = ". If its Compose file gives it another name or a fixed address there, that's missing until the container is created again"
	const moved = " there, which isn't set now. What relies on that may still fail until the container is created again"
	for name, tc := range map[string]struct {
		network string
		labels  map[string]string
		before  string // what Docker still knows of the connection
		names   string // the names in the request, or nothing for a request without them
		want    string
	}{
		"compose":          {"edge", compose("False"), `null`, `["shop-web-1","web"]`, ", where others find it as shop-web-1 or web" + forgotten},
		"compose run":      {"edge", compose("True"), `null`, `["shop-web-1"]`, ", where others find it as shop-web-1" + forgotten},
		"default bridge":   {"bridge", compose("False"), `null`, ``, ""},
		"by hand":          {"edge", nil, `null`, ``, ""},
		"known names":      {"edge", compose("False"), `{"Aliases":["shop-web-1","web","www"],"IPAMConfig":null}`, `["shop-web-1","web","www"]`, ", where others find it as shop-web-1 or web or www"},
		"known address":    {"edge", compose("False"), `{"Aliases":null,"IPAMConfig":{"IPv4Address":"192.0.2.10","IPv6Address":"2001:db8::d"}}`, `["shop-web-1","web"]`, ", where others find it as shop-web-1 or web. It had asked for the fixed address 192.0.2.10 and 2001:db8::d" + moved},
		"by hand, address": {"edge", nil, `{"Aliases":["www"],"IPAMConfig":{"IPv4Address":"192.0.2.10"}}`, ``, ". It had asked for the fixed address 192.0.2.10" + moved},
	} {
		t.Run(name, func(t *testing.T) {
			sent := ""
			settings := "commands: {containers: [shop-web-1], docker: true, networks: [" + tc.network + "]}"
			h := engineHost(t, settings, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/containers/shop-web-1/json":
					labels, _ := json.Marshal(tc.labels)
					networks := "{}"
					if tc.before != "null" {
						networks = fmt.Sprintf(`{%q:%s}`, tc.network, tc.before)
					}
					fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Name":"/shop-web-1","Config":{"Labels":%s},"NetworkSettings":{"Networks":%s}}`, cid, image, labels, networks)
				case "/networks/" + tc.network:
					fmt.Fprintf(w, `{"Id":%q,"Name":%q}`, nid, tc.network)
				case "/networks/" + nid + "/connect":
					b, _ := io.ReadAll(r.Body)
					sent = string(b)
				default:
					t.Error("unexpected request", r.URL.Path)
				}
			})
			ctx, call := commandCall(t, h, "docker_network_connect", map[string]any{"container": "shop-web-1", "containerId": cid, "image": image, "network": tc.network, "expected": "connected"})
			got, err := h.run(ctx, call, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			want := `{"Container":"` + cid + `"`
			if tc.names != "" {
				want += `,"EndpointConfig":{"Aliases":` + tc.names + `}`
			}
			if sent != want+"}" {
				t.Errorf("sent %s", sent)
			}
			if got != "Connected shop-web-1 to "+tc.network+tc.want {
				t.Errorf("said %q", got)
			}
		})
	}
}

// Set FIRSTLINE_TEST_COMPOSE to a name for the disposable project that this starts and removes.
func TestAComposeServiceIsFoundAfterReconnecting(t *testing.T) {
	project := os.Getenv("FIRSTLINE_TEST_COMPOSE")
	if project == "" {
		t.Skip("needs Docker Compose and a name for a disposable project")
	}
	const file = `services:
  web: &app
    image: alpine:3
    command: sleep 600
    init: true
    mem_limit: 64m
    networks: [edge, back]
  neighbour:
    <<: *app
    networks: [edge]
networks:
  edge:
  back:
`
	dir := t.TempDir()
	put(t, filepath.Join(dir, "compose.yaml"), file)
	docker := func(args ...string) (string, error) {
		out, err := exec.CommandContext(context.WithoutCancel(t.Context()), "docker", args...).CombinedOutput()
		return string(out), err
	}
	compose := func(args ...string) {
		t.Helper()
		if out, err := docker(append([]string{"compose", "--project-name", project, "--project-directory", dir}, args...)...); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	t.Cleanup(func() { compose("down", "--timeout", "1") })
	compose("up", "--detach")
	web, neighbour, network := project+"-web-1", project+"-neighbour-1", project+"_edge"
	found := func(name string) bool {
		_, err := docker("exec", neighbour, "ping", "-c1", "-W5", name)
		return err == nil
	}
	if !found("web") {
		t.Fatal("the neighbour never found it")
	}
	if out, err := docker("network", "disconnect", network, web); err != nil || found("web") {
		t.Fatalf("still connected: %v %s", err, out)
	}

	h := testHost(t, "containers: ["+web+"]\ncommands: {containers: ["+web+"], docker: true, networks: ["+network+"]}")
	h.socket = "/var/run/docker.sock"
	data, err := h.engineJSON(t.Context(), "/containers/"+web+"/json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ ID, Image string }
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	ctx, call := commandCall(t, h, "docker_network_connect", map[string]any{"container": web, "containerId": v.ID, "image": v.Image, "network": network, "expected": "connected"})
	said, err := h.run(ctx, call, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	t.Log(said)
	for _, name := range []string{"web", web} {
		if !found(name) {
			t.Errorf("the neighbour doesn't find it as %s", name)
		}
	}
}

func TestCommandRealDocker(t *testing.T) {
	name := os.Getenv("FIRSTLINE_TEST_COMMAND_CONTAINER")
	if name == "" {
		t.Skip("needs a disposable container and network")
	}
	h := testHost(t, "containers: ["+name+"]\ncommands: {containers: ["+name+"], docker: true, networks: ["+name+"]}")
	h.socket = "/var/run/docker.sock"
	data, err := h.engineJSON(t.Context(), "/containers/"+name+"/json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ ID, Image string }
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	ctx, call := commandCall(t, h, "docker_network_connect", map[string]any{"container": name, "containerId": v.ID, "image": v.Image, "network": name, "expected": "connected"})
	if _, err := h.run(ctx, call, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestCommandLimits(t *testing.T) {
	h := testHost(t, "commands: {host: true}")
	for _, tc := range []struct {
		script  string
		seconds int
		fail    bool
	}{
		{"trap '' TERM; sleep 60 & wait", 1, true},
		{"head -c 10485760 /dev/zero | tr '\\000' x", 30, false},
		{"echo before\x00echo after", 1, true},
	} {
		ctx, call := commandCall(t, h, "run_command", map[string]any{"command": tc.script, "expected": "output", "seconds": tc.seconds})
		start := time.Now()
		r := h.execute(ctx, call, start)
		// Masking a long output is slow under the race detector, so only the stuck command is timed.
		if r.IsError != tc.fail || tc.fail && time.Since(start) > 10*time.Second || len(r.Output) > runnerproto.MaxOutput || !tc.fail && !r.Truncated {
			t.Fatalf("%s: error %v, %d bytes, truncated %v, took %v", tc.script, r.IsError, len(r.Output), r.Truncated, time.Since(start))
		}
	}
}

func TestCommandNegotiationAndReplay(t *testing.T) {
	e := enrolledClient(t)
	put(t, e.host.configFile, "commands: {host: true}")
	caps, err := e.host.capabilities(false)
	if err != nil {
		t.Fatal(err)
	}
	old, without := commandOffer(t.Context(), caps, false)
	if without.CommandUID != "" || without.CommandRevision != "" || slices.Contains(without.Tools, "run_command") {
		t.Fatal("advertised to old server")
	}
	ctx, offer := commandOffer(t.Context(), caps, true)
	if !slices.Contains(offer.Tools, "run_command") || offer.CommandUID == "" {
		t.Fatal("not advertised")
	}
	_, call := commandCall(t, e.host, "run_command", map[string]any{"command": "echo ran >> '" + e.ran + "'", "expected": "one line", "seconds": 2})
	call.Revision, call.ID, call.Deadline = offer.CommandRevision, "one", e.clk.Now().Add(time.Minute)
	call.Sign(e.core, e.state.ID)
	if _, err := e.host.run(old, call, e.clk.Now()); err == nil {
		t.Fatal("old server ran command")
	}
	forged := call
	forged.Reason = "changed"
	e.start(ctx, forged, nil)
	e.start(ctx, call, nil)
	e.start(ctx, call, nil)
	e.workers.Wait()
	if e.runs() != 1 {
		t.Fatalf("ran %d times", e.runs())
	}
	next, _ := commandOffer(t.Context(), caps, true)
	if _, err := e.host.run(next, call, e.clk.Now()); err == nil {
		t.Fatal("reused old session")
	}
}

func TestRealContainerScript(t *testing.T) {
	name := os.Getenv("FIRSTLINE_TEST_COMMAND_CONTAINER")
	if name == "" {
		t.Skip("needs a disposable Alpine container")
	}
	h := testHost(t, "commands: {containers: ["+name+"]}")
	h.socket = "/var/run/docker.sock"
	data, err := h.engineJSON(t.Context(), "/containers/"+name+"/json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ ID, Image string }
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	run := func(script string) runnerproto.Result {
		ctx, call := commandCall(t, h, "run_command", map[string]any{"container": name, "image": v.Image, "containerId": v.ID, "user": "root", "command": script, "expected": "done", "seconds": 2})
		return h.execute(ctx, call, time.Now())
	}
	r := run("echo done; echo error >&2; exit 7")
	if !r.IsError || !strings.Contains(r.Output, "Exit code 7") || !strings.Contains(r.Output, "done") || !strings.Contains(r.Output, "error") {
		t.Fatal(r)
	}
	r = run("trap '' TERM; sleep 83 & echo $!; wait")
	if !r.IsError || !strings.Contains(r.Output, "Killed the command") {
		t.Fatal(r)
	}
	_, child, _ := strings.Cut(r.Output, "\n")
	child = strings.TrimSpace(child)
	if _, err := strconv.Atoi(child); err != nil {
		t.Fatal(r)
	}
	r = run("test ! -e /proc/" + child + "/stat || grep -q ') Z ' /proc/" + child + "/stat")
	if r.IsError {
		t.Fatal(r)
	}
}

type panicContext struct{ context.Context }

func (p panicContext) Value(key any) any {
	if key == (commandSession{}) {
		panic(commandMarker)
	}
	return p.Context.Value(key)
}

const commandMarker = "marker-7hD/+3pencil"

func TestSecretCommandState(t *testing.T) {
	for name, script := range map[string]string{
		"stdout":  `printf %s "$TOKEN"`,
		"stderr":  `printf %s "$TOKEN" >&2`,
		"split":   `printf %s "${TOKEN%pencil}"; sleep .02; printf %s "${TOKEN#*3}" >&2`,
		"shell":   `"$TOKEN"`,
		"base64":  `printf %s "$TOKEN" | base64`,
		"escaped": `printf %s "$TOKEN" | sed 's|/|%2F|g;s|+|%2B|g'`,
		"json":    `printf %s "$TOKEN" | sed 's|/|\\/|g'`,
		"limit":   `head -c 131065 /dev/zero | tr '\000' x; printf %s "$TOKEN"`,
		"panic":   "true",
	} {
		t.Run(name, func(t *testing.T) {
			e := enrolledClient(t)
			put(t, e.host.configFile, "commands: {host: true}")
			ctx, call := commandCall(t, e.host, "run_command", map[string]any{"command": script, "expected": "safe", "seconds": 3, "secrets": "TOKEN=metrics-key"})
			call.Values = map[string]string{"TOKEN": commandMarker}
			call.ID = name
			call.Deadline = e.clk.Now().Add(time.Minute)
			call.Sign(e.core, e.state.ID)
			ctx = context.WithValue(ctx, secureSession{}, true)
			if name == "panic" {
				ctx = panicContext{ctx}
			}
			e.start(ctx, call, nil)
			e.workers.Wait()
			result := e.state.Pending[name]
			want := "[redacted]"
			if name == "limit" {
				want = "withheld"
			}
			if name == "panic" {
				want = "unknown"
			}
			state, err := os.ReadFile(e.state.dir.Name() + "/runner.json")
			if err != nil || !strings.Contains(result.Output, want) || strings.Contains(result.Output+string(state)+e.log.String(), "marker-7") {
				t.Fatal("missing mask or private data escaped")
			}
		})
	}
}

func TestSecretRefusals(t *testing.T) {
	h := testHost(t, "commands: {host: true}")
	for _, env := range []string{"PATH", "IFS", "BASH_ENV", "LD_PRELOAD", "DYLD_LIBRARY_PATH", "HOME", "NODE_OPTIONS", "TOKEN", "invalid", "ENV", "SHELLOPTS"} {
		ctx, call := commandCall(t, h, "run_command", map[string]any{"command": "echo ran", "expected": "safe", "seconds": 2, "secrets": env + "=metrics-key"})
		call.Values = map[string]string{env: commandMarker}
		if !h.execute(ctx, call, time.Now()).IsError {
			t.Fatal("accepted without transport negotiation")
		}
		ctx = context.WithValue(ctx, secureSession{}, true)
		if env == "TOKEN" {
			call.Values = nil
		}
		if !h.execute(ctx, call, time.Now()).IsError {
			t.Fatal(env)
		}
	}
}

func TestRealExecPrivacy(t *testing.T) {
	name := os.Getenv("FIRSTLINE_TEST_COMMAND_CONTAINER")
	if name == "" {
		t.Skip("needs a disposable Alpine container")
	}
	h := host{socket: "/var/run/docker.sock"}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	since := time.Now().Unix() - 1
	id, err := h.createExec(ctx, "/containers/"+name+"/", []string{"/bin/sh", "-c", `test -n "$TOKEN"`}, map[string]string{"TOKEN": commandMarker})
	if err != nil {
		t.Fatal(err)
	}
	body, err := h.startExec(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, body)
	body.Close()
	data, err := h.engineJSON(ctx, "/exec/"+id+"/json")
	if err != nil || strings.Contains(string(data), commandMarker) {
		t.Fatal("exec inspect unavailable or exposed environment")
	}
	if code, done := h.execExit(ctx, id); !done || code != 0 {
		t.Fatal("environment variable missing")
	}
	events, err := h.engine(ctx, http.MethodGet, fmt.Sprintf("/events?since=%d&until=%d&filters=%%7B%%22container%%22%%3A%%5B%%22%s%%22%%5D%%7D", since, time.Now().Unix()+1, name))
	if err != nil {
		t.Fatal(err)
	}
	defer events.Body.Close()
	b, err := io.ReadAll(events.Body)
	if err != nil || !strings.Contains(string(b), id) || strings.Contains(string(b), commandMarker) {
		t.Fatal("events missing or exposed environment")
	}
}

func TestContainerPolicyAndOutput(t *testing.T) {
	id, image, execID := strings.Repeat("a", 64), "sha256:"+strings.Repeat("c", 64), strings.Repeat("b", 64)
	var creates atomic.Int32
	var noShell atomic.Bool
	h := engineHost(t, "commands: {containers: ['app-*']}", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/app-web/json":
			fmt.Fprintf(w, `{"Name":"/app-web","Id":%q,"Image":%q,"Config":{"User":"worker"}}`, id, image)
		case "/containers/" + id + "/exec":
			var b struct {
				Cmd, Env                     []string
				Privileged, Tty, AttachStdin bool
				User, WorkingDir             string
			}
			if json.NewDecoder(r.Body).Decode(&b) != nil || b.Privileged || b.Tty || b.AttachStdin || b.User != "" || b.WorkingDir != "" || !slices.Equal(b.Cmd, []string{"/bin/sh", "-c", `echo $$; exec /bin/sh -c "$1"`, "sh", "check"}) || !slices.Equal(b.Env, []string{"TOKEN=" + commandMarker}) {
				t.Error("unexpected exec options")
			}
			creates.Add(1)
			fmt.Fprintf(w, `{"Id":%q}`, execID)
		case "/exec/" + execID + "/start":
			frame := func(stream uint32, s string) {
				binary.Write(w, binary.BigEndian, []uint32{stream << 24, uint32(len(s))})
				io.WriteString(w, s)
			}
			if noShell.Load() {
				frame(1, `exec: "/bin/sh": stat /bin/sh: no such file or directory`)
				return
			}
			frame(1, "4")
			frame(1, "2\n"+commandMarker[:7])
			frame(2, commandMarker[7:]+"\x00\xff")
		case "/exec/" + execID + "/json":
			fmt.Fprint(w, `{"Running":false,"ExitCode":0}`)
		default:
			t.Error("unexpected request", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	args := map[string]any{"container": "app-web", "containerId": id, "image": image, "user": "worker", "command": "check", "expected": "ok", "seconds": 2, "secrets": "TOKEN=key"}
	run := func() runnerproto.Result {
		ctx, call := commandCall(t, h, "run_command", args)
		call.Values = map[string]string{"TOKEN": commandMarker}
		return h.execute(context.WithValue(ctx, secureSession{}, true), call, time.Now())
	}
	for k, v := range map[string]string{"containerId": execID, "image": "sha256:" + id, "user": "root", "container": "app-\n\u202eweb", "command": "echo\x00bad"} {
		old := args[k]
		args[k] = v
		if !run().IsError {
			t.Fatal(k)
		}
		args[k] = old
	}
	if creates.Load() != 0 {
		t.Fatal("ran a changed command")
	}
	r := run()
	if r.IsError || !strings.HasSuffix(r.Output, "[redacted]��") || strings.Contains(r.Output, "42\n") {
		t.Fatal("unmasked or damaged output")
	}
	// The runner stops what a script left behind on the host, and doesn't in a container.
	if !strings.Contains(r.Output, "\n"+leftNotice+"\n") || strings.Contains(r.Output, groupNotice) {
		t.Error(r.Output)
	}
	noShell.Store(true)
	if r = run(); !r.IsError || r.Output != runnerproto.NoShell {
		t.Fatal(r)
	}
	for _, cfg := range []string{"commands: {containers: ['app-*']}\nread_only: {containers: [app-web]}", "containers: ['app-*']\ncommands: {host: true}"} {
		put(t, h.configFile, cfg)
		if !run().IsError || creates.Load() != 2 {
			t.Fatal("policy bypassed")
		}
	}
}

// A busy Docker takes its time over each step of a stop. The answer still has to say what became
// of the script, and come as soon as that's known.
func TestStopOnABusyServer(t *testing.T) {
	id, image, script, kill := strings.Repeat("a", 64), "sha256:"+strings.Repeat("c", 64), strings.Repeat("b", 64), strings.Repeat("d", 64)
	const slow = 600 * time.Millisecond
	started := make(chan struct{})
	var killed atomic.Bool
	h := engineHost(t, "commands: {containers: [web]}", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/web/json":
			fmt.Fprintf(w, `{"Name":"/web","Id":%q,"Image":%q,"Config":{"User":"worker"}}`, id, image)
		case "/containers/" + id + "/exec":
			var b struct{ Cmd []string }
			if json.NewDecoder(r.Body).Decode(&b) != nil || !strings.HasPrefix(b.Cmd[2], "kill ") {
				fmt.Fprintf(w, `{"Id":%q}`, script)
				return
			}
			if !slices.Equal(b.Cmd, []string{"/bin/sh", "-c", `kill -KILL "-$1"`, "sh", "42"}) {
				t.Error("killed something else", b.Cmd)
			}
			time.Sleep(slow)
			fmt.Fprintf(w, `{"Id":%q}`, kill)
		case "/exec/" + script + "/start":
			_ = binary.Write(w, binary.BigEndian, []uint32{1 << 24, 3})
			_, _ = io.WriteString(w, "42\n")
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
		case "/exec/" + kill + "/start":
			time.Sleep(slow)
			killed.Store(true)
		case "/exec/" + script + "/json":
			time.Sleep(slow)
			fmt.Fprintf(w, `{"Running":%t,"ExitCode":137}`, !killed.Load())
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	})
	e := enrolledClient(t)
	e.host = h
	ctx, call := commandCall(t, h, "run_command", map[string]any{"container": "web", "containerId": id, "image": image, "user": "worker", "command": "sleep 60", "expected": "done", "seconds": 60})
	call.ID, call.Deadline = "busy", e.clk.Now().Add(time.Minute)
	call.Sign(e.core, e.state.ID)
	e.start(ctx, call, nil)
	<-started
	time.Sleep(slow) // until the runner has read the process ID
	stop, _ := e.commands.Load("busy")
	begin := time.Now()
	stop.(activeCommand).stop(errStopped)
	e.workers.Wait()
	if got := e.state.Pending["busy"]; !strings.HasPrefix(got.Output, "Killed the command, because Firstline stopped it.") {
		t.Fatal("lost track of a script that was killed: ", got.Output)
	}
	if took := time.Since(begin); took > stopLimit/2 {
		t.Fatal("waited longer than it had to:", took)
	}
	if runnerproto.Timeout("run_command") < 120*time.Second+stopLimit {
		t.Fatal("the longest script leaves no time to stop it")
	}
}

func TestRealNoShell(t *testing.T) {
	name := os.Getenv("FIRSTLINE_TEST_NO_SHELL")
	if name == "" {
		t.Skip("needs an image without /bin/sh")
	}
	h := host{socket: "/var/run/docker.sock"}
	_, err := h.execScript(t.Context(), "/containers/"+name+"/", runnerproto.Arguments{"command": "true", "seconds": 2}, nil)
	if err == nil || err.Error() != runnerproto.NoShell {
		t.Fatal(err)
	}
}

func TestServerWithoutSecretHeader(t *testing.T) {
	e := enrolledClient(t)
	put(t, e.host.configFile, "commands: {host: true}")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	got := make(chan *runnerproto.Capabilities, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Firstline-Commands", "1")
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer socket.CloseNow()
		if err = runnerproto.Write(ctx, socket, runnerproto.Message{Type: "challenge", Nonce: strings.Repeat("x", 32)}); err != nil {
			t.Error(err)
			return
		}
		auth, err := runnerproto.Read(ctx, socket)
		if err != nil {
			t.Error(err)
			return
		}
		got <- auth.Host
		_ = runnerproto.Write(ctx, socket, runnerproto.Message{Type: "rejected"})
	}))
	defer srv.Close()
	e.url = srv.URL
	_, _ = e.session(ctx)
	select {
	case host := <-got:
		if host == nil || host.CommandSecrets || !slices.Contains(host.Tools, "run_command") {
			t.Fatal("incompatible negotiation")
		}
	case <-ctx.Done():
		t.Fatal("no offer")
	}
}

func TestCommandChildren(t *testing.T) {
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("needs setsid")
	}
	h := testHost(t, "commands: {host: true}")
	for _, separate := range []bool{false, true} {
		script := "sleep 15 >/dev/null 2>&1 & echo $!; sleep .1"
		if separate {
			script = "setsid " + script
		}
		ctx, call := commandCall(t, h, "run_command", map[string]any{"command": script, "expected": "child PID", "seconds": 3})
		r := h.execute(ctx, call, time.Now())
		lines := strings.Split(strings.TrimSpace(r.Output), "\n")
		pid, err := strconv.Atoi(lines[len(lines)-1])
		if err != nil || pid <= 1 || r.IsError || !strings.Contains(r.Output, groupNotice) {
			t.Fatal(r)
		}
		if separate {
			defer syscall.Kill(pid, syscall.SIGKILL)
		}
		alive := func() bool {
			data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
			return err == nil && !strings.Contains(string(data), ") Z ")
		}
		for end := time.Now().Add(time.Second); !separate && alive() && time.Now().Before(end); {
			time.Sleep(10 * time.Millisecond)
		}
		if alive() != separate {
			t.Fatalf("child in separate session: %v", separate)
		}
	}
}
