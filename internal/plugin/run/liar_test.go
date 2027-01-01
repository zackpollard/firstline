package run

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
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
			p := attacker(t, "lie", how).Script([]byte("code"))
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

// A process that never says that it's ready, or that it has the code, has 5 seconds, although its caller
// would wait for longer. Otherwise it would keep its place for ever.
func TestAChildThatNeverStarts(t *testing.T) {
	for _, how := range []string{"mute", "compiles-slowly"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			h := attacker(t, "lie", how)
			at := time.Now()
			_, err := once(limit(t, 30*time.Second), h.Script(nil), api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check"})
			// The call is tried once more, because nothing was sent yet.
			if took := time.Since(at); !errors.Is(err, ErrGone) || took < startTime || took > 25*time.Second {
				t.Errorf("%v after %v", err, took)
			}
		})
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
		p := attacker(t, "lie", how).Script([]byte("code"))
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
	p := attacker(t, "lie", "other").Script([]byte("code"))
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
		"trace=" + address:                        `crash: fetch: "TRACE" isn't a method that it takes. It takes GET, HEAD, POST, PUT, PATCH, DELETE`,
		"both=" + address:                         "crash: it asked for something that this family doesn't have",
		"spelling=https://elsewhere.example":      "crash: fetch: elsewhere.example isn't in network",
		"spelling=http://169.254.169.254/latest/": "crash: fetch: 169.254.169.254 isn't in network",
	} {
		p := attacker(t, "lie", how).Script([]byte("code"))
		out, err := once(limit(t, 5*time.Second), p, api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check", Scope: fresh(scope)})
		if out+says(err) != want {
			t.Errorf("%s: %s%s, want %s", how, out, says(err), want)
		}
	}
	// A source has no scope at all, whatever its process says.
	p := attacker(t, "lie", "spelling="+address).Script([]byte("code"))
	_, err := once(limit(t, soon), p, api.Opening{Family: "source", Kind: "x"}, Call{Fn: "parse"})
	if says(err) != "crash: fetch: this family can't send requests" {
		t.Error(says(err))
	}
}

// Whatever a problem says, it's cut to what honest code could have said.
func TestAProblemFromALiar(t *testing.T) {
	for said, want := range map[string]int64{"-5": 0, "99999999999": 86400} {
		p := attacker(t, "lie", "kinds="+said).Script([]byte("code"))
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
		if _, err := once(t.Context(), h.Script([]byte("code")), o, Call{Fn: "check"}); !errors.Is(err, ErrUnlocked) {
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
	if _, err := once(t.Context(), h.Script([]byte("code")), o, Call{Fn: "check"}); !errors.Is(err, ErrUnlocked) || startsOf(h) != 2 {
		t.Errorf("%v, with %d children", err, startsOf(h))
	}
	// Somebody who has read that can decide otherwise.
	h.AllowUnlocked(true)
	_, err := once(limit(t, soon), h.Script([]byte("code")), o, Call{Fn: "check"})
	if b, _ := os.ReadFile(got); errors.Is(err, ErrUnlocked) || string(b) != "code" {
		t.Errorf("%v, and it got %q", err, b)
	}
}

// An admin can take it back. Then what runs without the lock is over at once, and a process that has one
// stays.
func TestAllowingItNoLonger(t *testing.T) {
	for how, add := range map[string]func(*Host) *Plugin{
		"unlocked-and-waits": func(h *Host) *Plugin { return h.Script([]byte("code")) },
		"unsealed-and-waits": func(h *Host) *Plugin { return compiled(t, h, little(1)) },
	} {
		h := attacker(t, "lie", how)
		p := add(h)
		h.AllowUnlocked(true)
		done := make(chan error, 1)
		go func() { _, err := once(t.Context(), p, aTool, Call{Fn: "check"}); done <- err }()
		for runs := false; !runs; time.Sleep(time.Millisecond) {
			h.mu.Lock()
			if p.now != nil {
				select {
				case <-p.now.ready:
					runs = true
				default:
				}
			}
			h.mu.Unlock()
		}
		h.AllowUnlocked(false)
		select {
		case err := <-done:
			if !errors.Is(err, ErrUnlocked) {
				t.Error(how, says(err))
			}
		case <-time.After(soon):
			t.Fatal(how, "goes on")
		}
		if !asleep(h) {
			t.Error(how, "is still there")
		}
		// Whoever says it again and again doesn't make the host try again each time.
		starts := startsOf(h)
		h.AllowUnlocked(false)
		if _, err := once(t.Context(), p, aTool, Call{Fn: "check"}); !errors.Is(err, ErrUnlocked) || startsOf(h) != starts {
			t.Errorf("%s: %s, and %d more started", how, says(err), startsOf(h)-starts)
		}
	}
	h := host(t)
	for _, p := range []*Plugin{h.Script([]byte("exports.x={check(){return 1},tools:{}}")), compiled(t, h, little(1))} {
		before := started(p)
		for _, yes := range []bool{true, false, true} {
			h.AllowUnlocked(yes)
			if out, err := once(limit(t, soon), p, aTool, Call{Fn: "check"}); err != nil {
				t.Error(out, says(err))
			}
		}
		if n := started(p) - before; n != 1 {
			t.Errorf("%d started, and the first one is locked", n)
		}
	}
}

// The same for one that's only just starting, because it was allowed when that began.
func TestAllowingItNoLongerDuringAStart(t *testing.T) {
	got := filepath.Join(t.TempDir(), "code")
	h := attacker(t, "lie", "unlocked="+got)
	begins, goes, start := make(chan struct{}, 9), make(chan struct{}), h.start
	h.start = func(role string) *exec.Cmd { begins <- struct{}{}; <-goes; return start(role) }
	h.AllowUnlocked(true)
	done := make(chan error, 1)
	go func() {
		_, err := once(limit(t, soon), h.Script([]byte("code")), aTool, Call{Fn: "check"})
		done <- err
	}()
	<-begins
	h.AllowUnlocked(false)
	close(goes)
	if err := <-done; !errors.Is(err, ErrUnlocked) {
		t.Error(says(err))
	}
	if b, err := os.ReadFile(got); err == nil {
		t.Errorf("the process got the code: %s", b)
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
				_, err := once(limit(t, time.Second), h.Script([]byte("code")), api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check", Scope: fresh(scope)})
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
