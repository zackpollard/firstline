package author

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func open(t *testing.T, dir string) *Plugin {
	t.Helper()
	p, err := Open(dir)
	must(t, err)
	return p
}

// The examples work, and each of their requests was tried on an answer.
func TestExamples(t *testing.T) {
	dirs, err := filepath.Glob("../../../plugins/examples/*")
	must(t, err)
	if len(dirs) < 2 {
		t.Fatal(dirs)
	}
	for _, dir := range dirs {
		p := open(t, dir)
		if lines, ok := p.Try(); !ok || len(p.Tests) == 0 || strings.Contains(strings.Join(lines, "\n"), "note") {
			t.Errorf("%s:\n%s", dir, strings.Join(lines, "\n"))
		}
		// Nobody can use an update of a file with the same version. The first folder is what every later
		// release has to read, and the second is where people get it.
		for _, to := range []string{"../file/testdata/1", "../../../plugins"} {
			if packed, err := os.ReadFile(filepath.Join(to, p.Packed())); err != nil || !bytes.Equal(packed, p.Raw) {
				t.Errorf("%s changed. Give it a new version, pack it, and add the file to internal/plugin/file/testdata/1 and to plugins", dir)
			}
		}
	}
}

func TestNew(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"firstline-x", "add", "x", "My-app", "my--app"} {
		if _, err := New(dir, id); err == nil {
			t.Errorf("%s can't be installed", id)
		}
	}
	files, err := New(dir, "my-app")
	must(t, err)
	p := open(t, filepath.Join(dir, "my-app"))
	lines, ok := p.Try()
	if !ok || len(lines) != 1 || p.ID != "my-app" || p.Name != "My app" || p.Packed() != "my-app-0.1.0.json" {
		t.Fatal(lines, p.File)
	}
	for _, name := range files {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		must(t, err)
		if strings.Contains(name+string(raw), "xample") && !strings.Contains(string(raw), "example.invalid") {
			t.Errorf("%s still talks of an example", name)
		}
	}
	for _, name := range []string{"my-app", "My-app", "a", "../up", "x--y", "x-", ""} {
		if _, err := New(dir, name); err == nil {
			t.Errorf("%q was taken", name)
		}
	}
}

// starter is a folder that New made, with some of its files changed.
func starter(t *testing.T, change map[string]func(string) string) string {
	t.Helper()
	dir := t.TempDir()
	_, err := New(dir, "acme")
	must(t, err)
	dir = filepath.Join(dir, "acme")
	for name, edit := range change {
		path := filepath.Join(dir, name)
		raw, _ := os.ReadFile(path)
		text := edit(string(raw))
		if text == string(raw) {
			t.Fatalf("nothing changed in %s", name)
		}
		must(t, os.WriteFile(path, []byte(text), 0o600))
	}
	return dir
}

func swap(old, with string) func(string) string {
	return func(s string) string { return strings.Replace(s, old, with, 1) }
}

func whole(s string) func(string) string { return func(string) string { return s } }

// The digest is what people pin, so the same plugin has to come out the same on every machine.
func TestSameFolderSameBytes(t *testing.T) {
	first := open(t, starter(t, nil))
	windows := func(s string) string { return "\ufeff" + strings.ReplaceAll(s, "\n", "\r\n") }
	second := open(t, starter(t, map[string]func(string) string{
		"plugin.yaml": func(s string) string {
			return windows(swap("class: read\n      method: GET", "method: GET\n      class: read")(s))
		},
		"runbooks/acme-down.md": windows,
		"tests/status.yaml":     windows,
	}))
	if !bytes.Equal(first.Raw, second.Raw) {
		t.Fatalf("%s\n%s", first.Raw, second.Raw)
	}
	path := filepath.Join(t.TempDir(), first.Packed())
	must(t, os.WriteFile(path, first.Raw, 0o600))
	if again := open(t, path); !bytes.Equal(again.Raw, first.Raw) || again.Name != first.Name {
		t.Fatal(again)
	}
	for _, line := range content.Lines(first.File) {
		if !strings.Contains(first.Show(nil), line.Text) {
			t.Error("not shown:", line)
		}
	}
}

func TestProblemsHaveAPlace(t *testing.T) {
	for name, test := range map[string]struct {
		file string
		edit func(string) string
		want string
	}{
		"unknown key":         {"plugin.yaml", swap("class: read", "kind: read"), "content.requests[0].kind: Firstline doesn't know this key"},
		"key twice":           {"plugin.yaml", swap("format: 1", "format: 1\nformat: 1"), "plugin.yaml: line 5: "},
		"a number as version": {"plugin.yaml", swap("version: 0.1.0", "version: 0.1"), "version: this has to be text, so put it in quotes"},
		"a class":             {"plugin.yaml", swap("class: read", "class: reads"), "content.requests[0].class: choose read, operate or write"},
		"anchors":             {"plugin.yaml", swap("name: Acme", "name: &a Acme"), "plugin.yaml: line 6: write this out"},
		"code":                {"plugin.yaml", swap("format: 1", "format: 1\ncode: x"), "brings code"},
		"not YAML":            {"plugin.yaml", whole("a: ["), "plugin.yaml: "},
		"a list":              {"plugin.yaml", whole("- a"), "plugin.yaml: this has to be a list of keys"},
		"infinity":            {"plugin.yaml", swap("format: 1", "format: .inf"), "JSON doesn't have"},
		"runbook's title":     {"runbooks/acme-down.md", swap("title: Acme doesn't answer\n", ""), "runbooks/acme-down.md: title: this is required"},
		"runbook's key":       {"runbooks/acme-down.md", swap("title:", "headline:"), "runbooks/acme-down.md: headline: Firstline doesn't know"},
		"runbook's component": {"runbooks/acme-down.md", swap("slug:", "components: [a]\nslug:"), "runbooks/acme-down.md: take out components"},
		"runbook's end":       {"runbooks/acme-down.md", whole("Restart it."), "runbooks/acme-down.md: start it with slug and title"},
		"runbook's variable":  {"runbooks/acme-down.md", swap("Look at", "Run ls ${HOME}. Look at"), "runbooks/acme-down.md: body: there's no field called \"HOME\""},
		"a test's key":        {"tests/status.yaml", swap("returns:", "return:"), "tests/status.yaml: there's no key called"},
		"a test's answer":     {"tests/status.yaml", swap("answers:\n  -", "answers: []\nx:\n  -"), "tests/status.yaml: "},
		"a test's number":     {"tests/status.yaml", swap("url: https://app.example.invalid", "url: 5"), "Put a text into quotes"},
	} {
		_, err := Open(starter(t, map[string]func(string) string{test.file: test.edit}))
		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Open(t.TempDir()); err == nil || !strings.Contains(err.Error(), "firstline plugin new") {
		t.Error(err)
	}
}

// A failing test says what the responder would have got.
func TestTry(t *testing.T) {
	for name, test := range map[string]struct {
		file string
		edit func(string) string
		want string
	}{
		"another path":     {"plugin.yaml", swap("path: version", "path: release"), "the answer has nothing at the path of Version"},
		"another value":    {"tests/status.yaml", swap("returns: { Version: 2.4.1", "returns: { Version: 2.4.2"), `it returns {"Version":"2.4.1","Waiting jobs":[3,0]}, and not {"Version":"2.4.2"`},
		"nothing expected": {"tests/status.yaml", swap("returns: { Version: 2.4.1, Waiting jobs: [3, 0] }", ""), "write what it should return"},
		"another address":  {"tests/status.yaml", swap("invalid/api/status", "invalid/status"), "it sends GET https://app.example.invalid/api/status, and the answer is for GET https://app.example.invalid/status"},
		"another request":  {"tests/status.yaml", swap("acme-status", "acme-state"), `there's no request called "acme-state"`},
		"no address":       {"tests/status.yaml", swap("settings: { url: https://app.example.invalid }", ""), "settings: url is required"},
		"unknown setting":  {"tests/status.yaml", swap("url:", "address:"), `settings: there's no field called "address"`},
		"a real login":     {"tests/status.yaml", swap("{ url:", "{ token: abc, url:"), "settings: leave out token"},
		"an argument":      {"tests/status.yaml", swap("answers:", "args: { queue: mail }\nanswers:"), "args: give exactly the listed arguments"},
		"no status":        {"tests/status.yaml", swap("status: 200", "status: 2"), "give the answer a status"},
		"not JSON":         {"tests/status.yaml", swap("json: {", "text: '{'\n    # {"), "wasn't valid JSON"},
	} {
		p := open(t, starter(t, map[string]func(string) string{test.file: test.edit}))
		if lines, ok := p.Try(); ok || !strings.HasPrefix(lines[0], "FAILED tests/status.yaml: ") || !strings.Contains(lines[0], test.want) {
			t.Errorf("%s: %q", name, lines)
		}
	}
	dir := starter(t, nil)
	must(t, os.Remove(filepath.Join(dir, "tests", "status.yaml")))
	if lines, ok := open(t, dir).Try(); !ok || len(lines) != 1 || !strings.Contains(lines[0], "no test shows") {
		t.Error(lines)
	}
}

func TestShowSaysWhatIsNew(t *testing.T) {
	before := open(t, starter(t, nil))
	after := open(t, starter(t, map[string]func(string) string{
		"plugin.yaml": func(s string) string {
			s = strings.Replace(s, "path: version", "path: release", 1)
			return strings.Replace(s, "# Each file", `  checkRules:
    - { name: slow, matchName: "Acme*", impact: none }
# Each file`, 1)
		},
		"runbooks/acme-down.md": swap("slug: acme-down", "slug: acme-dead"),
	}))
	got := after.Show(before)
	for _, want := range []string{
		"NEW Check rules: ", "  It connects to: ", "CHANGED Request acme-status", "NEW Runbook acme-dead", "GONE Runbook acme-down", "NEW Check rule slow", "Note: Checks that follow",
		"sha256  " + file.Digest(after.Raw),
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if same := before.Show(before); strings.Contains(same, "NEW") || strings.Contains(same, "CHANGED") || strings.Contains(same, "GONE") {
		t.Error(same)
	}
}
