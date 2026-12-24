package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// peak runs something and returns how much memory this process got from the system meanwhile, in MB.
func peak(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return (after.Sys - before.Sys) >> 20
}

// These talk to the server in the place of a plugin's process, and don't keep to the order. Each
// loses its process and its call, and the server neither waits nor grows.
func TestLies(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
		fmt.Fprint(w, "{}")
	})
	address := scope.Settings["address"]
	for how, want := range map[string]error{
		"many-hellos": ErrGone, "big-hello": ErrGone, "early=" + address: ErrGone,
		"huge-ask": ErrGone, "huge-head": ErrGone, "queue=" + address: ErrGone, "deep": ErrGone,
		"strange": ErrGone, "number": ErrGone, "garbage": ErrGone, "closed": ErrGone,
		"half": context.DeadlineExceeded, "sticky=" + address: context.DeadlineExceeded,
		"mute": context.DeadlineExceeded, "deaf": context.DeadlineExceeded,
	} {
		t.Run(strings.Split(how, "=")[0], func(t *testing.T) {
			p := attacker(t, "lie", how).Plugin(cage.Script, []byte("code"))
			o := api.Opening{Family: "tools", Kind: "x"}
			// One that ends is noticed at once, and one that says nothing only by the time.
			most := 10 * time.Second
			if errors.Is(want, context.DeadlineExceeded) {
				most = 1500 * time.Millisecond
			}
			at := time.Now()
			var err error
			grew := peak(func() {
				_, err = once(limit(t, most), p, o, Call{Fn: "check", Scope: fresh(scope), Text: make([]byte, 1<<20)})
			})
			took := time.Since(at)
			if !errors.Is(err, want) || took > most+grace+time.Second {
				t.Errorf("%v after %v, want %v", err, took, want)
			}
			if grew > 40 {
				t.Errorf("the server took %d MB", grew)
			}
		})
	}
}

// A process that never says that it's ready has 5 seconds, although its caller would wait for longer.
func TestAChildThatNeverStarts(t *testing.T) {
	t.Parallel()
	at := time.Now()
	_, err := once(limit(t, 30*time.Second), attacker(t, "lie", "mute").Plugin(cage.Script, nil), api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check"})
	if took := time.Since(at); !errors.Is(err, ErrGone) || took < startTime || took > 15*time.Second {
		t.Errorf("%v after %v", err, took)
	}
}

// An answer belongs to the question before it, and to nobody else's.
func TestAnswersThatNobodyAskedFor(t *testing.T) {
	var posts atomic.Int64
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		fmt.Fprint(w, "{}")
	})
	o := api.Opening{Family: "tools", Kind: "x"}
	do := func(s *Session) (string, error) {
		out, err := s.Do(limit(t, 3*time.Second), Call{Fn: "check", Scope: fresh(scope)})
		return string(out), err
	}
	for _, how := range []string{"twice", "between=" + scope.Settings["address"], "flood"} {
		p := attacker(t, "lie", how).Plugin(cage.Script, []byte("code"))
		s := p.Open(o)
		first, err := do(s)
		if err != nil {
			t.Fatal(how, says(err))
		}
		time.Sleep(100 * time.Millisecond)
		// The process is gone by now, so the same question gets the same first answer again.
		if again, err := do(s); err != nil || again != first {
			t.Errorf("%s: %s, and then %s %s", how, first, again, says(err))
		}
		if n := started(p); n != 2 {
			t.Errorf("%s: %d children started, want 2", how, n)
		}
	}
	if n := posts.Load(); n > 0 {
		t.Errorf("%d requests were sent while no call was running", n)
	}
	// One session can't get what's said for another, because nothing is due there.
	p := attacker(t, "lie", "other").Plugin(cage.Script, []byte("code"))
	one, two := p.Open(o), p.Open(o)
	if _, err := do(one); err != nil {
		t.Fatal(says(err))
	}
	if out, _ := do(two); out != "1" || started(p) != 2 {
		t.Errorf("%s, with %d children", out, started(p))
	}
}

func TestWhatALiarAsksFor(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%q", append([]string{r.Method}, r.Header["Authorization"]...))
	})
	address := scope.Settings["address"]
	scope.Network[0].Headers = map[string]string{"Authorization": "Bearer {token}"}
	scope.Settings["token"] = "right"
	for how, want := range map[string]string{
		"spelling=" + address:                     `["GET" "Bearer right"]`,
		"headers=" + address:                      `["GET" "Bearer right"]`, // JSON leaves one of them
		"trace=" + address:                        "crash: fetch: this method isn't one that it takes",
		"both=" + address:                         "crash: it asked for something that this family doesn't have",
		"spelling=https://elsewhere.example":      "crash: fetch: elsewhere.example isn't in network",
		"spelling=http://169.254.169.254/latest/": "crash: fetch: 169.254.169.254 isn't in network",
	} {
		p := attacker(t, "lie", how).Plugin(cage.Script, []byte("code"))
		out, err := once(limit(t, 5*time.Second), p, api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check", Scope: fresh(scope)})
		if out+says(err) != want {
			t.Errorf("%s: %s%s, want %s", how, out, says(err), want)
		}
	}
	// A source has no scope at all, whatever its process says.
	p := attacker(t, "lie", "spelling="+address).Plugin(cage.Script, []byte("code"))
	_, err := once(limit(t, soon), p, api.Opening{Family: "source", Kind: "x"}, Call{Fn: "parse"})
	if says(err) != "crash: fetch: this family can't send requests" {
		t.Error(says(err))
	}
}

// Whatever a problem says, it's cut to what honest code could have said.
func TestAProblemFromALiar(t *testing.T) {
	for said, want := range map[string]int64{"-5": 0, "99999999999": 86400} {
		p := attacker(t, "lie", "kinds="+said).Plugin(cage.Script, []byte("code"))
		s := p.Open(api.Opening{Family: "tools", Kind: "x"})
		_, err := s.Do(limit(t, soon), Call{Fn: "check"})
		var got *api.Problem
		if !errors.As(err, &got) || got.Kind != "other" || len(got.Text) != mostText || len(got.Field) != mostField || got.Code != 999 || got.After != want {
			t.Errorf("%.300s", says(err))
		}
		if len(s.Said()) != api.LogSize || s.State() != nil {
			t.Errorf("%d bytes said, %d bytes of state", len(s.Said()), len(s.State()))
		}
	}
}

// Without a lock nothing of the plugin gets into the process, and no other one is tried.
func TestAComputerThatCannotLock(t *testing.T) {
	got := filepath.Join(t.TempDir(), "code")
	h := attacker(t, "lie", "unlocked="+got)
	o := api.Opening{Family: "tools", Kind: "x"}
	for range 3 {
		if _, err := once(t.Context(), h.Plugin(cage.Script, []byte("code")), o, Call{Fn: "check"}); !errors.Is(err, ErrUnlocked) {
			t.Error(err)
		}
	}
	if b, err := os.ReadFile(got); err == nil {
		t.Errorf("the process got the code: %s", b)
	}
	if n := startsOf(h); n != 1 {
		t.Errorf("%d children started", n)
	}
	// It was only short of memory, maybe, so after a while another one is tried.
	h.mu.Lock()
	h.cannot = h.cannot.Add(-lockAgain)
	h.mu.Unlock()
	if _, err := once(t.Context(), h.Plugin(cage.Script, []byte("code")), o, Call{Fn: "check"}); !errors.Is(err, ErrUnlocked) || startsOf(h) != 2 {
		t.Errorf("%v, with %d children", err, startsOf(h))
	}
	// Somebody who has read that can decide otherwise.
	h.AllowUnlocked()
	_, err := once(limit(t, soon), h.Plugin(cage.Script, []byte("code")), o, Call{Fn: "check"})
	if b, _ := os.ReadFile(got); errors.Is(err, ErrUnlocked) || string(b) != "code" {
		t.Errorf("%v, and it got %q", err, b)
	}
}

// The server gives up on a call while the child reads nothing, so that the word to stop can't be
// written, and the child goes on talking. Neither the call nor its place is lost by that.
func TestTalkingAtTheVeryEnd(t *testing.T) {
	answer := make([]byte, 1<<20)
	scope, _ := serving(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(answer) })
	for range 4 {
		t.Run("", func(t *testing.T) {
			t.Parallel()
			h := attacker(t, "lie", "corner="+scope.Settings["address"])
			done := make(chan error, 1)
			go func() {
				_, err := once(limit(t, time.Second), h.Plugin(cage.Script, []byte("code")), api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check", Scope: fresh(scope)})
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Error(err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("the call had one second")
			}
			if !asleep(h) {
				t.Error("its process keeps a place")
			}
		})
	}
}

// The same in small: whatever a child sends, the server's side of the pipe reads on, although nobody
// takes it. Otherwise it would never see that the process has ended.
func TestListeningWaitsForNobody(t *testing.T) {
	for name, c := range map[string]struct {
		over bool
		says []kind // of which the last one is too much
	}{
		"during a call": {false, []kind{kAsk, kAsk, kDone}},
		"after it":      {true, []kind{kDone}},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		s := &Session{pr: &process{pipe: newPipe(r, nil, nil), turns: map[uint32]*turn{}}, id: 1}
		call := s.begin()
		call.due = 2 // the call was made and the word to stop sent, and nothing has been read since
		if c.over {
			s.over(call)
		}
		ended := make(chan error, 1)
		go func() { ended <- s.pr.listen(make(chan frame, 2)) }()
		child := newPipe(nil, w, nil)
		for _, is := range []kind{kReady, kLoaded} {
			if err := child.send(writeTime, is, 0, 0, ready{}, nil); err != nil {
				t.Fatal(err)
			}
		}
		for n, is := range c.says {
			select {
			case err := <-ended:
				t.Fatalf("%s: it ended before frame %d: %v", name, n, err)
			case <-time.After(10 * time.Millisecond):
			}
			if err := child.send(writeTime, is, 1, 1, done{}, nil); err != nil {
				t.Fatal(err)
			}
		}
		select {
		case err := <-ended:
			if !errors.Is(err, errStrange) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(soon):
			t.Errorf("%s: it waits for somebody to read", name)
		}
	}
}
