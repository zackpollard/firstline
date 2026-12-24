package run

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// An answer can arrive together with the word to stop, and then the code never looks at it. The next
// call mustn't take it for its own: a store would return somebody else's secret.
func TestAnAnswerThatNobodyLookedAt(t *testing.T) {
	in, toChild, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	fromChild, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	child := &child{pipe: newPipe(in, out, nil), role: cage.Script, open: map[uint32]*talk{}}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		for {
			s, err := child.next()
			if err != nil {
				return
			}
			if f, err := child.read(s); err != nil || !child.take(f) {
				return
			}
		}
	}()
	server := newPipe(fromChild, toChild, nil)
	defer func() { toChild.Close(); <-ended; in.Close(); out.Close(); fromChild.Close() }()
	send := func(is kind, call uint32, head any, body string) {
		t.Helper()
		if err := server.send(writeTime, is, 1, call, head, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	hear := func(want kind, call uint32) frame {
		t.Helper()
		s, err := server.next()
		if err != nil || s.kind != want || s.call != call {
			t.Fatalf("%+v %v, want kind %d of call %d", s, err, want, call)
		}
		f, err := server.read(s)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	send(kLoad, 0, nil, `exports.x={check(){},list(){},fetch(_,name){return fetch("https://example.com/"+name).text()}}`)
	hear(kLoaded, 0)
	send(kOpen, 0, api.Opening{Family: "secretStore", Kind: "x"}, "")
	ok := api.Answer{Status: 200}
	for call := uint32(1); call < 400; call += 2 {
		send(kCall, call, calling{Fn: "fetch", In: json.RawMessage(`"old"`)}, "")
		hear(kAsk, call)
		send(kAnswer, call, ok, "old")
		send(kStop, call, nil, "")
		hear(kDone, call)
		next, want := call+1, fmt.Sprint("new ", call)
		send(kCall, next, calling{Fn: "fetch", In: json.RawMessage(`"new"`)}, "")
		hear(kAsk, next)
		send(kAnswer, next, ok, want)
		if f := hear(kDone, next); string(f.body) != `"`+want+`"` {
			t.Fatalf("call %d got %s %s, want %q", next, f.head, f.body, want)
		}
	}
}
