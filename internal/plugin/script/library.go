package script

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/dop251/goja"
	"golang.org/x/text/encoding/unicode"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

const libraryFile = "firstline.js"

//go:embed library.js
var librarySource string

// The server never runs a script, so it doesn't pay for this either.
var library = sync.OnceValue(func() *goja.Program { return goja.MustCompile(libraryFile, librarySource, true) })

// about is what the library is told at the start.
type about struct {
	Settings map[string]any      `json:"settings"`
	Unread   []string            `json:"unread"`
	State    json.RawMessage     `json:"state,omitempty"`
	Names    map[string][]string `json:"names"`
	Now      time.Time           `json:"now,omitzero"`
	Rows     bool                `json:"rows"`
	File     bool                `json:"file"`
}

// library gives the script its globals.
func (s *Session) library(l *loaded) error {
	a := about{
		Settings: map[string]any{}, Unread: []string{}, Now: s.opening.Now, Rows: s.opening.Rows, File: s.opening.File,
		Names: map[string][]string{
			"fetch": api.Options[api.FetchOptions](), "methods": api.ValuesOf[api.FetchOptions]("method"),
			"problem": api.Options[api.ProblemOptions](), "kinds": api.ValuesOf[api.ProblemOptions]("kind"),
			"hashes": api.Hashes, "ciphers": api.Ciphers, "signatures": api.Signatures,
		},
	}
	if s.opening.Settings != nil {
		a.Settings = s.opening.Settings
	}
	if s.opening.Unread != nil {
		a.Unread = s.opening.Unread
	}
	if s.family.State {
		if a.State = s.state; len(a.State) == 0 {
			a.State = json.RawMessage("{}")
		}
	}
	said, err := json.Marshal(a)
	if err != nil {
		return err
	}
	v, err := l.vm.RunProgram(library())
	if err != nil {
		return err
	}
	start, _ := goja.AssertFunction(v)
	if v, err = start(nil, s.native(l), l.vm.ToValue(string(said))); err != nil {
		return err
	}
	made := v.ToObject(l.vm)
	l.context = made.Get("context").ToObject(l.vm)
	l.returned, _ = goja.AssertFunction(made.Get("returned"))
	l.told, _ = goja.AssertFunction(made.Get("told"))
	l.kept, _ = goja.AssertFunction(made.Get("kept"))
	globals := made.Get("globals").ToObject(l.vm)
	for _, name := range globals.Keys() {
		if err := l.vm.Set(name, globals.Get(name)); err != nil {
			return err
		}
	}
	return nil
}

// native is what the library can't do in JavaScript.
func (s *Session) native(l *loaded) *goja.Object {
	vm := l.vm
	array := vm.Get("Uint8Array")
	give := func(b []byte) goja.Value {
		o, err := vm.New(array, vm.ToValue(vm.NewArrayBuffer(b)))
		if err != nil {
			panic(err)
		}
		return o
	}
	// The library hands over nothing but a Uint8Array.
	take := func(v goja.Value) []byte { b, _ := v.Export().([]byte); return b }
	fail := func(err error) goja.Value { panic(vm.NewTypeError(err.Error())) }
	// end is for what only a mistake can cause. Unlike what's thrown, no catch sees it.
	end := func(text string) goja.Value { vm.Interrupt(errors.New(text)); return goja.Undefined() }
	either := func(b []byte, err error) goja.Value {
		if err != nil {
			return fail(err)
		}
		return give(b)
	}
	n := vm.NewObject()
	for name, f := range map[string]any{
		"encode": func(text string) goja.Value { return give([]byte(text)) },
		"decode": func(v goja.Value, fatal bool) goja.Value {
			b := take(v)
			if fatal && !utf8.Valid(b) {
				return fail(errors.New("the bytes aren't text in UTF-8"))
			}
			return vm.ToValue(strings.TrimPrefix(decode(b), "\ufeff"))
		},
		"end":    end,
		"escape": url.QueryEscape,
		"log":    s.log,
		"random": func(n int) goja.Value { b := make([]byte, n); _, _ = rand.Read(b); return give(b) },
		"hash":   func(name string, v goja.Value) goja.Value { return give(sum(name, take(v))) },
		"hmac":   func(name string, k, v goja.Value) goja.Value { return give(mac(name, take(k), take(v))) },
		"encrypt": func(name string, k, iv, v goja.Value) goja.Value {
			return either(encrypt(name, take(k), take(iv), take(v)))
		},
		"decrypt": func(name string, k, iv, v goja.Value) goja.Value {
			return either(decrypt(name, take(k), take(iv), take(v)))
		},
		"sign": func(name string, k, v goja.Value) goja.Value { return either(sign(name, take(k), take(v))) },
		"ask": func(what, said string, body goja.Value) goja.Value {
			if !l.ready {
				return end(what + ": there's nothing to ask while the file is loading. Call it in a function that Firstline calls")
			}
			var raw []byte
			if body != nil && !goja.IsUndefined(body) {
				raw = take(body)
			}
			answer, got, err := s.send(said, raw)
			if s.now.Err() != nil { // there was no answer, and the script mustn't go on as if
				vm.Interrupt(context.Cause(s.now))
			}
			if err != nil { // what's a mistake here is one in the server too
				return end(err.Error())
			}
			return vm.NewArray(answer, give(got))
		},
	} {
		_ = n.Set(name, f)
	}
	return n
}

// send asks the server, and comes back when it has answered or the call is over.
func (s *Session) send(said string, body []byte) (string, []byte, error) {
	var a api.Ask
	if err := json.Unmarshal([]byte(said), &a); err != nil {
		return "", nil, err
	}
	size := len(said)
	if r := a.HTTP; r != nil {
		if r.Size() > api.RequestHeaders {
			return "", nil, errors.New("the address and the headers have more than 64 KB")
		}
		rest, err := json.Marshal(r.Delivers)
		if err != nil {
			return "", nil, err
		}
		size = len(rest) + len(r.File)
	}
	if size > api.RequestHeaders { // whatever is in it, the server ends the process if it's much too large
		return "", nil, errors.New("this has more than 64 KB")
	}
	if len(body) > api.RequestBody {
		return "", nil, errors.New("the body has more than 2 MB")
	}
	answer, got := s.ask(s.now, a, body)
	raw, err := json.Marshal(answer)
	return string(raw), got, err
}

func (s *Session) log(line string) {
	if room := api.LogSize - s.said.Len(); room > 0 {
		s.said.WriteString(cut(line+"\n", room))
	}
}

// decode reads bytes the way a browser does: what isn't UTF-8 becomes a question mark in a diamond,
// one for each piece that can't go on.
func decode(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	text, err := unicode.UTF8.NewDecoder().Bytes(b)
	if err != nil {
		return strings.ToValidUTF8(string(b), "\ufffd")
	}
	return string(text)
}

func random() float64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return float64(binary.LittleEndian.Uint64(b[:])>>11) / (1 << 53)
}
