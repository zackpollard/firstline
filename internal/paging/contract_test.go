package paging

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush"
	"github.com/zackpollard/firstline/internal/paging/channels/webpush/pushtest"
)

// The files in apps/contract go with docs/apps.md. The apps for Android and iPhone test against them too,
// so what's checked here is that the server keeps to them, and that they can be read as the document says.

func vectors(t *testing.T, name string, into any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("../../apps/contract", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatal(name, err)
	}
}

// readLink is what an app does with a code.
func readLink(link string) (server, code, problem string) {
	u, err := url.Parse(link)
	if err != nil || !strings.EqualFold(u.Scheme, "firstline") || !strings.EqualFold(u.Host, "pair") {
		return "", "", "not_firstline"
	}
	q := u.Query()
	if q.Get("server") == "" || q.Get("code") == "" {
		return "", "", "incomplete"
	}
	at, err := url.Parse(q.Get("server"))
	if err != nil || at.Scheme != "https" || at.Hostname() == "" || at.User != nil || strings.Trim(at.Path, "/") != "" || at.RawQuery != "" || at.Fragment != "" {
		return "", "", "not_https"
	}
	return "https://" + strings.ToLower(at.Host), q.Get("code"), ""
}

func TestPairingLinks(t *testing.T) {
	var cases []struct{ Name, Link, Server, Code, Error string }
	vectors(t, "pairing-links.json", &cases)
	for _, tc := range cases {
		server, code, problem := readLink(tc.Link)
		if server != tc.Server || code != tc.Code || problem != tc.Error {
			t.Errorf("%s: %q %q %q", tc.Name, server, code, problem)
		}
	}
	each(t, func(f *fixture) {
		made, err := f.s.Channels().StartPairing(f.ctx, f.u.ID)
		must(f.t, err)
		if server, code, problem := readLink(made.Link); server != f.s.d.PublicURL.String() || !strings.HasPrefix(code, "pair_") || problem != "" {
			f.t.Fatal(made.Link)
		}
	})
}

type onScreen struct {
	Title  string  `json:"title"`
	Body   string  `json:"body"`
	URL    *string `json:"url"`
	Ack    *string `json:"ackUrl"`
	Report *string `json:"arrivedUrl"`
	SentAt *string `json:"sentAt"`
	Urgent bool    `json:"urgent"`
	Loud   bool    `json:"loud"`
	Final  bool    `json:"final"`
}

// readMessage is what an app does with a message once it's unsealed.
func readMessage(text string) onScreen {
	var m map[string]any
	_ = json.Unmarshal([]byte(text), &m) // what isn't an object has no title either
	title, _ := m["title"].(string)
	if title == "" {
		return onScreen{Title: "Firstline needs you", Body: "Open it to see why.", Loud: true}
	}
	link := func(field string) *string {
		if v, _ := m[field].(string); strings.HasPrefix(v, "https://") {
			return &v
		}
		return nil
	}
	v := onScreen{Title: title, URL: link("url"), Ack: link("ackUrl"), Report: link("arrivedUrl"), Loud: true}
	v.Body, _ = m["body"].(string)
	v.Urgent, _ = m["urgent"].(bool)
	v.Final, _ = m["final"].(bool)
	if loud, ok := m["loud"].(bool); ok {
		v.Loud = loud
	}
	if at, _ := m["sentAt"].(string); at != "" {
		if _, err := time.Parse(time.RFC3339, at); err == nil {
			v.SentAt = &at
		}
	}
	return v
}

type message struct {
	Name, Text string
	Shows      onScreen
}

func TestMessagesForApps(t *testing.T) {
	var cases []message
	vectors(t, "messages.json", &cases)
	for _, tc := range cases {
		if got := readMessage(tc.Text); !reflect.DeepEqual(got, tc.Shows) {
			t.Errorf("%s: %+v", tc.Name, got)
		}
	}
	// Every field that the server sends is in the first example.
	var example map[string]any
	if err := json.Unmarshal([]byte(cases[0].Text), &example); err != nil {
		t.Fatal(err)
	}
	each(t, func(f *fixture) {
		p := f.phone()
		p.pair(f.u)
		f.request(true)
		f.tick()
		for name, value := range p.last() {
			if reflect.TypeOf(value) != reflect.TypeOf(example[name]) {
				f.t.Errorf("%s isn't in the contract", name)
			}
		}
		if len(p.last()) != len(example) {
			f.t.Error(p.last())
		}
		// What isn't a page looks like its example too, but for the links, the time and who it's for.
		same := func(name string) {
			f.t.Helper()
			at := slices.IndexFunc(cases, func(c message) bool { return c.Name == name })
			var want map[string]any
			must(f.t, json.Unmarshal([]byte(cases[at].Text), &want))
			got := p.last()
			for _, field := range []string{"arrivedUrl", "sentAt", "body"} {
				if (got[field] == nil) != (want[field] == nil) {
					f.t.Error(name, field, got[field])
				}
				delete(got, field)
				delete(want, field)
			}
			if !reflect.DeepEqual(got, want) {
				f.t.Errorf("%s:\n got %v\nwant %v", name, got, want)
			}
		}
		p.ask("POST", "/device/test", "", 200)
		same("a test")
		f.clk.Set(instant(f.t, "2026-12-24T12:00:00Z"))
		f.signIn(f.u, onPhone, 85, 0)
		f.notices()
		same("a word about somebody's own phone, which needs no answer")
	})
}

// sealed is a message as a push service brings it, with the keys of the phone it's for.
type sealed struct {
	Name    string  `json:"name"`
	Private string  `json:"private"`
	Public  string  `json:"public"`
	Auth    string  `json:"auth"`
	Sealed  string  `json:"sealed"`
	Text    *string `json:"text"`
}

func TestSealedMessages(t *testing.T) {
	var cases []sealed
	vectors(t, "sealed.json", &cases)
	opened := 0
	for _, tc := range cases {
		p, err := pushtest.With(tc.Private, tc.Auth)
		must(t, err)
		if base64.RawURLEncoding.EncodeToString(p.Private.PublicKey().Bytes()) != tc.Public {
			t.Fatal(tc.Name, "the keys don't belong together")
		}
		body, err := base64.RawURLEncoding.DecodeString(tc.Sealed)
		must(t, err)
		text, err := p.Open(body)
		if tc.Text == nil {
			if err == nil {
				t.Errorf("%s: it opens: %s", tc.Name, text)
			}
			continue
		}
		if err != nil || string(text) != *tc.Text {
			t.Errorf("%s: %q %v", tc.Name, text, err)
		}
		if strings.Contains(tc.Name, "Firstline") {
			opened++
			if len(body) != webpush.Sealed {
				t.Errorf("%s has %d bytes", tc.Name, len(body))
			}
		}
	}
	if opened < 2 {
		t.Error("no examples from Firstline itself")
	}
}

// answered is an answer to an app. What the app does then is in the document.
type answered struct {
	Name    string
	Request string
	Status  int
	Body    map[string]any
	Text    *string
	Does    string
}

func TestAnswersToApps(t *testing.T) {
	var file struct{ Answers []answered }
	vectors(t, "answers.json", &file)
	each(t, func(f *fixture) {
		t, p := f.t, f.phone()
		mux := http.NewServeMux()
		mux.Handle("/ack/", f.s.AckHandler())
		mux.Handle("/device/", f.s.DeviceHandler())
		seen := map[string]bool{}
		// ask compares the server's answer with the one in the file, but for keys and hashes.
		ask := func(name string, address any, body string) (got map[string]any) {
			t.Helper()
			at := slices.IndexFunc(file.Answers, func(a answered) bool { return a.Name == name })
			if at < 0 {
				t.Fatal("not in answers.json:", name)
			}
			want := file.Answers[at]
			seen[name] = true
			method, path, _ := strings.Cut(want.Request, " ")
			if address != nil {
				path = strings.TrimPrefix(address.(string), "https://firstline.example")
			}
			r := httptest.NewRequest(method, path, strings.NewReader(body))
			r.Header.Set("Accept", "application/json")
			r.Header.Set("Authorization", "Bearer "+p.key)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			if w.Code != want.Status || want.Text != nil && w.Body.String() != *want.Text {
				t.Fatalf("%s: got %d and want %d: %s", name, w.Code, want.Status, w.Body)
			}
			if want.Body == nil {
				return nil
			}
			must(t, json.Unmarshal(w.Body.Bytes(), &got))
			for field, example := range want.Body {
				if text, _ := example.(string); field == "url" {
					want.Body[field] = strings.Replace(text, ".example.com", ".example", 1)
				}
				if slices.Contains([]string{"key", "pushKey", "endpointHash"}, field) && got[field] != "" {
					want.Body[field] = got[field]
				}
			}
			if !reflect.DeepEqual(got, want.Body) {
				t.Errorf("%s:\n got %v\nwant %v", name, got, want.Body)
			}
			if w.Code == http.StatusTooManyRequests && w.Header().Get("Retry-After") != "60" {
				t.Error("it doesn't say when to try again")
			}
			return got
		}
		request := func(code string) string {
			return fmt.Sprintf(`{"v":1,"code":%q,"name":"Pixel 9","platform":"android","version":"1.0","subscription":%s}`, code, p.subscription("/first"))
		}

		ask("about the server", nil, "")
		ask("a code that was used or is too old", nil, request("pair_x"))
		ask("something the server can't use", nil, `{"code":"x"}`)
		p.key = ask("paired", nil, request(p.code(f.u)))["key"].(string)
		for _, name := range []string{"how the channel is", "the server sends to another address than this phone's", "the server has another push key"} {
			ask(name, nil, "")
		}
		ask("a test on its way", nil, "")
		ask("the test arrived", p.last()["arrivedUrl"], "")
		p.answers(500)
		ask("a test that didn't go out", nil, "")
		ask("the last message didn't go out", nil, "")
		p.answers(410)
		p.ask("POST", "/device/test", "", 502)
		ask("the push address is gone", nil, "")
		p.answers(201)
		ask("a new push address", nil, fmt.Sprintf(`{"v":1,"subscription":%s}`, p.subscription("/second")))

		list, err := f.s.Channels().ForUser(f.ctx, f.u.ID)
		must(t, err)
		for _, on := range []bool{false, true} {
			list[0].Enabled = on
			_, err := f.s.Channels().Update(f.ctx, domain.System, list[0], nil)
			must(t, err)
			if !on {
				ask("its owner switched it off", nil, "")
			}
		}

		f.request(true)
		f.tick()
		m := p.last()
		ask("the page arrived", m["arrivedUrl"], "")
		ask("the page still waits", m["ackUrl"], "")
		ask("not while a page waits", nil, "")
		ask("acknowledged", m["ackUrl"], "")
		f.request(true)
		ask("too late to acknowledge", m["ackUrl"], "")
		ask("a link that never was", nil, "")
		ask("nothing by that name arrived", nil, "")
		f.ack(f.latest(), f.u)
		ask("unpaired", nil, "")
		ask("a phone that isn't paired any more", nil, "")
		f.mergeInto(f.keeper())
		ask("its incident was merged into another", m["ackUrl"], "")
		for f.s.asked.Allow(f.clk.Now(), "192.0.2.1:1234", guessLimit) { //nolint:revive // only counts
		}
		ask("too often", nil, "")
		for _, a := range file.Answers {
			if !seen[a.Name] && !strings.HasPrefix(a.Name, "not from ") {
				t.Error("nothing checks", a.Name)
			}
		}
	})
}

// next is what an app does with an answer.
func next(a answered, endpoint, pushKey string) string {
	ack, arrived := strings.Contains(a.Request, " /ack/"), strings.HasSuffix(a.Request, "/arrived")
	word, _ := a.Body["error"].(string)
	_, hasMessage := a.Body["message"].(string)
	switch {
	case arrived && a.Status == http.StatusNoContent:
		return "go_on"
	case arrived && a.Status >= 400 && a.Status < 500 && a.Status != http.StatusTooManyRequests:
		return "stop"
	case arrived:
		return "again"
	case a.Status >= 200 && a.Status < 300:
		return good(a, ack, endpoint, pushKey)
	case word == "" || !hasMessage:
		return "again" // it isn't from Firstline
	case word == "unpaired":
		return "unpaired"
	case word == "ended":
		return "ended"
	case word == "push":
		return "show"
	case a.Status == http.StatusTooManyRequests, a.Status >= 500, a.Status == http.StatusConflict && !strings.HasPrefix(a.Request, "DELETE"):
		return "again"
	}
	return "show"
}

func good(a answered, ack bool, endpoint, pushKey string) string {
	has := func(field string) bool { _, ok := a.Body[field].(string); return ok }
	switch {
	case ack && !has("status"):
		return "again"
	case ack && a.Body["status"] == "acknowledged":
		return "acknowledged"
	case ack:
		return "waiting"
	case a.Request == "DELETE /device/channel" && a.Body != nil:
		return "go_on"
	case !has("pushKey"):
		return "again"
	case a.Request == "GET /device/server":
		return "go_on"
	case !has("endpointHash") || a.Body["enabled"] == nil || a.Request == "POST /device/pair" && !has("key"):
		return "again"
	case a.Body["problem"] != "" || a.Body["pushKey"] != pushKey || a.Body["endpointHash"] != id.Hash(endpoint):
		return "renew"
	case a.Body["enabled"] == false:
		return "off"
	}
	return "go_on"
}

// The rules in the document lead to what the file says.
func TestWhatAppsDoWithAnswers(t *testing.T) {
	var file struct {
		Phone   struct{ Endpoint, PushKey string }
		Answers []answered
	}
	vectors(t, "answers.json", &file)
	for _, a := range file.Answers {
		if got := next(a, file.Phone.Endpoint, file.Phone.PushKey); got != a.Does {
			t.Errorf("%s: %s instead of %s", a.Name, got, a.Does)
		}
	}
}
