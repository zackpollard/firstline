package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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
	if _, err := h.run(ctx, call, time.Now()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatal(err)
	}
}

func TestCommandNetwork(t *testing.T) {
	cid, nid := strings.Repeat("a", 64), strings.Repeat("b", 64)
	image := "sha256:" + strings.Repeat("c", 64)
	const settings = "containers: [app]\ncommands: {docker: true, networks: [edge]}"
	h := engineHost(t, settings, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/containers/app/json":
			fmt.Fprintf(w, `{"Id":%q,"Image":%q,"Name":"/app","Config":{"Labels":{"firstline.network-connect":"true"}}}`, cid, image)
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

func TestCommandRealDocker(t *testing.T) {
	name := os.Getenv("FIRSTLINE_TEST_COMMAND_CONTAINER")
	if name == "" {
		t.Skip("needs a disposable labelled container and network")
	}
	h := testHost(t, "containers: ["+name+"]\ncommands: {docker: true, networks: ["+name+"]}")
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
		script string
		fail   bool
	}{
		{"trap '' TERM; sleep 10 & wait", true},
		{"head -c 1048576 /dev/zero | tr '\\000' x", false},
		{"echo before\x00echo after", true},
	} {
		ctx, call := commandCall(t, h, "run_command", map[string]any{"command": tc.script, "expected": "output", "seconds": 1})
		start := time.Now()
		r := h.execute(ctx, call, start)
		if r.IsError != tc.fail || time.Since(start) > 4*time.Second || len(r.Output) > runnerproto.MaxOutput || !tc.fail && !r.Truncated {
			t.Fatalf("%s: error %v, %d bytes, truncated %v", tc.script, r.IsError, len(r.Output), r.Truncated)
		}
	}
}

func TestCommandNegotiationAndReplay(t *testing.T) {
	e := enrolledClient(t)
	put(t, e.host.configFile, "commands: {host: true}")
	caps, err := e.host.capabilities()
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
	e.start(ctx, forged)
	e.start(ctx, call)
	e.start(ctx, call)
	e.workers.Wait()
	if e.runs() != 1 {
		t.Fatalf("ran %d times", e.runs())
	}
	next, _ := commandOffer(t.Context(), caps, true)
	if _, err := e.host.run(next, call, e.clk.Now()); err == nil {
		t.Fatal("reused old session")
	}
}
