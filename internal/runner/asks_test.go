package runner

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// ask runs a call on a connection to a core that asks people. approved calls carry the proof.
func (h host) ask(t *testing.T, tool, args string, approved bool) runnerproto.Result {
	t.Helper()
	c, err := loadConfig(h.configFile)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(context.WithValue(t.Context(), askSession{}, true), commandSession{}, "nonce")
	call := runnerproto.Call{ID: "one", Tool: tool, Class: runnerproto.Builtins[tool].Class, Args: []byte(args)}
	if approved {
		call.Reason, call.Revision = "to find the cause", id.Hash("nonce"+c.revision)
	}
	return h.execute(ctx, call, time.Now())
}

func (h host) wantAsk(t *testing.T, tool, args, says string) {
	t.Helper()
	if r := h.ask(t, tool, args, false); !r.IsError || !strings.Contains(r.Output, "no matching approval") {
		t.Errorf("%s %s without an approval: %+v", tool, args, r)
	}
	if r := h.ask(t, tool, args, true); r.IsError || !strings.Contains(r.Output, says) {
		t.Errorf("%s %s with one: %+v, want %q", tool, args, r, says)
	}
}

func TestFilesOutsideTheList(t *testing.T) {
	h := testHost(t, "ask_for_the_rest: true\npaths: [/srv]")
	put(t, filepath.Join(h.root, "srv/app"), "listed")
	put(t, filepath.Join(h.root, "etc/exports"), "/data *(ro)")
	if r := h.ask(t, "read_file", `{"path":"/srv/app"}`, false); r.IsError || r.Output != "listed" {
		t.Error("what's listed needs nobody", r)
	}
	h.wantAsk(t, "read_file", `{"path":"/etc/exports"}`, "/data *(ro)")
	h.wantAsk(t, "list_dir", `{"path":"/etc"}`, "exports")
	h.wantAsk(t, "list_dir", `{"path":"/"}`, "etc/")

	// An approval is for the path that was shown, not for what a link makes of it.
	for link, target := range map[string]string{"etc/relative": "exports", "etc/absolute": "/etc/exports", "etc/up": "../srv/app"} {
		if err := os.Symlink(target, filepath.Join(h.root, link)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("etc", filepath.Join(h.root, "conf")); err != nil {
		t.Fatal(err)
	}
	for name, real := range map[string]string{"/etc/relative": "/etc/exports", "/etc/absolute": "/etc/exports", "/etc/up": "/srv/app", "/conf/exports": "/etc/exports"} {
		if r := h.ask(t, "read_file", `{"path":"`+name+`"}`, true); !r.IsError || r.Output != name+" is a link to "+real+". Ask for that instead" {
			t.Error(name, r)
		}
	}
	if r := h.ask(t, "read_file", `{"path":"/etc/../etc/exports"}`, true); !r.IsError || strings.Contains(r.Output, "/data") {
		t.Error("an unclean path", r)
	}
	if r := h.ask(t, "read_file", `{"path":"/etc/missing"}`, true); !r.IsError {
		t.Error(r)
	}
	// It stays below the host's root, whatever is approved.
	outside := filepath.Join(filepath.Dir(h.root), "outside")
	put(t, outside, "elsewhere")
	if r := h.ask(t, "read_file", `{"path":"`+outside+`"}`, true); !r.IsError {
		t.Error(r)
	}
}

// Somebody can put a link in place between the look and the opening.
func TestTheFileThatWasOpenedIsTheApprovedOne(t *testing.T) {
	h := testHost(t, "")
	put(t, filepath.Join(h.root, "a"), "one")
	put(t, filepath.Join(h.root, "b"), "two")
	name := filepath.Join(h.root, "a")
	stop, done := make(chan bool), make(chan bool)
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.Symlink("b", name+".new")
			_ = os.Rename(name+".new", name)
			_ = os.WriteFile(name+".new", []byte("one"), 0600)
			_ = os.Rename(name+".new", name)
		}
	}()
	defer func() { close(stop); <-done }()
	for range 3000 {
		f, err := h.openApproved("/a")
		if err != nil {
			continue
		}
		text, err := readSlice(f, 0, 100)
		f.Close()
		if err == nil && text == "two" {
			t.Fatal("read another file than the approved one")
		}
	}
}

func TestContainersOutsideTheList(t *testing.T) {
	h := engineHost(t, "ask_for_the_rest: true\ncontainers: [app]\nread_only: {containers: [db]}", func(w http.ResponseWriter, r *http.Request) {
		name := strings.Split(r.URL.Path, "/")[2]
		switch {
		case r.URL.Path == "/containers/json":
			fmt.Fprint(w, `[{"Names":["/app"],"Image":"app:1","Status":"Up"},{"Names":["/web"],"Image":"web:1","Status":"Exited (1)"},{"Names":["/db"],"Image":"db:1","Status":"Up"}]`)
		case strings.HasSuffix(r.URL.Path, "/json"):
			fmt.Fprintf(w, `{"Id":%q,"Name":"/%s","Config":{"Tty":true}}`, strings.Repeat("a", 64), name)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			fmt.Fprint(w, "it crashed")
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	h.wantAsk(t, "docker_logs", `{"container":"web"}`, "it crashed")
	h.wantAsk(t, "docker_restart", `{"container":"web"}`, "HTTP 204")
	h.wantAsk(t, "docker_restart", `{"container":"app"}`, "HTTP 204") // listed, but restarting isn't switched on
	if r := h.ask(t, "docker_logs", `{"container":"db"}`, false); r.IsError {
		t.Error("read-only containers are free to read", r)
	}
	if r := h.ask(t, "docker_restart", `{"container":"db"}`, true); !r.IsError || !strings.Contains(r.Output, "rules it out") {
		t.Error("an approval got past read_only", r)
	}
	list := h.ask(t, "docker_list", `{}`, false).Output
	if !strings.Contains(list, "web\tExited (1)\tnot listed, ask first\n") || strings.Contains(list, "web:1") || !strings.Contains(list, "app\tapp:1\tUp\n") {
		t.Error(list)
	}
	// A core that doesn't ask gets what it always got.
	if list = execute(t, h, "docker_list", `{}`, false); strings.Contains(list, "web") {
		t.Error(list)
	}
	execute(t, h, "docker_logs", `{"container":"web"}`, true)
}

func TestAProjectOutsideTheList(t *testing.T) {
	h := testHost(t, "ask_for_the_rest: true")
	t.Setenv("PATH", h.root)
	executable(t, filepath.Join(h.root, "docker"), "pwd\n")
	project, link := filepath.Join(h.root, "srv/app"), filepath.Join(h.root, "srv/link")
	put(t, filepath.Join(project, "compose.yaml"), "services: {}")
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	h.wantAsk(t, "compose_up", fmt.Sprintf(`{"project":%q}`, project), project)
	for dir, want := range map[string]string{link: "is a link to " + project, project + "/../app": "clean absolute path"} {
		if r := h.ask(t, "compose_up", fmt.Sprintf(`{"project":%q}`, dir), true); !r.IsError || !strings.Contains(r.Output, want) {
			t.Error(dir, r)
		}
	}
}

func TestAddressesOutsideTheList(t *testing.T) {
	var to string
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if to != "" {
			http.Redirect(w, r, to, http.StatusFound)
		}
	}))
	defer app.Close()
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("followed a redirect to where nobody approved") }))
	defer other.Close()
	h := testHost(t, "ask_for_the_rest: true")
	h.wantAsk(t, "http_check", `{"url":"`+app.URL+`/health"}`, "HTTP 200")
	u, _ := url.Parse(app.URL)
	h.wantAsk(t, "tcp_check", `{"address":"`+u.Host+`"}`, "succeeded")
	to = other.URL
	if r := h.ask(t, "http_check", `{"url":"`+app.URL+`"}`, true); !r.IsError || !strings.Contains(r.Output, "not allowed") {
		t.Error(r)
	}
	if r := h.ask(t, "http_check", `{"url":"http://*:`+u.Port()+`/"}`, true); !r.IsError {
		t.Error("a star is no address", r)
	}
	if r := h.ask(t, "http_check", `{"url":"http://user:pass@`+u.Host+`/"}`, true); !r.IsError || !strings.Contains(r.Output, "without credentials") {
		t.Error(r)
	}
}

func TestAnApprovalIsForOneConnectionAndFile(t *testing.T) {
	h := testHost(t, "ask_for_the_rest: true")
	put(t, filepath.Join(h.root, "etc/exports"), "data")
	c, _ := loadConfig(h.configFile)
	call := runnerproto.Call{ID: "one", Tool: "read_file", Class: domain.ClassRead, Args: []byte(`{"path":"/etc/exports"}`), Reason: "why", Revision: id.Hash("nonce" + c.revision)}
	session := func(asks any, nonce string) context.Context {
		return context.WithValue(context.WithValue(t.Context(), askSession{}, asks), commandSession{}, nonce)
	}
	if r := h.execute(session(true, "nonce"), call, time.Now()); r.IsError {
		t.Fatal(r)
	}
	for name, ctx := range map[string]context.Context{"another connection": session(true, "other"), "a core that doesn't ask": session(nil, "nonce"), "no connection": t.Context()} {
		if r := h.execute(ctx, call, time.Now()); !r.IsError {
			t.Error(name, r)
		}
	}
	unexplained := call
	unexplained.Reason = ""
	if r := h.execute(session(true, "nonce"), unexplained, time.Now()); !r.IsError {
		t.Error("no reason", r)
	}
	put(t, h.configFile, "ask_for_the_rest: true\n# edited")
	if r := h.execute(session(true, "nonce"), call, time.Now()); !r.IsError || !strings.Contains(r.Output, "no matching approval") {
		t.Error("the file changed", r)
	}
	put(t, h.configFile, "paths: [/srv]")
	if r := h.execute(session(true, "nonce"), call, time.Now()); !r.IsError {
		t.Error("the key is gone", r)
	}
	for _, now := range []string{"paths: [/etc]", "ask_for_the_rest: true\npaths: [/etc]"} {
		put(t, h.configFile, now)
		if r := h.execute(session(true, "nonce"), call, time.Now()); !r.IsError || !strings.Contains(r.Output, "no matching approval") {
			t.Error("the approval was for another file, although this one lists it", r)
		}
		listed := call
		listed.Revision, listed.Reason = "", ""
		if r := h.execute(session(true, "nonce"), listed, time.Now()); r.IsError {
			t.Error("it's listed", r)
		}
	}
}

func TestCommandsOutsideTheList(t *testing.T) {
	h := testHost(t, "ask_for_the_rest: true")
	run := func(h host) runnerproto.Result {
		return h.ask(t, "run_command", fmt.Sprintf(`{"command":"echo hello","expected":"hello","seconds":5,"uid":"%d"}`, os.Geteuid()), true)
	}
	if r := run(h); r.IsError || !strings.Contains(r.Output, "hello") {
		t.Error(r)
	}
	for _, no := range []string{"commands: {host: false}", "tools: {disable: [run_command]}", ""} {
		file := "ask_for_the_rest: true\n" + no
		if no == "" {
			file = "paths: [/srv]"
		}
		if r := run(testHost(t, file)); !r.IsError || strings.Contains(r.Output, "hello\n") {
			t.Error(no, r)
		}
	}
	// The one that runs may go on when the file changes, unless that rules it out.
	v := activeCommand{tool: "run_command", container: "web"}
	for file, want := range map[string]bool{"ask_for_the_rest: true": true, "ask_for_the_rest: true\nread_only: {containers: [web]}": false, "": false} {
		c, err := loadConfig(testHost(t, file).configFile)
		if err != nil {
			t.Fatal(err)
		}
		if c.AskForTheRest {
			c = c.open()
		}
		if c.allows(v) != want {
			t.Errorf("%q: %t", file, !want)
		}
	}
}

func TestTheKernelsLog(t *testing.T) {
	for file, want := range map[string]string{"ask_for_the_rest: true": "no matching approval", "ask_for_the_rest: true\nkernel: false": "rules it out"} {
		h := testHost(t, file)
		if !installed("journalctl") {
			t.Skip("no journalctl")
		}
		if r := h.ask(t, "journal", `{"unit":"kernel"}`, false); !r.IsError || !strings.Contains(r.Output, want) {
			t.Errorf("%s: %+v", file, r)
		}
	}
}

// What a runner offers depends on whether its core knows how to ask.
func TestWhatIsOfferedForAsking(t *testing.T) {
	h := engineHost(t, "ask_for_the_rest: true\npaths: [/srv]\ntools: {disable: [docker_stop]}\nread_only: {containers: [db]}\nkernel: false", func(http.ResponseWriter, *http.Request) {})
	old, err := h.capabilities(false)
	if err != nil {
		t.Fatal(err)
	}
	if old.Asks != nil || old.CommandRevision != "" || slices.Contains(old.Tools, "docker_restart") || slices.Contains(old.Tools, "run_command") || slices.Contains(old.Tools, "http_check") {
		t.Errorf("%+v", old)
	}
	now, err := h.capabilities(true)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker_restart", "docker_logs", "docker_list", "read_file", "http_check", "tcp_check", "run_command", "docker_network_connect"} {
		if !slices.Contains(now.Tools, name) {
			t.Error("doesn't offer", name)
		}
	}
	for _, name := range []string{"docker_stop", "shell"} {
		if slices.Contains(now.Tools, name) {
			t.Error("offers", name)
		}
	}
	if now.Asks == nil || !slices.Equal(now.Asks.Paths, []string{"/srv"}) || len(now.Asks.Containers) != 0 || now.Asks.Kernel == nil || *now.Asks.Kernel || len(now.CommandRevision) != 64 || !slices.Equal(now.CommandContainers, []string{"*"}) || now.CommandUID == "" {
		t.Errorf("%+v %+v", now, now.Asks)
	}
	if v, err := testHost(t, "paths: [/srv]").capabilities(true); err != nil || v.Asks != nil || v.CommandRevision != "" {
		t.Error("offered without the key", v, err)
	}
	if _, err := loadConfig(testHost(t, "ask_for_the_rest: true\npaths: [/"+strings.Repeat("a", runnerproto.MaxHostList)+"]").configFile); err == nil || !strings.Contains(err.Error(), "ask_for_the_rest") {
		t.Error(err)
	}
}
