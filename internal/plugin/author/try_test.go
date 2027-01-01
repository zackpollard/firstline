package author

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// app is the service that the starter was written for.
func app(t *testing.T) (address string, asked func() []string) {
	t.Helper()
	var lines []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lines = append(lines, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer hunter2" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, "not with "+r.Header.Get("Authorization")+"\x1b[2J")
			return
		}
		switch r.URL.Path {
		case "/api/me":
			_, _ = io.WriteString(w, "{}")
		case "/api/secrets":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[{"name":"database-password"},{"name":"mail"}]`)
		case "/api/secrets/mail":
			_, _ = io.WriteString(w, `{"value":"open-sesame","by":"hunter2"}`)
		case "/api/secrets/hidden":
			_, _ = io.WriteString(w, `{"value":""}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, func() []string {
		defer func() { lines = nil }()
		return lines
	}
}

func TestTry(t *testing.T) {
	address, asked := app(t)
	p := open(t, starter(t, WithSecretStore, map[string]func(string) string{
		"main.js": swap(`ask(settings, "/api/me");`, `console.log("hello\nyou"); ask(settings, "/api/me");`),
	}))
	try := func(once Once, login string) (string, error) {
		t.Helper()
		var out strings.Builder
		if once.Settings == nil {
			once.Settings = map[string]string{"address": address}
		}
		once.Ask = func(label string, required bool) (string, error) {
			if label != "API token" || !required {
				t.Error("it asks for", label)
			}
			return login, nil
		}
		err := p.Try(t.Context(), once, &out)
		if got := out.String(); !once.Show && (strings.Contains(got, "hunter2") || strings.Contains(got, "wrong-one")) || strings.Contains(got, "\x1b") {
			t.Errorf("the login or something for the terminal is in\n%s", got)
		}
		return out.String(), err
	}
	input := func(s string) *string { return &s }

	got, err := try(Once{Call: "secrets.check"}, "hunter2")
	if want := "\nGET " + address + "/api/me\n  Authorization: [redacted]\n  200, 2 bytes of text/plain; charset=utf-8\n\nconsole.log\n  hello\n  you\n\nIt works.\n"; err != nil || got != want {
		t.Errorf("%v %q", err, got)
	}
	got, err = try(Once{Call: "acme.secrets.list"}, "hunter2")
	if err != nil || !strings.HasSuffix(got, "  200, 46 bytes of application/json\n\nIt lists 2.\n  database-password\n  mail\n") {
		t.Errorf("%v %q", err, got)
	}
	// A secret isn't written out by itself.
	got, err = try(Once{Call: "secrets.fetch", Input: input("mail")}, "hunter2")
	if err != nil || strings.Contains(got, "sesame") || !strings.HasSuffix(got, "\nIt returns a value of 11 characters. With --show you see it.\n") {
		t.Errorf("%v %q", err, got)
	}
	got, err = try(Once{Call: "secrets.fetch", Input: input("mail"), Show: true}, "hunter2")
	if err != nil || !strings.Contains(got, `    {"value":"open-sesame","by":"hunter2"}`) || !strings.HasSuffix(got, "\nopen-sesame\n") {
		t.Errorf("%v %q", err, got)
	}
	if got, err = try(Once{Call: "secrets.fetch", Input: input("hidden")}, "hunter2"); err != nil || !strings.Contains(got, `It returns ""`) {
		t.Errorf("%v %q", err, got)
	}
	// What the service says to a wrong login is what an author needs.
	got, err = try(Once{Call: "secrets.check"}, "wrong-one")
	if err == nil || err.Error() != "it refused. Check the token" || !strings.Contains(got, "  401, ") || !strings.Contains(got, "\n    not with [redacted]") {
		t.Errorf("%v %q", err, got)
	}
	asked()
	for want, once := range map[string]Once{
		"leave out token": {Call: "secrets.check", Settings: map[string]string{"address": address, "token": "hunter2"}},
		"there's no field called \"url\" in plugin.yaml": {Call: "secrets.check", Settings: map[string]string{"url": address}},
		"settings: address ":                             {Call: "secrets.check", Settings: map[string]string{"address": "ftp://x"}},
		"say which secret":                               {Call: "secrets.fetch"},
		"check isn't given anything":                     {Call: "secrets.check", Input: input("mail")},
		"doesn't fit the pattern of key":                 {Call: "secrets.fetch", Input: input("../me")},
		"secrets has no function \"\"":                   {Call: "secrets"},
		"the plugin provides no \"vault\"":               {Call: "vault.check"},
	} {
		if _, err := try(once, "hunter2"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", want, err)
		}
	}
	if sent := asked(); len(sent) != 0 {
		t.Error("it sent something:", sent)
	}
	// A login can come from a file.
	if _, err := try(Once{Call: "secrets.check", Settings: map[string]string{"address": address, "token": "hunter2"}, FromFile: []string{"token"}}, "wrong-one"); err != nil {
		t.Error(err)
	}
	if err := open(t, starter(t, WithContent, nil)).Try(t.Context(), Once{Call: "acme.check"}, io.Discard); err == nil || err.Error() != "this plugin has no code" {
		t.Error(err)
	}
}

// Whatever a login is written like in a request, it isn't in what's shown.
func TestTryMasksABasicLogin(t *testing.T) {
	address, _ := app(t)
	p := open(t, starter(t, WithSecretStore, map[string]func(string) string{
		"plugin.yaml": swap(`headers: { Authorization: "Bearer {token}" }`, `basic: "me:{token}"`),
	}))
	var out strings.Builder
	err := p.Try(t.Context(), Once{Call: "secrets.check", Settings: map[string]string{"address": address}, Ask: func(string, bool) (string, error) { return "hunter2", nil }}, &out)
	if got := out.String(); err == nil || strings.Contains(got, "bWU6aHVudGVyMg") || !strings.Contains(got, "  Authorization: [redacted]\n") {
		t.Errorf("%v %q", err, got)
	}
}

func TestTypes(t *testing.T) {
	got := Types()
	lines := strings.Split(got, "\n")
	for _, want := range []string{
		"interface SecretStore {", "  settings: any;", "  key: string;", "declare class Problem extends Error {", "declare const fetch: (url: string, options?: FetchOptions) => Response;",
	} {
		if !slices.Contains(lines, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	// Nothing that a file can't have yet, because authors would build on it.
	for _, not := range []string{"interface Source ", "interface Channel ", "Signal", "delivers"} {
		if strings.Contains(got, not) {
			t.Error("it talks of", not)
		}
	}
	if !strings.Contains(got, "AGPL-3.0") {
		t.Error("it doesn't say its licence")
	}
}

// What's made from the tables in plugin/api is in the repository, for people to read. UPDATE=1 writes it.
func TestWrittenFilesAreCurrent(t *testing.T) {
	for name, want := range map[string]string{
		"docs/plugins-reference.md":             Reference(),
		"plugins/examples/lockers/" + TypesFile: Types(),
	} {
		path := filepath.Join("../../..", name)
		if os.Getenv("UPDATE") != "" {
			must(t, os.WriteFile(path, []byte(want), 0o600))
		}
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%s isn't current. Run this test with UPDATE=1", name)
		}
	}
}

func TestTryWhenTheKindIsThePluginID(t *testing.T) {
	dir := t.TempDir()
	_, err := New(dir, "secrets", WithSecretStore)
	must(t, err)
	p := open(t, filepath.Join(dir, "secrets"))
	address, _ := app(t)
	for _, call := range []string{"secrets.check", "secrets.secrets.check"} {
		err := p.Try(t.Context(), Once{Call: call, Settings: map[string]string{"address": address, "token": "hunter2"}, FromFile: []string{"token"}}, io.Discard)
		must(t, err)
	}
}

func TestTrySession(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/login" {
			w.Header().Add("Set-Cookie", "id=from-cookie; Path=/")
			w.Header().Add("Proxy-Authorization", "Other from-proxy")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"id":"from-login","other":"from-jar","note":"still visible"}`)
			return
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer server.Close()
	p := open(t, starter(t, WithSecretStore, map[string]func(string) string{
		"plugin.yaml": swap(`headers: { Authorization: "Bearer {token}" }`, `headers: { X-Key: "{token}" }`),
		"main.js": swap(`ask(settings, "/api/me");`, `
			const r = fetch(settings.address + "/login").json();
			console.log("saw", r.id, r.other, "from-proxy", "from-cookie");
			fetch(settings.address + "/me", {headers: {authorization: "Custom " + r.id, Cookie: "a=first-value; b=" + r.other}});
			throw problem("login " + r.id + " " + r.other);
		`),
	}))
	for _, show := range []bool{false, true} {
		var out strings.Builder
		err := p.Try(t.Context(), Once{Call: "secrets.check", Show: show, Settings: map[string]string{"address": server.URL, "token": "original-key"}, FromFile: []string{"token"}}, &out)
		if err == nil || !strings.Contains(out.String(), "still visible") || !strings.Contains(err.Error(), "login ") {
			t.Fatalf("%v\n%s", err, out.String())
		}
		for name, value := range map[string]string{
			"Authorization": "Custom from-login", "Cookie": "a=first-value; b=from-jar",
			"Proxy-Authorization": "Other from-proxy", "Set-Cookie": "id=from-cookie; Path=/",
		} {
			if !show {
				value = "[redacted]"
			}
			if !strings.Contains(out.String(), name+": "+value+"\n") {
				t.Errorf("missing %s with show=%v: %s", name, show, out.String())
			}
		}
		for _, value := range []string{"from-login", "from-jar", "first-value", "from-cookie", "from-proxy", "original-key"} {
			if strings.Contains(out.String()+err.Error(), value) != show {
				t.Errorf("show=%v, %s: %v\n%s", show, value, err, out.String())
			}
		}
	}
}

func TestTryLongLogin(t *testing.T) {
	address, _ := app(t)
	p := open(t, starter(t, WithSecretStore, map[string]func(string) string{
		"plugin.yaml": swap("type: secret, required: true", "type: secret, required: true, read: true"),
		"main.js": swap(`ask(settings, "/api/me");`, `
			fetch(settings.address + "/api/me", {body: settings.token});
			console.log(settings.token);
			throw problem("bad login " + settings.token);
		`),
	}))
	var out strings.Builder
	err := p.Try(t.Context(), Once{Call: "secrets.check", Settings: map[string]string{"address": address, "token": strings.Repeat("demo-", 800) + "end"}, FromFile: []string{"token"}}, &out)
	if err == nil || !strings.Contains(err.Error(), "bad login") || strings.Contains(out.String()+err.Error(), "demo-") {
		t.Errorf("%.80v %.100s", err, out.String())
	}
}

// The sign-in from the guide has to work with a service that expects a form.
func TestSignInFromGuide(t *testing.T) {
	guide, err := os.ReadFile("../../../docs/plugins-code.md")
	must(t, err)
	_, example, ok := strings.Cut(string(guide), "function token(")
	if !ok {
		t.Fatal("no sign-in example")
	}
	example, _, _ = strings.Cut(example, "```")
	p := open(t, starter(t, WithSecretStore, map[string]func(string) string{
		"plugin.yaml": swap("type: secret, required: true", "type: secret, required: true, read: true"),
		"main.js": func(s string) string {
			return "function token(" + example + swap(`ask(settings, "/api/me");`, `token({settings: {address: settings.address, key: settings.token}, state: {}});`)(s)
		},
	}))
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/login" || r.PostFormValue("key") != "my key" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		_, _ = io.WriteString(w, `{"token":"a-session"}`)
	}))
	defer service.Close()
	must(t, p.Try(t.Context(), Once{Call: "secrets.check", Settings: map[string]string{"address": service.URL, "token": "my key"}, FromFile: []string{"token"}}, io.Discard))
}
