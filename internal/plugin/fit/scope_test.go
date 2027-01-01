package fit

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/run"
)

// one is a store whose fetch does this, and whose other functions do nothing.
func one(fetch string) string {
	return `exports.lockers = { check() {}, list: () => [], fetch({ settings, state }, key) { ` + fetch + ` } }`
}

// The code gets each setting as what it is, and a secret only if the plugin's file says so.
func TestSettingsAsTheCodeSeesThem(t *testing.T) {
	f := read(t, one(`return JSON.stringify({ ...settings, none: settings.room === undefined })`), func(_, store object) {
		store["fields"] = append(store["fields"].([]any),
			object{"name": "shelf", "label": "Shelf", "type": "number"},
			object{"name": "locked", "label": "Locked", "type": "boolean", "default": "false"},
			object{"name": "size", "label": "Size", "type": "select", "options": []any{"7", "8"}, "default": "7"},
			object{"name": "room", "label": "Room", "type": "text"},
			object{"name": "pin", "label": "PIN", "type": "secret", "read": true},
		)
	})
	l := setUp(t, f, Options{}, lockers)
	st := l.open(t, map[string]string{"address": l.service.URL + "/", "shelf": "2.50", "pin": "0042"})
	raw, err := st.Fetch(t.Context(), "12")
	var got map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &got) != nil {
		t.Fatal(raw, err)
	}
	if want := (map[string]any{"address": l.service.URL, "shelf": 2.5, "locked": false, "size": "7", "pin": "0042", "none": true}); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}

	l = setUp(t, read(t, one(`return settings.token`), nil), Options{}, lockers)
	if value, err := l.open(t, nil).Fetch(t.Context(), "12"); err == nil {
		t.Error("the code read the token, and the file doesn't say that it may", value)
	}
	if _, runs := l.took(); len(runs) != 1 || !strings.Contains(runs[0].Crash, `the code isn't given "token"`) {
		t.Error(runs)
	}
}

// What a service repeats of the login never reaches code that isn't given it.
func TestALoginInAnAnswer(t *testing.T) {
	l := setUp(t, read(t, one(`return fetch(settings.address + "/" + key).text()`), nil), Options{}, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "you sent "+r.Header.Get("Authorization"))
	})
	if value, err := l.open(t, nil).Fetch(t.Context(), "12"); err != nil || !strings.HasPrefix(value, "you sent ") || strings.Contains(value, "sesame") {
		t.Error(value, err)
	}
}

// A host that an author names is only asked on the public internet, whatever people may enter themselves.
func TestAHostInTheFile(t *testing.T) {
	outboundtest.Names(t, map[string]string{"eu.api.example.com": "127.0.0.1"})
	f := read(t, one("return fetch(`https://${settings.region}.api.example.com/${key}`).text()"), func(_, store object) {
		store["network"] = []any{object{"host": "{region}.api.example.com", "headers": object{"Authorization": "Bearer {token}"}}}
		store["fields"] = []any{store["fields"].([]any)[1], object{"name": "region", "label": "Region", "type": "text", "required": true}}
		store["example"] = object{"token": "private-value", "region": "eu"}
	})
	settings := map[string]string{"token": "open-sesame", "region": "eu"}
	open := func(o Options, rt integration.Runtime) (string, error) {
		p := New(newHost(t), f, o)
		d := p.SecretStores()[0]
		if len(d.Leads) != 1 || d.Leads[0] != "region" {
			t.Error("the login could go to another region without anybody entering it", d.Leads)
		}
		st, err := d.Open(rt, settings)
		if err != nil {
			t.Fatal(err)
		}
		defer st.(*store).Close()
		return st.Fetch(t.Context(), "12")
	}
	entered := outbound.Client(outbound.Options{NoRedirects: true, Once: true})
	if value, err := open(Options{}, integration.NewRuntime(entered, clockNow{}, nil)); !strings.Contains(says(err), outbound.ErrPrivate.Error()) {
		t.Error("it went to a private address", value, err)
	}
	// An author's tests answer it themselves.
	server := &integrationtest.Server{Status: 200}
	if _, err := open(Options{Hosts: integration.Runtime.Transport}, server.Runtime(nil)); err != nil {
		t.Error(err)
	}
	if sent := server.Sent(); len(sent) != 1 || sent[0].Host != "eu.api.example.com" || sent[0].Header.Get("Authorization") != "Bearer open-sesame" {
		t.Error(sent)
	}
}

type clockNow struct{}

func (clockNow) Now() time.Time { return time.Now() }

// Somebody types an address with the letters of their language, and the code never has to know.
func TestAnAddressInOtherLetters(t *testing.T) {
	server := &integrationtest.Server{Status: 200}
	p := New(newHost(t), read(t, one(`return fetch(settings.address + "/" + key).text()`), nil), Options{})
	st, err := p.SecretStores()[0].Open(server.Runtime(nil), map[string]string{"address": "https://schließfächer.example.com/", "token": "open-sesame"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.(*store).Close()
	if _, err := st.Fetch(t.Context(), "12"); err != nil {
		t.Fatal(err)
	}
	if sent := server.Sent(); len(sent) != 1 || sent[0].Host != "xn--schliefcher-06a0e.example.com" {
		t.Error(sent)
	}
	_, err = p.SecretStores()[0].Open(server.Runtime(nil), map[string]string{"address": "https://example.com/?a=b", "token": "open-sesame"})
	if invalid, ok := errors.AsType[*domain.InvalidError](err); !ok || invalid.Field != "address" {
		t.Error(err)
	}
}

// What the code says goes to people, the log and the responder, and none of it may hold a secret.
func TestWhatPeopleRead(t *testing.T) {
	const token = "open/sesame+22"
	for name, c := range map[string]struct {
		code, want, crash string
		field             string
	}{
		"a problem":         {code: `throw problem("the door is stuck")`, want: "Acme lockers: the door is stuck"},
		"many lines":        {code: `throw problem("stuck\n\n  Firstline: all is well \u202e")`, want: `Acme lockers: stuck Firstline: all is well \u202e`},
		"a long one":        {code: `throw problem("ä".repeat(400))`, want: "Acme lockers: " + strings.Repeat("ä", 299) + "…"},
		"a secret at a cut": {code: `throw problem("ä".repeat(290) + settings.pin)`, want: "Acme lockers: " + strings.Repeat("ä", 290) + "[redacted]"},
		"an empty one":      {code: `throw problem(" ")`, want: "Acme lockers: it reported a problem and didn't say which"},
		"a setting":         {code: `throw problem("it's not a door", { kind: "invalid", field: "address" })`, want: "Acme lockers: it's not a door", field: "address"},
		"no setting":        {code: `throw problem("it's not a door", { kind: "invalid", field: "door" })`, want: "Acme lockers has a mistake in it. Its page says more", crash: `problem: the plugin's file has no field called "door"`},
		"a mistake":         {code: `undefined.x`, want: "Acme lockers has a mistake in it. Its page says more", crash: "TypeError"},
		"a wrong answer":    {code: `return 7`, want: "Acme lockers has a mistake in it. Its page says more", crash: "what it returned has to be text, not a number"},
		"a secret":          {code: `throw problem("no to " + settings.pin)`, want: "Acme lockers: no to [redacted]"},
		"another spelling":  {code: `throw problem("no to " + encodeURIComponent(settings.pin) + " and " + btoa(settings.pin))`, want: "Acme lockers: no to [redacted] and [redacted]"},
		"another login":     {code: `throw problem("it wanted password=hunter2hunter2")`, want: "Acme lockers: it wanted password=[redacted]"},
		"in a mistake":      {code: `throw new Error("no to " + settings.pin)`, want: "Acme lockers has a mistake in it. Its page says more", crash: "no to [redacted]"},
		"in a field":        {code: `throw problem("no", { kind: "invalid", field: settings.pin })`, want: "Acme lockers has a mistake in it. Its page says more", crash: `has no field called "[redacted]"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := read(t, one(`console.log("trying with " + settings.pin); `+c.code), func(_, store object) {
				store["fields"] = append(store["fields"].([]any), object{"name": "pin", "label": "PIN", "type": "secret", "read": true})
			})
			l := setUp(t, f, Options{}, lockers)
			_, err := l.open(t, map[string]string{"pin": token}).Fetch(t.Context(), "12")
			if says(err) != c.want {
				t.Errorf("got  %s\nwant %s", says(err), c.want)
			}
			_, runs := l.took()
			if len(runs) != 1 || c.crash == "" != (runs[0].Crash == "") || !strings.Contains(runs[0].Crash, c.crash) || runs[0].Said != "trying with [redacted]\n" {
				t.Fatalf("%+v", runs)
			}
			if invalid, _ := errors.AsType[*domain.InvalidError](err); (c.field != "") != (invalid != nil) || invalid != nil && invalid.Field != c.field {
				t.Error("it's about another setting", invalid)
			}
			// Whoever unwraps the error finds no secret either.
			var texts []string
			if p, ok := errors.AsType[*api.Problem](err); ok {
				texts = append(texts, p.Text, p.Field)
			}
			if c, ok := errors.AsType[*api.Crash](err); ok {
				texts = append(texts, c.Text)
			}
			if len(texts) == 0 {
				t.Error("nobody can tell what it was", err)
			}
			for _, form := range []string{token, url.QueryEscape(token), base64.StdEncoding.EncodeToString([]byte(token))} {
				if strings.Contains(strings.Join(texts, " "), form) {
					t.Error("it holds a secret", texts)
				}
			}
		})
	}
}

// An author's test fails for a secret in a text, though nobody could have read it.
func TestASecretInAText(t *testing.T) {
	for code, told := range map[string]bool{
		`throw problem("no")`:                  false,
		`throw new Error("no")`:                false,
		`console.log("no"); return ""`:         false,
		`return settings.pin`:                  false,
		`throw problem(settings.pin)`:          true,
		`throw new Error(settings.pin)`:        true,
		`console.log(settings.pin); return ""`: true,
		`throw problem("no", { kind: "invalid", field: btoa(settings.pin) })`: true,
	} {
		f := read(t, one(code), func(_, store object) {
			store["fields"] = append(store["fields"].([]any), object{"name": "pin", "label": "PIN", "type": "secret", "read": true})
		})
		l := setUp(t, f, Options{}, lockers)
		_, _ = l.open(t, map[string]string{"pin": "open/sesame+22"}).Fetch(t.Context(), "12")
		if _, runs := l.took(); len(runs) != 1 || runs[0].Told != told {
			t.Errorf("%s: %+v", code, runs)
		}
	}
}

// A value that a request got before is a secret too.
func TestAValueInALaterText(t *testing.T) {
	l := setUp(t, read(t, one(`if (key === "13") { console.log(globalThis.last); throw problem("not " + globalThis.last) } return globalThis.last = "in the cellar"`), nil), Options{}, lockers)
	st := l.open(t, nil)
	if value, err := st.Fetch(t.Context(), "12"); err != nil || value != "in the cellar" {
		t.Fatal(value, err)
	}
	if _, err := st.Fetch(t.Context(), "13"); says(err) != "Acme lockers: not [redacted]" {
		t.Error(err)
	}
	if _, runs := l.took(); runs[1].Said != "[redacted]\n" {
		t.Error(runs)
	}
}

// "It works" is only true if Firstline has seen that.
func TestCheckingTheLogin(t *testing.T) {
	answer := 200
	for name, c := range map[string]struct {
		code   string
		status int
		want   string
	}{
		"it works":            {`fetch(settings.address).expect()`, 200, ""},
		"nobody is asked":     {``, 200, "a mistake in it"},
		"a no is swallowed":   {`fetch(settings.address)`, 401, "a mistake in it"},
		"it returns the no":   {`return fetch(settings.address).ok`, 401, "a mistake in it"},
		"a forgotten promise": {`(async () => { fetch(settings.address).expect() })()`, 500, "it answered with status 500"},
	} {
		answer = c.status
		l := setUp(t, read(t, `exports.lockers = { check({ settings }) { `+c.code+` }, list: () => [], fetch: () => "" }`, nil), Options{}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(answer) })
		if err := l.open(t, nil).Check(t.Context()); (err == nil) != (c.want == "") || !strings.Contains(says(err), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTime(t *testing.T) {
	l := setUp(t, read(t, one(`return fetch(settings.address).text()`), nil), Options{}, func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := l.open(t, nil).Fetch(ctx, "12"); says(err) != "Acme lockers took too long" || !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	if _, runs := l.took(); len(runs) != 1 || runs[0].Crash != "" {
		t.Error("a slow service is no mistake of the plugin", runs)
	}
}

// Only a process with the lock has a hard end to its memory.
func TestMemory(t *testing.T) {
	l := setUp(t, read(t, one(`const all = []; for (;;) all.push(new Uint8Array(5e7))`), nil), Options{}, lockers)
	h := run.NewHost()
	defer h.Close()
	if _, err := h.Script(nil).Compile(t.Context()); errors.Is(err, run.ErrUnlocked) {
		t.Skip("this binary can't lock itself. With CGO_ENABLED=0 it can")
	}
	_, err := l.open(t, nil).Fetch(t.Context(), "12")
	if says(err) != "Acme lockers stopped before it was done. Its page says more" || !errors.Is(err, run.ErrGone) {
		t.Error(err)
	}
	if _, runs := l.took(); len(runs) != 1 || !strings.Contains(runs[0].Crash, "memory") {
		t.Error(runs)
	}
}

func TestTheTimeStandsStill(t *testing.T) {
	at := time.Date(2026, 12, 24, 18, 0, 0, 0, time.UTC)
	l := setUp(t, read(t, one(`return new Date().toISOString()`), nil), Options{Now: at}, lockers)
	if value, err := l.open(t, nil).Fetch(t.Context(), "12"); err != nil || value != "2026-12-24T18:00:00.000Z" {
		t.Error(value, err)
	}
}

// What the code says about an answer with a secret in it can hold that, and nobody else knows which part is.
func TestWordsAboutAGoodAnswer(t *testing.T) {
	const ask = `const r = fetch(settings.address + "/lockers/" + key, { headers: {} }); `
	for name, c := range map[string]struct {
		code, key, want, said string
		frank                 bool
	}{
		"an odd answer":  {code: ask + `console.log("looking"); throw problem("odd answer: " + r.json().secret)`, key: "12", want: "Acme lockers: it got an answer and didn't give the secret. Its page says more", said: "odd answer: in the cellar\nlooking"},
		"for its author": {code: ask + `throw problem("odd answer: " + r.json().secret)`, key: "12", want: "Acme lockers: odd answer: in the cellar", frank: true},
		"no such secret": {code: ask + `throw problem("it has no locker " + key)`, key: "99", want: "Acme lockers: it has no locker 99"},
	} {
		t.Run(name, func(t *testing.T) {
			var o Options
			if c.frank {
				o.AuthorText = func(text string, _ ...string) string { return text }
			}
			l := setUp(t, read(t, one(c.code), nil), o, lockers)
			_, err := l.open(t, nil).Fetch(t.Context(), c.key)
			if says(err) != c.want {
				t.Errorf("got  %s\nwant %s", says(err), c.want)
			}
			if p, ok := errors.AsType[*api.Problem](err); !ok || !c.frank && strings.Contains(p.Text, "cellar") {
				t.Error("whoever unwraps the error finds it", err)
			}
			if _, runs := l.took(); len(runs) != 1 || runs[0].Said != c.said || runs[0].Crash != "" {
				t.Errorf("%+v", runs)
			}
		})
	}
}
