// Package firstline is for Firstline plugins that are written in Go. A plugin calculates, and asks
// Firstline for requests to the addresses in its file. It has no files, sockets or programs.
//
// Provide what the plugin's file names in an init function, because main never runs, and build with
//
//	GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared -trimpath -ldflags="-s -w" -o main.wasm .
package firstline

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

// Call is one call from Firstline, with what somebody entered for this store, channel or set of tools.
// Nothing in memory is sure to be there at the next one, but for what Remember keeps.
type Call struct {
	settings map[string]any
	unread   []string // secrets that Firstline fills in by itself
	state    json.RawMessage
	kept     json.RawMessage // what's new in state
	body     []byte
}

// NewCall is for tests on the author's own computer. The settings are texts, numbers, true or false by
// the names in the plugin's file, and nil for one that's empty. Set Answer to what the services say.
func NewCall(settings map[string]any) *Call {
	c := &Call{}
	// The way they'd arrive in a module, where every number is a float64.
	if err := json.Unmarshal(encode(settings), &c.settings); err != nil {
		panic(err)
	}
	return c
}

// Text returns a setting that's text, a secret or an address. It's "" if nobody entered one. A name
// that no field has is a mistake, and so is a secret without "read: true".
func (c *Call) Text(name string) string { return setting[string](c, name, "text") }

// Number is Text for a number, and 0 if nobody entered one.
func (c *Call) Number(name string) float64 { return setting[float64](c, name, "a number") }

// Bool is Text for a field that's true or false.
func (c *Call) Bool(name string) bool { return setting[bool](c, name, "true or false") }

func setting[T string | float64 | bool](c *Call, name, what string) (out T) {
	v, ok := c.settings[name]
	switch {
	case !ok && slices.Contains(c.unread, name):
		panic(fmt.Sprintf(`the code isn't given %q. "network" says where Firstline adds it, and with "read: true" the code gets it`, name))
	case !ok:
		panic(fmt.Sprintf("there's no field %q", name))
	case v == nil:
		return out
	}
	if out, ok = v.(T); !ok {
		panic(fmt.Sprintf("the field %q isn't %s", name, what))
	}
	return out
}

// Recall reads what an earlier call remembered into a pointer, and says whether there was anything
// that fits. It can be old or gone at any call, so a token from here may be refused.
func (c *Call) Recall(v any) bool {
	if len(c.state) == 0 || bytes.Equal(c.state, []byte("{}")) {
		return false
	}
	// Something that fits only in part mustn't leave half of it behind.
	into := reflect.ValueOf(v).Elem()
	read := reflect.New(into.Type())
	if json.Unmarshal(c.state, read.Interface()) != nil {
		return false
	}
	into.Set(read.Elem())
	return true
}

// Remember keeps a struct or a map for the next call, up to 64 KB of JSON. It's for a sign-in token, and
// replaces what was there. A source can't remember anything.
func (c *Call) Remember(v any) {
	b := encode(v)
	if b[0] != '{' {
		panic("Remember takes a struct or a map")
	}
	c.state, c.kept = b, b
}

// Log writes a line to the plugin's own page. Firstline keeps up to 64 KB per call.
func Log(a ...any) {
	line := cut(strings.TrimSuffix(fmt.Sprintln(a...), "\n"), 64<<10)
	say(said{Op: "log", Text: &line}, nil)
}

// A whole answer can be too big for the head even before JSON escapes it.
func cut(text string, most int) string {
	if len(text) <= most {
		return text
	}
	for most > 0 && !utf8.RuneStart(text[most]) {
		most--
	}
	return text[:most]
}

// said is what a module can say, by its op. A pointer is for what has to be there when it's empty too.
type said struct {
	Op       string            `json:"op"`
	Method   string            `json:"method,omitempty"`
	URL      *string           `json:"url,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
	Delivers json.RawMessage   `json:"delivers,omitempty"`
	Text     *string           `json:"text,omitempty"`
	State    json.RawMessage   `json:"state,omitempty"`
	Problem  *problem          `json:"problem,omitempty"`
	Crash    string            `json:"crash,omitempty"`
}

// problem is a Problem on its way to Firstline or back.
type problem struct {
	Kind  Kind   `json:"kind,omitempty"`
	Field string `json:"field,omitempty"`
	Text  string `json:"text"`
	Code  int    `json:"code,omitempty"`
	After int64  `json:"after,omitempty"` // seconds
	Ours  bool   `json:"ours,omitempty"`
}

// heard is what Firstline answers.
type heard struct {
	Problem *problem          `json:"problem"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Cookies []string          `json:"cookies"`
	After   int64             `json:"after"` // seconds
}

func readAnswer(raw []byte) (h heard) {
	if err := json.Unmarshal(raw, &h); err != nil {
		panic(err)
	}
	return h
}

// task is what a call begins with.
type task struct {
	Kind     string          `json:"kind"`
	Fn       string          `json:"fn"`
	Kinds    []string        `json:"kinds"`
	Tools    []string        `json:"tools"`
	Settings map[string]any  `json:"settings"`
	Unread   []string        `json:"unread"`
	State    json.RawMessage `json:"state"`
	In       json.RawMessage `json:"in"`
}

type function func(*Call, json.RawMessage) (any, error)

type provider struct {
	functions map[string]function
	tools     []string // nil unless this kind is a set of tools
}

var provided = map[string]provider{}

func provide(kind string, functions map[string]function, tools []string) {
	if _, ok := provided[kind]; ok {
		panic("the kind " + kind + " is provided twice")
	}
	provided[kind] = provider{functions, tools}
}

// got is sorted and comes from a map, so each name occurs once.
func same(got, want []string, kind string) string {
	slices.Sort(want)
	if slices.Equal(got, want) {
		return ""
	}
	what, extra, missing := "kind", "the module provides ", "the module doesn't provide "
	if kind != "" {
		what, extra, missing = "tool", kind+" has tool ", kind+" has no tool "
	}
	for i, name := range want {
		if i > 0 && name == want[i-1] {
			return "this plugin's file has the " + what + " " + name + " twice"
		}
	}
	names := strings.Join(want, ", ")
	if len(want) == 0 {
		names = "none"
	}
	for _, name := range got {
		if _, ok := slices.BinarySearch(want, name); !ok {
			return extra + name + ", and this plugin's file has " + names
		}
	}
	for _, name := range want {
		if _, ok := slices.BinarySearch(got, name); !ok {
			return missing + name + ", and this plugin's file has " + names
		}
	}
	return ""
}

// serve does one call, and returns how it ends.
func serve(head, body []byte) (said, []byte) {
	var t task
	if err := json.Unmarshal(head, &t); err != nil {
		return crash(err.Error())
	}
	if t.Kinds != nil {
		if wrong := same(slices.Sorted(maps.Keys(provided)), t.Kinds, ""); wrong != "" {
			return crash(wrong)
		}
	}
	of, ok := provided[t.Kind]
	if !ok {
		return crash("the module doesn't provide " + t.Kind)
	}
	if t.Tools != nil && of.tools != nil {
		if wrong := same(of.tools, t.Tools, t.Kind); wrong != "" {
			return crash(wrong)
		}
	}
	do, ok := of.functions[t.Fn]
	if !ok {
		return crash(t.Kind + " has no function " + t.Fn)
	}
	c := &Call{settings: t.Settings, unread: t.Unread, state: t.State, body: body}
	out, err := do(c, t.In)
	if p := (*Problem)(nil); errors.As(err, &p) {
		if wrong := p.wrong(); wrong != "" {
			return crash(wrong)
		}
		if text := err.Error(); text != p.Text { // only the problem itself is for people
			Log(text)
		}
		// A token from this call is good for the next one, whatever came after it.
		return said{Op: "done", Problem: p.wire(), State: c.kept}, nil
	}
	if err != nil {
		// Only a direct dial inside the module can return this. Firstline returns a Problem.
		var dial *net.OpError
		if runtime.GOOS == "wasip1" && errors.As(err, &dial) && dial.Op == "dial" {
			return crash("this library uses its own transport. Give it web.Transport{}. " + err.Error())
		}
		return crash(err.Error())
	}
	if out == nil {
		return said{Op: "done", State: c.kept}, nil
	}
	return said{Op: "done", State: c.kept}, encode(out)
}

func crash(text string) (said, []byte) {
	if text == "" {
		text = "it failed with an error that has no text"
	}
	return said{Op: "done", Crash: cut(text, 4<<10)}, nil
}

// encode writes JSON the way JavaScript does. By itself Go makes six characters of each < and &, and an
// alert with a page of HTML in it wouldn't fit any more.
func encode(v any) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		panic(err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}
