package main

import (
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
		"new": "give it a name", "new plugin.yaml": "give it a name of 2 to 32", "bake": `unknown command plugin "bake"`, "test a b": "one name is enough", "test --content": "not defined",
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
