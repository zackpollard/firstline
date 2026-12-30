package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// A session does one call at a time, and whoever comes meanwhile waits on their own time.
func TestASessionThatIsBusy(t *testing.T) {
	c := caller{t, newGate(t)}
	s := plugin(t, both).Open(with(aStore, c.g.scope.Settings["address"]))
	first := make(chan error, 1)
	go func() {
		_, err := s.Do(t.Context(), Call{Fn: "fetch", In: "slow", Scope: fresh(c.g.scope)})
		first <- err
	}()
	c.arrives("slow")
	at := time.Now()
	if _, err := s.Do(limit(t, 100*time.Millisecond), Call{Fn: "list"}); !errors.Is(err, context.DeadlineExceeded) || time.Since(at) > 2*time.Second {
		t.Errorf("%v after %v", err, time.Since(at))
	}
	at = time.Now()
	if state, said := s.State(), s.Said(); time.Since(at) > time.Second {
		t.Errorf("%s and %q after %v", state, said, time.Since(at))
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
		t.Error("it was closed under a call")
	case <-time.After(never):
	}
	c.g.let("slow")
	c.ends(first)
	select {
	case <-closed:
	case <-time.After(soon):
		t.Error("it isn't closed after the call")
	}
}

// What a session holds in the process goes with it. Ten megabytes each would soon be too much.
func TestAClosedSessionLeavesNothing(t *testing.T) {
	p, o := tools(t, map[string]string{"a": `globalThis.mine=new Uint8Array(1e7).fill(1);return 1`})
	for n := range 40 {
		if out, err := once(t.Context(), p, o, Call{Fn: "tools.a"}); out != "1" {
			t.Fatal(n, says(err))
		}
	}
	if n := started(p); n != 1 {
		t.Errorf("%d children started", n)
	}
}

// The answer of a process that ended right after it counts.
func TestTheLastWords(t *testing.T) {
	s := plugin(t, both).Open(aStore)
	for range 200 { // both are there, and Go takes either
		gone := make(chan struct{})
		close(gone)
		s.pr = &process{gone: gone}
		call := newTurn(1)
		call.in <- frame{kind: kDone, head: []byte(`{}`), body: []byte(`"yes"`)}
		if out, err := s.talk(t.Context(), t.Context(), call, nil); string(out) != `"yes"` || err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	s.pr = nil
}

// If the code of a page runs a second time in one attempt, both have the code's part together, and what's
// left for the page's plain form stays.
func TestTwoRunsInOnePart(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			time.Sleep(500 * time.Millisecond)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		<-r.Context().Done()
	})
	p := plugin(t, `exports.ring={send({settings,state}){fetch(settings.address+(state.token?"/old":"/new")).expect();return {}}}`)
	o := with(api.Opening{Family: "channel", Kind: "ring", State: []byte(`{"token":"old"}`)}, scope.Settings["address"])
	at := time.Now()
	until := at.Add(1500 * time.Millisecond)
	first := fresh(scope)
	if _, err := once(limit(t, 30*time.Second), p, o, Call{Fn: "send", In: api.Page{}, Scope: first, Until: until}); first.Report().Last != http.StatusUnauthorized {
		t.Fatal(says(err))
	}
	o.State = nil
	_, err := once(limit(t, 30*time.Second), p, o, Call{Fn: "send", In: api.Page{}, Scope: fresh(scope), Until: until})
	if took := time.Since(at); !errors.Is(err, context.DeadlineExceeded) || took < time.Until(until) || took > 1500*time.Millisecond+grace+2*time.Second {
		t.Errorf("%s after %v", says(err), took)
	}
}

// What the table of families says holds, whatever the caller hands in.
func TestWhatAFamilyDoesNotHave(t *testing.T) {
	scope, _ := serving(t, func(http.ResponseWriter, *http.Request) { t.Error("a source sent a request") })
	p := plugin(t, `exports.home={parse(_,{body}){if(body.startsWith("http"))fetch(body);return [{key:String(body.length),state:"ok"}]}}`)
	o := api.Opening{Family: "source", Kind: "home"}
	if _, err := once(t.Context(), p, o, Call{Fn: "parse", In: struct{}{}, Text: []byte(scope.Settings["address"]), Scope: fresh(scope)}); says(err) != "crash: fetch: this family can't send requests" {
		t.Error(says(err))
	}
	for size, want := range map[int]string{api.MessageSize: fmt.Sprintf(`[{"key":"%d","state":"ok"}]`, api.MessageSize), api.MessageSize + 1: "error: the message has more than 1 MB"} {
		if out, err := once(t.Context(), p, o, Call{Fn: "parse", In: struct{}{}, Text: []byte(strings.Repeat("x", size))}); out+says(err) != want {
			t.Errorf("%d bytes: %s %s", size, out, says(err))
		}
	}
}
