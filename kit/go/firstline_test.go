package firstline

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// panics returns what a function panicked with, which is the text of a crash.
func panics(f func()) (text string) {
	defer func() {
		if r := recover(); r != nil {
			text = fmt.Sprint(r)
		}
	}()
	f()
	return ""
}

func TestSettings(t *testing.T) {
	c := NewCall(map[string]any{"address": "https://example.com", "port": 8080, "loud": true, "empty": nil})
	c.unread = []string{"token"}
	if c.Text("address") != "https://example.com" || c.Number("port") != 8080 || !c.Bool("loud") {
		t.Error(c.settings)
	}
	if c.Text("empty") != "" || c.Number("empty") != 0 || c.Bool("empty") {
		t.Error("one that's empty has a value")
	}
	for text, f := range map[string]func(){
		`there's no field "house"`:             func() { c.Text("house") },
		`the code isn't given "token"`:         func() { c.Text("token") },
		`the field "port" isn't text`:          func() { c.Text("port") },
		`the field "address" isn't a number`:   func() { c.Number("address") },
		`the field "port" isn't true or false`: func() { c.Bool("port") },
	} {
		if got := panics(f); !strings.HasPrefix(got, text) {
			t.Errorf("%q, and not %q", got, text)
		}
	}
}

func TestStateFitsOrIsNothing(t *testing.T) {
	type kept struct {
		Token string `json:"token"`
		Until int    `json:"until"`
	}
	c := NewCall(nil)
	k := kept{Token: "mine"}
	for _, state := range []string{"", "{}", `{"token":"theirs","until":"later"}`, `"text"`} {
		c.state = json.RawMessage(state)
		if c.Recall(&k) || k.Token != "mine" {
			t.Errorf("%s: %+v", state, k)
		}
	}
	c.Remember(kept{"new", 7})
	if !c.Recall(&k) || k != (kept{"new", 7}) || string(c.kept) != `{"token":"new","until":7}` {
		t.Error(k, string(c.kept))
	}
	for _, v := range []any{"text", 7, nil, []string{"a"}} {
		if panics(func() { c.Remember(v) }) == "" {
			t.Errorf("it remembered %v", v)
		}
	}
}

// A call that ends with a problem keeps its token, and one with a mistake in it says which.
func TestHowACallEnds(t *testing.T) {
	provide("x", map[string]function{"fn": nil}, nil)
	defer delete(provided, "x")
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, `{"op":"done","state":{}} "<ok>"`},
		{Say("it has %d", 7), `{"op":"done","state":{},"problem":{"text":"it has 7"}} `},
		{fmt.Errorf("while opening: %w", Say("no")), `{"op":"done","state":{},"problem":{"text":"no"}} `},
		{&Problem{Kind: Invalid, Field: "key", Text: "no"}, `{"op":"done","state":{},"problem":{"kind":"invalid","field":"key","text":"no"}} `},
		{&Problem{Kind: Status, Code: 429, After: 1001 * time.Millisecond, Text: "no"}, `{"op":"done","state":{},"problem":{"kind":"status","text":"no","code":429,"after":2}} `},
		{&Problem{Kind: Status, Code: 999, After: 48 * time.Hour, Text: "no"}, `{"op":"done","state":{},"problem":{"kind":"status","text":"no","code":999,"after":86400}} `},
		{&Problem{Kind: Timeout, Text: "no", ours: true}, `{"op":"done","state":{},"problem":{"kind":"timeout","text":"no","ours":true}} `},
		{errors.New("broken"), `{"op":"done","crash":"broken"} `},
		{errors.New(""), `{"op":"done","crash":"it failed with an error that has no text"} `},
		{Say(""), `{"op":"done","crash":"a problem needs a text"} `},
		{&Problem{Kind: "odd", Text: "no"}, `can't have the kind \"odd\"`},
		{&Problem{Kind: Timeout, Text: "no"}, `can't have the kind \"timeout\"`},
		{&Problem{Kind: Invalid, Text: "no"}, "needs Field"},
		{&Problem{Field: "key", Text: "no"}, "no other kind has one"},
		{&Problem{Kind: Status, Text: "no"}, "needs Code"},
		{&Problem{Kind: Refused, Code: 403, Text: "no"}, "no other kind has one"},
		{&Problem{Kind: Status, Code: 42, Text: "no"}, "a status such as 429"},
		{&Problem{Kind: Refused, After: time.Second, Text: "no"}, "only the kind status"},
		{&Problem{Kind: Status, Code: 429, After: -time.Second, Text: "no"}, "how long to wait"},
	} {
		provided["x"].functions["fn"] = func(call *Call, _ json.RawMessage) (any, error) {
			call.Remember(struct{}{})
			return "<ok>", c.err
		}
		s, body := serve([]byte(`{"kind":"x","fn":"fn","settings":{},"later":7}`), nil) // later is from a newer Firstline
		if got := string(encode(s)) + " " + string(body); got != c.want && (strings.HasPrefix(c.want, "{") || !strings.Contains(got, c.want)) {
			t.Errorf("%v: %s", c.err, got)
		}
	}
}

// The store key is a string, so only the head around it can grow.
func TestNewerFirstline(t *testing.T) {
	provide("x", map[string]function{
		"send":  taking(func(_ *Call, p Page) (any, error) { return p.ID, nil }),
		"parse": taking(func(_ *Call, m Message) (any, error) { return m.Headers["id"], nil }),
		"fetch": taking(func(_ *Call, key string) (any, error) { return key, nil }),
	}, nil)
	defer delete(provided, "x")
	for fn, in := range map[string]string{
		"send":  `{"id":"a","later":7}`,
		"parse": `{"headers":{"id":"a"},"later":7}`,
		"fetch": `"a"`,
	} {
		head := fmt.Sprintf(`{"kind":"x","fn":%q,"in":%s,"later":7}`, fn, in)
		if s, out := serve([]byte(head), nil); string(out) != `"a"` {
			t.Error(fn, s.Crash, string(out))
		}
	}
	if h := readAnswer([]byte(`{"status":201,"later":7}`)); h.Status != 201 {
		t.Error(h)
	}
	if h := readAnswer([]byte(`{"problem":{"text":"no","later":7}}`)); h.Problem == nil || h.Problem.Text != "no" {
		t.Error(h)
	}
}

func TestJSONFromAService(t *testing.T) {
	for _, body := range []string{"{\"name\":\"K\xf6ln\"}", "\ufeff" + `{"name":"K�ln"}`} {
		r := Response{Body: []byte(body)}
		var got struct{ Name string }
		if err := r.JSON(&got); err != nil || got.Name != "K�ln" || string(r.Body) != body {
			t.Error(got, err)
		}
	}
}

type bytesOnly struct{ SecretStore }

func (bytesOnly) Fetch(*Call, string) (string, error) { return "a\xff", nil }

// JSON would make another secret of it, and nobody would know why it doesn't work.
func TestASecretThatIsntText(t *testing.T) {
	ProvideSecretStore("bytes", bytesOnly{})
	defer delete(provided, "bytes")
	s, body := serve([]byte(`{"kind":"bytes","fn":"fetch","in":"a"}`), nil)
	if got := string(encode(s)); got != `{"op":"done","problem":{"text":"this secret isn't text","ours":true}}` || body != nil {
		t.Error(got, string(body))
	}
}

func TestASourceRemembersNothing(t *testing.T) {
	ProvideSource("x", forgetful{})
	defer delete(provided, "x")
	if s, _ := serve([]byte(`{"kind":"x","fn":"parse","settings":{},"in":{"headers":{}}}`), []byte("a message")); s.Crash != "a source can't remember anything" {
		t.Errorf("%+v", s)
	}
}

type forgetful struct{}

func (forgetful) Parse(c *Call, _ Message) ([]Signal, error) {
	c.Remember(map[string]int{"n": 1})
	return nil, nil
}

func TestFetch(t *testing.T) {
	defer func() { Answer = nil }()
	if got := panics(func() { Fetch("https://example.com") }); !strings.Contains(got, "Set firstline.Answer") {
		t.Error(got)
	}
	var asked Request
	Answer = func(_ string, r Request) Response {
		asked = r
		return Response{Status: 503, Headers: map[string]string{"X-Request-Id": "7"}, After: 90 * time.Second, Body: []byte{0xff}}
	}
	for want, r := range map[string]Request{
		`GET map[] ""`:   {},
		`POST map[] "x"`: {Body: []byte("x")},
		`POST map[] ""`:  {Body: []byte{}},
		`HEAD map[] ""`:  {Method: "HEAD"},
		`POST map[Content-Type:application/json] "{\"a\":\"<\"}"`: {JSON: map[string]string{"a": "<"}},
		`PUT map[content-type:text/x-json] "[]"`:                  {Method: "PUT", JSON: []int{}, Headers: map[string]string{"content-type": "text/x-json"}},
	} {
		Fetch("https://example.com", r)
		if got := fmt.Sprintf("%s %v %q", asked.Method, asked.Headers, asked.Body); got != want {
			t.Errorf("%s, and not %s", got, want)
		}
	}
	r := Fetch("https://example.com")
	if r.OK() || r.Header("X-REQUEST-ID") != "7" || r.After != 90*time.Second {
		t.Errorf("%+v", r)
	}
	for want, say := range map[string][]Or{
		"it answered with status 503": {{404: "gone"}},
		"it's down":                   {{503: "it's down", AnyOther: "odd"}},
		"odd":                         {{404: "gone", AnyOther: "odd"}},
		"later":                       {{503: "it's down"}, {503: "later", AnyOther: "odd"}},
	} {
		var p *Problem
		if !errors.As(r.Expect(say...).Err, &p) || p.Text != want || p.Kind != Status || p.Code != 503 || p.After != 90*time.Second || !p.ours {
			t.Errorf("%+v", p)
		}
	}
	if r.Err != nil {
		t.Error("Expect changed the answer itself")
	}
	if _, err := r.Text(); err == nil || err.Error() != "its answer isn't text" {
		t.Error(err)
	}
	Answer = func(string, Request) Response {
		return Response{Err: &Problem{Kind: Timeout, Text: "it took too long"}}
	}
	r = Fetch("https://example.com")
	var p *Problem
	if !errors.As(r.Expect(Or{AnyOther: "odd"}).JSON(nil), &p) || p.Kind != Timeout || p.wrong() != "" || r.OK() {
		t.Errorf("%+v", p)
	}
	for _, f := range []func(){
		func() { Fetch("https://example.com", Request{}, Request{}) },
		func() { Fetch("https://example.com", Request{Body: []byte("x"), JSON: "x"}) },
	} {
		if panics(f) == "" {
			t.Error("a mistake went through")
		}
	}
}

// Another shape is the author's mistake, and no JSON at all is the service's.
func TestJSONOfAnotherShape(t *testing.T) {
	for body, says := range map[string]string{`{"n":1}`: "", `{"n":"1"}`: "cannot unmarshal", `[]`: "cannot unmarshal", `<html>`: "its answer isn't JSON", ``: "its answer isn't JSON", `{"n":"1"} x`: "its answer isn't JSON"} {
		err := (&Response{Status: 200, Body: []byte(body)}).JSON(&struct{ N int }{})
		var p *Problem
		problem := errors.As(err, &p)
		if (err != nil) != (says != "") || err != nil && !strings.Contains(err.Error(), says) || problem != (says == "its answer isn't JSON") || problem && p.Kind != Uncertain {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestAYes(t *testing.T) {
	if got := Holds(map[string]any{"code": 0, "at": map[string]any{"a": nil}}).json; got != `{"json":{"at":{"a":null},"code":0}}` {
		t.Error(got)
	}
	for _, v := range []map[string]any{nil, {}, {"a": []int{1}}, {"a": map[string]any{"b": []string{}}}, {"a": func() {}}} {
		if panics(func() { Holds(v) }) == "" {
			t.Errorf("%v is no yes", v)
		}
	}
}

// Every kind has a shape that Firstline takes, and a name is taken once.
func TestProvide(t *testing.T) {
	ProvideTools("x", func(*Call) error { return nil }, map[string]Tool{"open": Taking(func(_ *Call, in struct{ Door int }) (any, error) { return in.Door, nil })})
	defer delete(provided, "x")
	if got := panics(func() { ProvideSource("x", forgetful{}) }); !strings.Contains(got, "provided twice") {
		t.Error(got)
	}
	var names []string
	for name := range provided["x"].functions {
		names = append(names, name)
	}
	slices.Sort(names)
	if !reflect.DeepEqual(names, []string{"check", "tools.open"}) {
		t.Error(names)
	}
	if _, body := serve([]byte(`{"kind":"x","fn":"tools.open","settings":{},"in":{"door":7}}`), nil); string(body) != "7" {
		t.Error(string(body))
	}
	for _, head := range []string{`{`, `{"kind":"y","fn":"check"}`, `{"kind":"x","fn":"tools.shut"}`, `{"kind":"x","fn":"tools.open","in":[]}`} {
		if s, _ := serve([]byte(head), nil); s.Crash == "" {
			t.Errorf("%s: %+v", head, s)
		}
	}
}

func TestNames(t *testing.T) {
	ProvideChannel("ring", nil)
	ProvideTools("doors", func(*Call) error { return nil }, map[string]Tool{"text": nil, "open": nil})
	ProvideTools("empty", nil, nil)
	defer clear(provided)
	for head, want := range map[string]string{
		`{"kind":"doors","fn":"check"}`: "",
		`{"kind":"doors","fn":"check","kinds":["ring","empty","doors"],"tools":["text","open"]}`: "",
		`{"kind":"doors","fn":"check","kinds":["ring"]}`:                                         "the module provides doors, and this plugin's file has ring",
		`{"kind":"doors","fn":"check","kinds":["ring","empty","doors","garage"]}`:                "the module doesn't provide garage, and this plugin's file has doors, empty, garage, ring",
		`{"kind":"doors","fn":"check","tools":[]}`:                                               "doors has tool open, and this plugin's file has none",
		`{"kind":"doors","fn":"check","tools":["text"]}`:                                         "doors has tool open, and this plugin's file has text",
		`{"kind":"doors","fn":"check","tools":["text","open","lock"]}`:                           "doors has no tool lock, and this plugin's file has lock, open, text",
		`{"kind":"empty","fn":"check","tools":["text","open"]}`:                                  "empty has no tool open, and this plugin's file has open, text",
		`{"kind":"doors","fn":"check","tools":["text","open","text"]}`:                           "this plugin's file has the tool text twice",
		`{"kind":"doors","fn":"check","kinds":["ring","empty","doors","ring"]}`:                  "this plugin's file has the kind ring twice",
		`{"kind":"ring","fn":"check","tools":["open"]}`:                                          "ring has no function check",
	} {
		if s, _ := serve([]byte(head), nil); s.Crash != want {
			t.Errorf("%s: got %q, want %q", head, s.Crash, want)
		}
	}
}
