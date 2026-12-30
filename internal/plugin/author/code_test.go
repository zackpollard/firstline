package author

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/run"
)

// tried runs the tests of the starter with some of its files changed.
func tried(t *testing.T, change map[string]func(string) string) (string, bool) {
	t.Helper()
	lines, ok := open(t, starter(t, WithSecretStore, change)).Test(t.Context())
	return strings.Join(lines, "\n"), ok
}

func TestNewSecretStore(t *testing.T) {
	got, ok := tried(t, nil)
	if want := `ok     secrets with a service that fails
ok     tests/check.yaml
ok     tests/fetch-unknown.yaml
ok     tests/fetch.yaml
ok     tests/list.yaml`; !ok || got != want {
		t.Error(got)
	}
	p := open(t, starter(t, WithSecretStore, nil))
	if p.Needs == "" || p.Code == "" || !strings.HasSuffix(string(p.Raw), "}\n") {
		t.Errorf("%s", p.Raw)
	}
	shown := p.Show(nil)
	for _, want := range []string{
		"\n  Secret store Acme: The secrets in one Acme.\n", "\n    API token (token, secret)\n      One that can only read", "\n    A secret goes by its Name, which fits [a-z0-9]+",
		"\n  The code itself, 1 KB\n",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("no %q in\n%s", want, shown)
		}
	}
	if strings.Contains(shown, "What they can add") {
		t.Error(shown)
	}
}

// signsIn is code that keeps a token, for a service that gives one for the login.
const signsIn = `
const signIn = ({ address }) => fetch(address + "/login", { method: "POST", body: JSON.stringify({ for: "secrets" }), headers: { "X-App": "one" } }).expect({ 401: "it refused. Check the token" }).json().session;
const ask = ({ settings, state }, path) => {
  state.session ??= signIn(settings);
  return fetch(settings.address + path, { headers: { Cookie: "session=" + state.session } }).expect({ 404: "it has no secret with this name" }).json();
};
exports.secrets = {
  check(context) { ask(context, "/api/me"); },
  list(context) { return ask(context, "/api/secrets").map((s) => ({ key: s.name })); },
  fetch(context, key) { return ask(context, "/api/secrets/" + key).value; },
};
`

const login = `
  - request: POST https://app.example.invalid/login
    headers: { X-App: one }
    body: { for: secrets }
    status: 200
    json: { session: abcdef }`

func signedIn(change map[string]func(string) string) map[string]func(string) string {
	all := map[string]func(string) string{"main.js": whole(signsIn)}
	for _, name := range []string{"check", "list", "fetch", "fetch-unknown"} {
		all["tests/"+name+".yaml"] = swap("answers:", "answers:"+login)
	}
	for name, edit := range change {
		if before := all[name]; before != nil {
			all[name] = func(s string) string { return edit(before(s)) }
			continue
		}
		all[name] = edit
	}
	return all
}

func TestCodeThatKeepsASignIn(t *testing.T) {
	if got, ok := tried(t, signedIn(nil)); !ok {
		t.Fatal(got)
	}
	// A test can begin with one that was kept, and has a clock of its own.
	kept := `
call: secrets.fetch
input: database-password
state: { session: old }
answers:
  - request: GET https://app.example.invalid/api/secrets/database-password
    headers: { Cookie: session=old }
    status: 200
    json: { value: open-sesame }
returns: open-sesame
`
	if got, ok := tried(t, signedIn(map[string]func(string) string{"tests/kept.yaml": whole(kept)})); !ok {
		t.Error(got)
	}
	clock := map[string]func(string) string{
		"main.js": swap(`"/api/me"`, `"/api/me?at=" + Date.now()`),
		"tests/check.yaml": func(s string) string {
			return swap("/api/me", "/api/me?at=1767323045000")(s) + "\nnow: 2026-01-02T03:04:05Z\n"
		},
	}
	if got, ok := tried(t, clock); !ok {
		t.Error(got)
	}
}

// Whatever is wrong is said in words that an author can go by.
func TestMistakesInCode(t *testing.T) {
	for name, test := range map[string]struct {
		change map[string]func(string) string
		want   string
	}{
		"it doesn't compile":           {map[string]func(string) string{"main.js": swap("exports.secrets = {", "exports.secrets = {{")}, "FAILED main.js: there's a mistake in the code\n"},
		"no such function":             {map[string]func(string) string{"main.js": swap("list({", "lists({")}, "FAILED main.js: there's a mistake in the code\n"},
		"another name":                 {map[string]func(string) string{"main.js": swap("exports.secrets", "exports.secret")}, "FAILED main.js: there's a mistake in the code\n"},
		"a crash":                      {map[string]func(string) string{"main.js": swap(".value;", ".data.value;")}, "FAILED tests/fetch.yaml: there's a mistake in the code\n"},
		"it hides that nobody answers": {map[string]func(string) string{"main.js": swap(`ask(settings, "/api/me");`, `try { ask(settings, "/api/me"); } catch {}`)}, "FAILED main.js: "},
		"it hides a refusal": {map[string]func(string) string{"main.js": swap(`return ask(settings, "/api/secrets").map((secret) => ({ key: secret.name }));`,
			`const r = fetch(settings.address + "/api/secrets"); return r.ok ? r.json().map((s) => ({ key: s.name })) : [];`)}, "FAILED secrets with a service that fails: "},
		"no answer":        {map[string]func(string) string{"tests/list.yaml": swap("/api/secrets", "/api/list")}, "FAILED tests/list.yaml: it sends GET https://app.example.invalid/api/secrets, and there's no answer for that"},
		"too many answers": {map[string]func(string) string{"tests/check.yaml": swap("answers:", "answers:\n  - { request: GET https://app.example.invalid/more, status: 200 }")}, "FAILED tests/check.yaml: nothing asks for GET https://app.example.invalid/more, so take that answer out"},
		"another header":   {signedIn(map[string]func(string) string{"tests/check.yaml": swap("X-App: one", "X-App: two")}), `FAILED tests/check.yaml: it sends POST https://app.example.invalid/login with the header X-App: "one", and the answer is for "two"`},
		"another body":     {signedIn(map[string]func(string) string{"tests/check.yaml": swap("for: secrets", "for: all")}), `FAILED tests/check.yaml: it sends POST https://app.example.invalid/login with the body "{\"for\":\"secrets\"}", and the answer is for "{\"for\":\"all\"}"`},
		"another value":    {map[string]func(string) string{"tests/fetch.yaml": swap("returns: open", "returns: closed")}, `FAILED tests/fetch.yaml: it returns "open-sesame", and not "closed-sesame"`},
		"nothing expected": {map[string]func(string) string{"tests/fetch.yaml": swap("returns: open-sesame", "")}, `FAILED tests/fetch.yaml: write what it should return. Now it's "open-sesame"`},
		"another problem":  {map[string]func(string) string{"tests/fetch-unknown.yaml": swap("problem: it has", "problem: there's")}, `FAILED tests/fetch-unknown.yaml: it says "it has no secret with this name", and not "there's no secret with this name"`},
		"a problem":        {map[string]func(string) string{"tests/fetch.yaml": swap("status: 200", "status: 500")}, "FAILED tests/fetch.yaml: it fails: "},
		"no problem":       {map[string]func(string) string{"tests/fetch-unknown.yaml": swap("status: 404", "status: 200\n    json: { value: x }")}, `FAILED tests/fetch-unknown.yaml: it works, and should say "it has no`},
		"nothing shows it": {map[string]func(string) string{"tests/list.yaml": whole("")}, "FAILED secrets.list: no test in tests/ shows that it works"},
		"another call":     {map[string]func(string) string{"tests/list.yaml": swap("secrets.list", "secrets.lists")}, `FAILED tests/list.yaml: call: secrets has no function "lists". It has check, list, fetch`},
		"another kind":     {map[string]func(string) string{"tests/list.yaml": swap("secrets.list", "vault.list")}, `FAILED tests/list.yaml: call: the plugin provides no "vault". It provides secrets, and a call is written as secrets.check`},
		"another setting":  {map[string]func(string) string{"tests/list.yaml": swap("answers:", "settings: { url: x }\nanswers:")}, `FAILED tests/list.yaml: settings: there's no field called "url"`},
		"a wrong setting":  {map[string]func(string) string{"tests/list.yaml": swap("answers:", "settings: { address: x }\nanswers:")}, "FAILED tests/list.yaml: it fails: settings: address "},
		"another key":      {map[string]func(string) string{"tests/fetch.yaml": swap("input: database-password", "input: ../me")}, `FAILED tests/fetch.yaml: input: "../me" doesn't fit the pattern of key in plugin.yaml`},
		"no key":           {map[string]func(string) string{"tests/fetch.yaml": swap("input: database-password", "")}, "FAILED tests/fetch.yaml: input: say which secret"},
		"the login in a log": {map[string]func(string) string{
			"plugin.yaml": swap("type: secret, required: true", "type: secret, required: true, read: true"),
			"main.js":     swap(`ask(settings, "/api/me");`, `console.log(settings.token); ask(settings, "/api/me");`),
		}, "FAILED tests/check.yaml: what the code says has a secret in it"},
		"it hides what fails after the sign-in": {signedIn(map[string]func(string) string{
			"main.js":         swap(`list(context) { return ask(context, "/api/secrets")`, `list(context) { ask(context, "/api/me"); const r = fetch(context.settings.address + "/api/secrets"); return (r.status === 503 ? [] : r.expect().json())`),
			"tests/list.yaml": swap("  - request: GET", "  - { request: GET https://app.example.invalid/api/me, status: 200, json: {} }\n  - request: GET"),
		}), "FAILED tests/list.yaml: "},
		"its own words for a refusal": {signedIn(map[string]func(string) string{"main.js": swap(`404: "it has`, `401: "it refused", 404: "it has`)}), ""},
		"it knows a refusal and goes on": {signedIn(map[string]func(string) string{
			"main.js": swap(`return fetch(settings.address + path, { headers: { Cookie: "session=" + state.session } }).expect({ 404: "it has no secret with this name" }).json();`,
				`const r = fetch(settings.address + path); if (r.status === 401) return { value: "", map: () => [] }; return r.expect({ 404: "it has no secret with this name" }).json();`),
		}), "with a sign-in in state that has run out (everything gets a 401 until POST https://app.example.invalid/login): it returns"},
	} {
		got, ok := tried(t, test.change)
		if ok != (test.want == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s: no %q in\n%s", name, test.want, got)
		}
	}
	// What it logs is shown once, though it runs many times.
	got, ok := tried(t, map[string]func(string) string{"main.js": swap(`ask(settings, "/api/me");`, `console.log("asking"); ask(settings, "/api/me");`)})
	if !ok || strings.Count(got, "log    asking") != 1 {
		t.Error(got)
	}
}

// A packed file may be anybody's, so it only runs where its process is locked.
func TestPackedCode(t *testing.T) {
	p := open(t, starter(t, WithSecretStore, nil))
	path := filepath.Join(t.TempDir(), p.Packed())
	must(t, os.WriteFile(path, p.Raw, 0o600))
	h := run.NewHost()
	defer h.Close()
	_, err := h.Script(nil).Compile(t.Context())
	want := "ok     secrets with a service that fails"
	if errors.Is(err, run.ErrUnlocked) { // as in every test with cgo
		want = "FAILED main.js: this computer can't lock"
	}
	lines, ok := open(t, path).Test(t.Context())
	if got := strings.Join(lines, "\n"); !strings.HasPrefix(got, want) || ok != strings.HasPrefix(want, "ok") {
		t.Error(got)
	}
}

func TestRecordedCredentials(t *testing.T) {
	for _, header := range []string{"Authorization", "proxy-authorization", "Cookie", "SET-COOKIE"} {
		got, ok := tried(t, signedIn(map[string]func(string) string{
			"tests/check.yaml": swap("X-App: one", header+": expected-login"),
		}))
		if ok || !strings.Contains(got, "the header "+header) || strings.Contains(got, "expected-login") || strings.Contains(got, "private-value") {
			t.Errorf("%s: %s", header, got)
		}
	}
	got, ok := tried(t, signedIn(map[string]func(string) string{
		"main.js":          swap("return fetch(settings.address + path", `console.log("session", state.session); return fetch(settings.address + path`),
		"tests/check.yaml": swap("json: { name: Firstline }", "json: { name: Firstline }\n    headers: { Cookie: session=wrong-login }"),
	}))
	if ok || !strings.Contains(got, "log    session") || strings.Contains(got, "abcdef") || strings.Contains(got, "wrong-login") {
		t.Error(got)
	}
}

func TestRecordedLongLogin(t *testing.T) {
	got, ok := tried(t, map[string]func(string) string{
		"plugin.yaml":      swap("type: secret, required: true", "type: secret, required: true, read: true"),
		"tests/fetch.yaml": swap("answers:", "settings: { token: "+strings.Repeat("demo-", 105)+"end }\nanswers:"),
		"main.js":          swap(`return ask(settings, "/api/secrets/" + key).value;`, `ask(settings, "/api/secrets/" + key); return settings.token;`),
	})
	if ok || !strings.Contains(got, `FAILED tests/fetch.yaml: it returns "[redacted]"`) || strings.Contains(got, "demo-") {
		t.Error(got)
	}
}

// A cookie can have any value, and most of them are no login. The words of a problem are compared as they are.
func TestAnOrdinaryCookie(t *testing.T) {
	for _, cookie := range []string{"language=it", "greeting=no secret with this name"} {
		got, ok := tried(t, map[string]func(string) string{
			"tests/fetch-unknown.yaml": swap("status: 404", "status: 404\n    answerHeaders: { Set-Cookie: \""+cookie+"\" }"),
		})
		if !ok {
			t.Errorf("%s\n%s", cookie, got)
		}
	}
}
