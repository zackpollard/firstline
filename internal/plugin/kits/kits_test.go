package kits

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/run"
)

func TestCallLimits(t *testing.T) {
	channel := api.FamilyOf("channel")
	for _, language := range []string{"go", "rust"} {
		b, err := os.ReadFile("../../../kit/" + language + "/README.md")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			fmt.Sprintf("store call has %d seconds", api.FamilyOf("secretStore").Time/time.Second),
			fmt.Sprintf("channel call has %d seconds in all, with %d seconds for the code", channel.Time/time.Second, channel.Code/time.Second),
			fmt.Sprintf("source has %d seconds", api.FamilyOf("source").Time/time.Second),
			fmt.Sprintf("tool call has %d minutes", api.FamilyOf("tools").Time/time.Minute),
			fmt.Sprintf("up to %d requests, each with at most %d seconds", api.Requests, api.RequestTime/time.Second),
		} {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s README.md is missing %q", language, want)
			}
		}
	}
}

// each runs a test with what every toolchain made of the same source.
func each(t *testing.T, name string, test func(*testing.T, *module)) {
	for _, language := range []string{"go", "tinygo", "rust"} {
		t.Run(language, func(t *testing.T) { test(t, open(t, name+"-"+language)) })
	}
}

func serving(t *testing.T, setting string, h http.HandlerFunc) *run.Scope {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &run.Scope{
		Entered:  outbound.Client(outbound.Options{Timeout: api.RequestTime, NoRedirects: true, Once: true}).Transport,
		Network:  []run.Reach{{Setting: setting, Headers: map[string]string{"Authorization": "Bearer {token}"}}},
		Settings: map[string]string{setting: s.URL, "token": "private-value"},
	}
}

// The example says and does what the same store in JavaScript does.
func TestLockers(t *testing.T) {
	each(t, "lockers", func(t *testing.T, m *module) {
		scope := serving(t, "address", func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Header.Get("Authorization") != "Bearer private-value":
				w.WriteHeader(401)
			case r.URL.Path == "/me":
				fmt.Fprint(w, "{}")
			case r.URL.Path == "/lockers":
				fmt.Fprint(w, `[{"number":"12","label":"Cellar"},{"number":"13"}]`)
			case r.URL.Path == "/lockers/12":
				fmt.Fprint(w, `{"secret":"open <sesame> 🚪"}`)
			case r.URL.Path == "/lockers/13":
				fmt.Fprint(w, "\ufeff{\"secret\":\"K\xf6ln\"}")
			default:
				w.WriteHeader(404)
			}
		})
		o := api.Opening{Family: "secretStore", Kind: "lockers", Settings: map[string]any{"address": scope.Settings["address"]}, Unread: []string{"token"}}
		s := m.open(t, o, scope)
		out, err := s.do("check", nil, nil)
		if err != nil || api.ReadNothing(out) != nil || !scope.Report().Worked {
			t.Error(is(err), string(out))
		}
		out, err = s.do("list", nil, nil)
		if keys, e := api.ReadStoreKeys(out); err != nil || e != nil || len(keys) != 2 || keys[0] != (api.StoreKey{Key: "12", Name: "Cellar"}) || keys[1] != (api.StoreKey{Key: "13"}) {
			t.Error(is(err), is(e), keys)
		}
		out, err = s.do("fetch", "12", nil)
		if text, e := api.ReadText(out); err != nil || e != nil || text != "open <sesame> 🚪" {
			t.Error(is(err), is(e), text)
		}
		out, err = s.do("fetch", "13", nil)
		if text, e := api.ReadText(out); err != nil || e != nil || text != "K�ln" {
			t.Error(is(err), is(e), text)
		}
		if _, err = s.do("fetch", "14", nil); is(err) != `problem: {"kind":"status","text":"it has no locker with this number","code":404,"ours":true}` {
			t.Error(is(err))
		}
		scope.Settings["token"] = "another"
		if _, err = s.do("check", nil, nil); is(err) != `problem: {"kind":"status","text":"it refused. Check the token","code":401,"ours":true}` {
			t.Error(is(err))
		}
		if _, err = s.do("send", nil, nil); is(err) != "crash: lockers has no function send" {
			t.Error(is(err))
		}
		o.Kind = "doors"
		if _, err = m.open(t, o, scope).do("check", nil, nil); is(err) != "crash: the module doesn't provide doors" {
			t.Error(is(err))
		}
	})
}

// A sign-in token is there for the next call, also when this one ended with a problem.
func TestState(t *testing.T) {
	each(t, "probe", func(t *testing.T, m *module) {
		logins := 0
		scope := serving(t, "server", func(w http.ResponseWriter, r *http.Request) {
			switch body, _ := io.ReadAll(r.Body); {
			case r.URL.Path == "/login" && r.Method == "POST" && string(body) == `{"user":"a<b"}` && r.Header.Get("Content-Type") == "application/json":
				logins++
				fmt.Fprint(w, `{"token":"abc"}`)
			case r.Header.Get("X-Token") != "abc":
				w.WriteHeader(401)
			case r.URL.Path == "/secrets/a":
				fmt.Fprint(w, "open sesame")
			case r.URL.Path == "/secrets/bytes":
				_, _ = w.Write([]byte{0xff, 0xfe})
			case r.URL.Path != "/me":
				w.WriteHeader(404)
			}
		})
		o := api.Opening{Family: "secretStore", Kind: "store", Settings: map[string]any{"server": scope.Settings["server"]}, State: json.RawMessage("{}")}
		for _, c := range []struct{ state, key, out, err string }{
			{`{}`, "a", `"open sesame"`, ""},
			{``, "gone", "", `problem: {"kind":"status","text":"it isn't there","code":404,"ours":true}`},
			{``, "bytes", "", `problem: {"kind":"uncertain","text":"its answer isn't text","ours":true}`},
			// An older version of the plugin may have kept something else.
			{`{"token":7}`, "a", `"open sesame"`, ""},
			{`"abc"`, "a", `"open sesame"`, ""},
		} {
			logins = 0
			o.State = json.RawMessage(c.state)
			s := m.open(t, o, scope)
			for range 2 {
				if out, err := s.do("fetch", c.key, nil); string(out) != c.out || is(err) != c.err {
					t.Error(c.state, c.key, string(out), is(err))
				}
			}
			if logins != 1 || string(s.State()) != `{"token":"abc"}` {
				t.Errorf("with %s it signed in %d times and kept %s", c.state, logins, s.State())
			}
			o.State = s.State()
			if _, err := m.open(t, o, scope).do("check", nil, nil); err != nil || logins != 1 {
				t.Error("another session signed in again", is(err), logins)
			}
		}
		o.State = json.RawMessage(`{"token":"old"}`)
		if _, err := m.open(t, o, scope).do("fetch", "a", nil); is(err) != `problem: {"kind":"status","text":"it's out of order","code":401,"ours":true}` {
			t.Error(is(err))
		}
		if out, err := m.open(t, o, scope).do("list", nil, nil); string(out) != "[]" {
			t.Error(string(out), is(err))
		}
	})
}

func TestChannel(t *testing.T) {
	each(t, "probe", func(t *testing.T, m *module) {
		answer, got := "", ""
		scope := serving(t, "server", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			b, _ := json.Marshal(body)
			got = r.Method + " " + r.URL.Path + " " + string(b)
			fmt.Fprint(w, answer)
		})
		s := m.open(t, api.Opening{Family: "channel", Kind: "ring", Settings: map[string]any{"server": scope.Settings["server"]}}, scope)
		page := api.Page{ID: "7", Title: "Down", Text: "It's down", Urgent: true, AckURL: "https://example.com/ack", Severity: "major", Since: time.Date(2026, 12, 24, 10, 0, 0, 5e8, time.UTC)}
		for _, c := range []struct {
			answer string
			page   run.Verdict
			ref    string
			err    string
		}{
			{`{"code":0,"at":{"desk":"north"},"id":"m1"}`, run.Yes, "m1", ""},
			{`{"code":0,"at":{"desk":"north"}}`, run.Yes, "", ""},
			{`{"code":1,"at":{"desk":"north"},"id":"m1"}`, run.No, "m1", ""},
			{`<html>`, run.No, "", `problem: {"kind":"uncertain","text":"its answer isn't JSON","ours":true}`},
		} {
			answer = c.answer
			s.scope = &run.Scope{Entered: scope.Entered, Network: scope.Network, Settings: scope.Settings}
			out, err := s.do("send", struct {
				api.Page
				Later int `json:"later"`
			}{page, 7}, nil)
			if is(err) != c.err || s.scope.Report().Page != c.page {
				t.Error(c.answer, is(err), s.scope.Report())
			}
			if sent, e := api.ReadSent(out); err == nil && (e != nil || sent.Ref != c.ref) {
				t.Error(c.answer, is(e), sent)
			}
			if want := `POST /ring {"ack":"https://example.com/ack","id":"7","loud":true,"text":"It's down","year":2026}`; got != want {
				t.Error(got)
			}
		}
		// A test message leaves out what an incident has.
		answer = `{"code":0}`
		if _, err := s.do("send", api.Page{ID: "8", Text: "Test", Urgent: true, Final: true}, nil); err != nil || !strings.Contains(got, `"ack":"","id":"8","loud":false,"text":"Test"`) {
			t.Error(is(err), got)
		}
	})
}

func TestSource(t *testing.T) {
	each(t, "probe", func(t *testing.T, m *module) {
		s := m.open(t, api.Opening{Family: "source", Kind: "mail"}, nil)
		parse := func(body string) ([]api.Signal, string) {
			out, err := s.do("parse", map[string]any{"headers": map[string]string{"x-key": "a"}, "later": 7}, []byte(body))
			if err != nil {
				return nil, is(err)
			}
			signals, wrong, err := api.ReadSignals(out)
			if err != nil || wrong != nil {
				t.Error(is(err), wrong)
			}
			return signals, ""
		}
		text := "It's <open>\r\n" + strings.Repeat("ä", 400_000)
		got, err := parse(text)
		want := api.Signal{Key: "a", State: "firing", Name: "Door", Summary: text, URL: "https://example.com/door", Labels: api.Labels{"floor": "2"},
			ChangedAt: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), Impact: "degraded", Payload: text, SecretKey: true}
		if len(got) != 2 || fmt.Sprint(got[0]) != fmt.Sprint(want) || fmt.Sprint(got[1]) != fmt.Sprint(api.Signal{Key: "b", State: "ok"}) {
			t.Error(len(got), err)
		}
		if got, err := parse("nothing"); got == nil || len(got) != 0 {
			t.Error(got, err)
		}
		if got, err := parse("alive"); len(got) != 1 || !got[0].Heartbeat {
			t.Error(got, err)
		}
		if _, err := parse(""); err != `problem: {"kind":"other","text":"the message is empty"}` && err != `problem: {"text":"the message is empty"}` {
			t.Error(err)
		}
	})
}

// "Test" must find a typo before a responder tries a tool. Neither call should run the code.
func TestNames(t *testing.T) {
	for _, language := range []string{"go", "tinygo", "rust"} {
		t.Run(language, func(t *testing.T) {
			m := open(t, "probe-"+language)
			kinds := []string{"store", "ring", "mail", "doors"}
			tools := strings.Fields("open text none settings typo unread type log long broken invalid later mismatch pretend away elsewhere empty html shape echo form large")
			if language != "rust" {
				tools = append(tools, "together", "hold")
			}
			withLock := append(slices.Clone(tools), "lock")
			slices.Sort(withLock)
			for _, c := range []struct {
				kinds, tools []string
				want         string
			}{
				{[]string{"ring", "doors"}, nil, "the module provides mail, and this plugin's file has doors, ring"},
				{append(kinds, "garage"), nil, "the module doesn't provide garage, and this plugin's file has doors, garage, mail, ring, store"},
				{kinds, []string{"text", "open"}, "doors has tool away, and this plugin's file has open, text"},
				{kinds, withLock, "doors has no tool lock, and this plugin's file has " + strings.Join(withLock, ", ")},
			} {
				s := m.open(t, api.Opening{Family: "tools", Kind: "doors", Kinds: c.kinds, Tools: c.tools}, nil)
				for _, fn := range []string{"check", "tools.log"} {
					if _, err := s.do(fn, nil, nil); is(err) != "crash: "+c.want || len(s.logged) != 0 {
						t.Errorf("%s: %s, logged %v", fn, is(err), s.logged)
					}
				}
			}
			s := m.open(t, api.Opening{Family: "tools", Kind: "doors", Kinds: kinds, Tools: tools}, nil)
			if out, err := s.do("tools.text", nil, nil); string(out) != `"just <text>"` || err != nil {
				t.Error(string(out), is(err))
			}
		})
	}
}

// What a tool returns, and what becomes of each kind of mistake.
func TestTools(t *testing.T) {
	each(t, "probe", func(t *testing.T, m *module) {
		scope := serving(t, "server", func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/echo":
				w.Header().Set("X-Method", r.Method)
				w.Header().Set("X-Way", r.Header.Get("X-Way")+"/"+r.Header.Get("Content-Type"))
				w.Header().Add("Set-Cookie", "a=1, 2")
				w.Header().Add("Set-Cookie", "b=2")
				w.Header().Set("Retry-After", "90")
				_, _ = io.Copy(w, r.Body)
			case "/html":
				fmt.Fprint(w, "<html>")
			case "/list":
				fmt.Fprint(w, "[1]")
			case "/away":
				panic(http.ErrAbortHandler)
			}
		})
		settings := map[string]any{"server": scope.Settings["server"], "floor": 2, "loud": true, "empty": nil}
		for fn, want := range map[string]string{
			"check":           "",
			"tools.open":      `{"opened":"front"}`,
			"tools.text":      `"just <text>"`,
			"tools.none":      "",
			"tools.settings":  `[2,true,"",0,false]`,
			"tools.typo":      `crash: there's no field "sever"`,
			"tools.unread":    `crash: the code isn't given "token". "network" says where`,
			"tools.type":      `crash: the field "floor" isn't text`,
			"tools.broken":    "crash: the hinge is broken",
			"tools.invalid":   `problem: {"kind":"invalid","field":"server","text":"there's no door"}`,
			"tools.later":     `problem: {"kind":"status","text":"it's busy","code":429,"after":2}`,
			"tools.mismatch":  "crash: a problem",
			"tools.pretend":   `crash: a problem can't have the kind "timeout"`,
			"tools.away":      `problem: {"kind":"unreachable","text":"it didn't answer","ours":true}`,
			"tools.elsewhere": "crash: fetch: example.org isn't in network",
			"tools.empty":     "crash: fetch: ",
			"tools.html":      `problem: {"kind":"uncertain","text":"its answer isn't JSON","ours":true}`,
			"tools.shape":     "crash: ",
			"tools.echo":      `[200,256,"PUT","up/",255,["a=1, 2","b=2"],90]`,
			"tools.form":      `"a+b=%C3%A4%26%3D%2F"`,
			"tools.missing":   "crash: doors has no function tools.missing",
		} {
			s := m.open(t, api.Opening{Family: "tools", Kind: "doors", Settings: settings, Unread: []string{"token"}}, fresh(scope))
			out, err := s.do(fn, map[string]string{"name": "front", "later": "new"}, nil)
			got := string(out) + is(err)
			// What Go and Rust say themselves when it isn't an error of the kit's.
			got = strings.Replace(strings.Replace(got, "crash: panic: ", "crash: ", 1), "crash: panicked at src/lib.rs:", "crash: ", 1)
			if !strings.HasPrefix(got, "crash: ") && got != want || strings.HasPrefix(got, "crash: ") && !strings.Contains(got, strings.TrimPrefix(want, "crash: ")) || want == "" && got != "" {
				t.Errorf("%s: %s", fn, got)
			}
		}
		s := m.open(t, api.Opening{Family: "tools", Kind: "doors", Settings: settings}, scope)
		if out, err := s.do("tools.log", nil, nil); string(out) != `""` || fmt.Sprint(s.logged) != "[a line and another]" {
			t.Error(string(out), is(err), s.logged)
		}
		if out, err := s.do("tools.large", nil, nil); len(out) != 1<<20+2 {
			t.Error(len(out), is(err))
		}
	})
}

// The last character straddles each limit. A line for the log must leave the call running.
func TestLongText(t *testing.T) {
	each(t, "probe", func(t *testing.T, m *module) {
		s := m.open(t, api.Opening{Family: "tools", Kind: "doors"}, nil)
		want := func(n int) string { return "a" + strings.Repeat("🚪", (n-1)/4) }
		if out, err := s.do("tools.long", "log", nil); err != nil || string(out) != `"ok"` || len(s.logged) != 1 || s.logged[0] != want(api.LogSize) {
			t.Errorf("log has %d bytes, returned %s, %.150s", len(s.Said()), out, is(err))
		}
		_, err := s.do("tools.long", "problem", nil)
		if p, ok := errors.AsType[*api.Problem](err); !ok || p.Text != want(2<<10) {
			t.Errorf("problem: %.150s", is(err))
		}
		_, err = s.do("tools.long", "crash", nil)
		if c, ok := errors.AsType[*api.Crash](err); !ok || c.Text != want(4<<10) {
			t.Errorf("crash: %.150s", is(err))
		}
	})
}

// Making room for a large answer can let another goroutine run before the first one takes it.
func TestGoroutines(t *testing.T) {
	for _, language := range []string{"go", "tinygo"} {
		t.Run(language, func(t *testing.T) {
			scope := serving(t, "server", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/away" {
					panic(http.ErrAbortHandler)
				}
				io.WriteString(w, strings.Repeat(r.URL.Path[1:], 1<<20))
			})
			o := api.Opening{Family: "tools", Kind: "doors", Settings: map[string]any{"server": scope.Settings["server"]}}
			s := open(t, "probe-"+language).open(t, o, scope)
			if out, err := s.do("tools.together", nil, nil); err != nil || string(out) != `"ok"` || len(s.logged) != 8 {
				t.Error(string(out), is(err), s.logged)
			}
		})
	}
}

// By itself Go cleans up too late to hold more than half of the memory that a call has.
func TestGoCleansUp(t *testing.T) {
	s := open(t, "probe-go").open(t, api.Opening{Family: "tools", Kind: "doors"}, &run.Scope{})
	if out, err := s.do("tools.hold", nil, nil); string(out) != "45" {
		t.Error(string(out), is(err))
	}
}

// Go's own client and its transport, as a library for Go has them. TinyGo's do less by themselves.
func TestWeb(t *testing.T) {
	for _, language := range []string{"go", "tinygo"} {
		t.Run(language, func(t *testing.T) { testWeb(t, open(t, "probeweb-"+language), language == "tinygo") })
	}
}

func testWeb(t *testing.T, m *module, tiny bool) {
	var pages []string
	scope := serving(t, "server", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/me":
			fmt.Fprint(w, "it's me")
		case "/moved":
			http.Redirect(w, r, "/me", http.StatusFound)
		case "/away":
			panic(http.ErrAbortHandler)
		case "/cookies":
			http.SetCookie(w, &http.Cookie{Name: "a", Value: "1"})
			http.SetCookie(w, &http.Cookie{Name: "b", Value: "2"})
		case "/headers":
			fmt.Fprint(w, r.Header.Get("X-Way"), " ", r.Header.Get("Accept-Encoding"), " ", r.Header.Get("Authorization"))
		case "/login", "/ring":
			b, _ := io.ReadAll(r.Body)
			pages = append(pages, r.URL.Path+" "+string(b))
			if r.URL.Path == "/ring" {
				w.WriteHeader(500)
			}
		}
	})
	settings := map[string]any{"server": scope.Settings["server"]}
	for fn, want := range map[string]string{
		"get": `"it's me"`, "timeout": `"it's me"`, "given": `"it's me"`, "redirect": `"it's me"`,
		"away":    `problem: {"kind":"unreachable","text":"it didn't answer","ours":true}`,
		"copy":    "Give it web.Transport{}",
		"own":     `crash: this library uses its own transport. Give it web.Transport{}. Get "` + scope.Settings["server"] + `/me": dial tcp`,
		"cookies": `["a=1","b=2"]`,
		"habits":  `"up, down gzip Bearer private-value"`,
	} {
		if tiny && (fn == "timeout" || fn == "redirect" || fn == "copy") {
			continue
		}
		if tiny && fn == "own" {
			want = "Netdev not set"
		}
		s := m.open(t, api.Opening{Family: "tools", Kind: "doors", Settings: settings}, fresh(scope))
		out, err := s.do("tools."+fn, nil, nil)
		if got := string(out) + is(err); got != want && (fn != "copy" && fn != "own" || !strings.Contains(got, want)) {
			t.Errorf("%s: %s", fn, got)
		}
	}
	// The yes to the sign-in isn't one to the page.
	s := m.open(t, api.Opening{Family: "channel", Kind: "ring", Settings: settings}, scope)
	if _, err := s.do("send", api.Page{Text: "It's down"}, nil); err != nil || scope.Report().Page != run.No || fmt.Sprint(pages) != "[/login It's down /ring It's down]" {
		t.Error(is(err), scope.Report(), pages)
	}
}
