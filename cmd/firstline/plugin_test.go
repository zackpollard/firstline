package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/file"
)

// From nothing to a file that can be installed, the way docs/plugins.md goes through it.
func TestWritingAPlugin(t *testing.T) {
	t.Chdir(t.TempDir())
	try := func(line string) (string, error) {
		t.Helper()
		var out strings.Builder
		err := run(t.Context(), strings.Fields("plugin "+line), &out)
		return out.String(), err
	}
	must := func(line string) string {
		t.Helper()
		out, err := try(line)
		if err != nil {
			t.Fatalf("plugin %s: %v\n%s", line, err, out)
		}
		return out
	}
	edit := func(name, old, with string) {
		t.Helper()
		raw, err := os.ReadFile(name)
		if err != nil || !strings.Contains(string(raw), old) {
			t.Fatal(name, err)
		}
		if err := os.WriteFile(name, []byte(strings.Replace(string(raw), old, with, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out := must("new my-app"); !strings.Contains(out, "my-app/plugin.yaml\n") || !strings.Contains(out, "firstline plugin test my-app") {
		t.Fatal(out)
	}
	if out := must("test my-app"); out != "ok     tests/status.yaml\nMy app 0.1.0 can be installed.\n" {
		t.Fatal(out)
	}
	out := must("pack my-app")
	raw, err := os.ReadFile("my-app-0.1.0.json")
	if err != nil || !strings.HasSuffix(out, "my-app-0.1.0.json\nsha256  "+file.Digest(raw)+"\n") {
		t.Fatal(out, err)
	}
	if packed := must("show my-app-0.1.0.json"); packed != must("show my-app") || !strings.Contains(packed, "It connects to: The address you enter, and nothing else.") {
		t.Fatal(packed)
	}
	if out := must("pack my-app"); strings.Contains(out, "replaced") {
		t.Fatal(out)
	}

	edit("my-app/plugin.yaml", "path: version", "path: release")
	if out, err := try("pack my-app"); err == nil || !strings.Contains(out, "FAILED tests/status.yaml") {
		t.Fatal(out, err)
	}
	if after, _ := os.ReadFile("my-app-0.1.0.json"); string(after) != string(raw) {
		t.Fatal("it wrote a file whose test fails")
	}
	edit("my-app/tests/status.yaml", "version: 2.4.1", "release: 2.4.1")
	if out := must("show my-app --against my-app-0.1.0.json"); !strings.Contains(out, "CHANGED Request my-app-status") {
		t.Fatal(out)
	}
	if out := must("pack my-app"); !strings.Contains(out, "There was another my-app-0.1.0.json") {
		t.Fatal(out)
	}
	if out := must("show --content my-app"); !strings.Contains(out, "requests:\n  - name: my-app-status\n") || !strings.Contains(out, "runbooks/my-app-down.md\n---\nslug: my-app-down\n") {
		t.Fatal(out)
	}

	// In the folder itself no name is needed, which is how the image is used.
	t.Chdir("my-app")
	must("test")
	must("pack")
	if _, err := os.Stat(filepath.Join("my-app-0.1.0.json")); err != nil {
		t.Fatal(err)
	}
	for line, want := range map[string]string{
		"new": "say what to start and give it a name", "new channel x": "say what to start", "new plugin.yaml": "give it a name of 2 to 32", "bake": `unknown command plugin "bake"`, "test a b": "more than plugin test takes", "test --content": "not defined",
		"show nothing": "nothing at nothing", "pack my-app-0.1.0.json": "packed file already", "show http://example.com/a.json": "https://", "show --against nothing": "the earlier one: ",
	} {
		if out, err := try(line); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("plugin %s: %v %s", line, err, out)
		}
	}
	if out := must("help"); out != pluginUsage || must("new --help") != pluginUsage || must("") != pluginUsage {
		t.Error(out)
	}
}

// The same for one with code, as docs/plugins-code.md goes through it.
func TestWritingAPluginWithCode(t *testing.T) {
	t.Chdir(t.TempDir())
	must := func(line string) string {
		t.Helper()
		var out strings.Builder
		if err := run(t.Context(), strings.Fields("plugin "+line), &out); err != nil {
			t.Fatalf("plugin %s: %v\n%s", line, err, out.String())
		}
		return out.String()
	}
	if out := must("new secret-store acme"); !strings.Contains(out, "acme/main.js\n") || !strings.Contains(out, "acme/firstline.d.ts\n") || !strings.Contains(out, "firstline plugin test acme\n") {
		t.Fatal(out)
	}
	if out := must("pack acme"); !strings.Contains(out, "ok     tests/fetch.yaml\n") || !strings.Contains(out, "Acme 0.1.0 can be installed.\n") {
		t.Fatal(out)
	}
	if packed := must("show acme-0.1.0.json"); packed != must("show acme") || !strings.Contains(packed, "Secret store Acme: ") {
		t.Fatal(packed)
	}

	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer from-a-pipe" || r.Header.Get("Authorization") == "Bearer from-a-file" {
			_, _ = io.WriteString(w, `{"value":"open-sesame"}`)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer service.Close()
	piped := func(text string) {
		t.Helper()
		in, to, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(to, text); err != nil {
			t.Fatal(err)
		}
		_ = to.Close()
		before := os.Stdin
		os.Stdin = in
		t.Cleanup(func() { os.Stdin = before; _ = in.Close() })
	}
	piped("from-a-pipe\n")
	if out := must("try --in acme secrets.fetch database-password --set address=" + service.URL); !strings.Contains(out, "a value of 11 characters") || strings.Contains(out, "from-a-pipe") {
		t.Fatal(out)
	}
	piped("")
	if err := run(t.Context(), []string{"plugin", "try", "secrets.check", "--in", "acme", "--set", "address=" + service.URL}, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "API token is needed.") {
		t.Fatal(err)
	}
	if err := os.WriteFile("token", []byte("from-a-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir("acme")
	if out := must("try secrets.fetch database-password --show --file token=../token --set address=" + service.URL); !strings.HasSuffix(out, "\nopen-sesame\n") {
		t.Fatal(out)
	}
	for line, want := range map[string]string{
		"try": "say what to call", "try secrets.check --set address": "write it as name=value", "try secrets.check --set token=abc": "leave out token",
		"try secrets.check --file token=nothing": "--file token: ", "try secrets.fetch a b": "more than plugin try takes", "try secrets.fetch": "say which secret",
	} {
		if err := run(t.Context(), strings.Fields("plugin "+line), io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("plugin %s: %v", line, err)
		}
	}
}

type interrupt struct {
	strings.Builder
	when   string
	cancel context.CancelFunc
}

func (w *interrupt) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.when) {
		w.cancel()
	}
	return w.Builder.Write(p)
}

func TestInterruptedPack(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := run(t.Context(), []string{"plugin", "new", "my-app"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	const name = "my-app-0.1.0.json"
	for _, when := range []string{"tests/status.yaml", "replaced"} {
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		out := &interrupt{when: when, cancel: cancel}
		err := run(ctx, []string{"plugin", "pack", "my-app"}, out)
		cancel()
		if !errors.Is(err, context.Canceled) || when == "tests/status.yaml" && strings.Contains(out.String(), "can be installed") {
			t.Errorf("%v\n%s", err, out)
		}
		if got, _ := os.ReadFile(name); string(got) != "old" {
			t.Error("it replaced the pack")
		}
	}
}

func TestTryHelp(t *testing.T) {
	var out strings.Builder
	if err := run(t.Context(), []string{"plugin", "try", "--help"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"one line", "4,000 bytes", "including logins"} {
		if !strings.Contains(out.String(), want) {
			t.Error("missing", want)
		}
	}
}
