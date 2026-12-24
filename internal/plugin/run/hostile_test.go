package run

import (
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// These get no further than their own call. Each has one second, and may need another one to be
// stopped, or its process killed. Whoever calls next hears nothing of it.
func TestHostileScripts(t *testing.T) {
	for name, body := range map[string]string{
		"a loop":                    `for(;;);`,
		"a loop with a catch":       `for(;;){try{for(;;);}catch{}finally{}}`,
		"all memory":                `let a=[];for(;;)a.push(new Array(1e5).fill(1.5))`,
		"all memory at once":        `let a=[];for(;;)a.push(new Uint8Array(1e7).fill(1))`,
		"a string that doubles":     `let a="xxxxxxxxxxxxxxxx";for(;;)a+=a+"é"`,
		"a gigabyte of text":        `return "x".repeat(2**30).length`,
		"the longest array":         `return new Array(4294967295).fill(0).length`,
		"a buffer beyond the limit": `return new ArrayBuffer(8e9).byteLength`,
		"calling itself":            `const f=n=>f(n+1)+f(n);return f(0)`,
		"deep JSON":                 `return JSON.parse("[".repeat(1e6)+"]".repeat(1e6)).length`,
		"deep code":                 `return eval("(".repeat(1e6)+")".repeat(1e6))`,
		"a regular expression":      `return /^(a+)+$/.test("a".repeat(40)+"b")`,
		"one with a look ahead":     `return /^(?=(a+))\1*b(a+)+$/.test("a".repeat(5000)+"c")`,
		"sorting":                   `const a=Array.from({length:1e7},(_, i)=>i^12345);a.sort((x,y)=>{for(let i=0;i<1e9;i++);return x-y})`,
		"a large number":            `let n=2n;for(let i=0;i<40;i++)n*=n;return String(n).length`,
		"a getter in the answer":    `return {get a(){for(;;);}}`,
		"toJSON in the answer":      `return {toJSON(){for(;;);}}`,
		"a proxy as the answer":     `return new Proxy({}, {ownKeys(){for(;;);}})`,
		"a large answer":            `return "x".repeat(20e6)`,
		"a promise that never ends": `return new Promise(()=>{})`,
		"promises without end":      `const f=()=>Promise.resolve().then(f);return f()`,
		"a large error":             `throw new Error("x".repeat(20e6))`,
		"a large problem":           `throw problem("x".repeat(20e6),{kind:"invalid",field:"y".repeat(1e6)})`,
		"a problem with a getter":   `const p=problem("x");Object.defineProperty(p,"message",{get(){for(;;);}});throw p`,
		"an error with a getter":    `const e=new Error("x");Object.defineProperty(e,"stack",{get(){for(;;);}});throw e`,
		"a flood of lines":          `for(;;)console.log("\u0001".repeat(1e5))`,
		"a log and a state":         `state.a="\u0001<".repeat(8000);for(let i=0;i<100;i++)console.log("\u0001".repeat(1e4));return 1`,
		"a state with a getter":     `Object.defineProperty(state,"a",{enumerable:true,get(){for(;;);}});return 1`,
		"another JSON and map":      `Object.prototype.settings="x";Array.prototype.map=null;JSON.parse=null;JSON.stringify=null;Promise=null;return 1`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, o := tools(t, map[string]string{"bad": body, "good": `return 7`})
			good := func() {
				t.Helper()
				if out, err := once(limit(t, 5*time.Second), p, o, Call{Fn: "tools.good"}); out != "7" {
					t.Fatalf("%s %s", out, says(err))
				}
			}
			good()
			at := time.Now()
			out, err := once(limit(t, time.Second), p, o, Call{Fn: "tools.bad"})
			took := time.Since(at)
			t.Logf("%v: %.60s %.150s", took.Round(time.Millisecond), out, says(err))
			if took > time.Second+grace+1500*time.Millisecond {
				t.Error("it had one second")
			}
			if len(says(err)) > 10<<10 {
				t.Errorf("%d bytes of error", len(says(err)))
			}
			good()
		})
	}
}

// Code that calculates is stopped after two seconds, also when its family has more. A request
// between is what starts them again, and only as often as a call may ask.
func TestTwoSecondsOfCalculating(t *testing.T) {
	scope, _ := serving(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "{}") })
	p, o := tools(t, map[string]string{
		"spin":  `for(;;);`,
		"often": `for(let n=0;n<2;n++){const until=Date.now()+1300;while(Date.now()<until);fetch(input)};return 1`,
	})
	at := time.Now()
	_, err := once(t.Context(), p, o, Call{Fn: "tools.spin"})
	if took := time.Since(at); says(err) != "crash: it calculated for more than 2 seconds" || took < 2*time.Second {
		t.Errorf("%s after %v", says(err), took)
	}
	// On a busy computer that can take longer, but it isn't more of a processor.
	if had, ok := worked(pid(t, p)); ok && had > 2*api.Calculating {
		t.Errorf("it had %v of a processor", had)
	}
	if out, err := once(t.Context(), p, o, Call{Fn: "tools.often", In: scope.Settings["address"], Scope: scope}); out != "1" {
		t.Error(out, says(err))
	}
}

// While the file loads there's no call that could ask, and an author has to be told so.
func TestLoadingCanNeitherAskNorHang(t *testing.T) {
	for code, want := range map[string]string{
		`const me=fetch("https://example.com/me").json();`: "crash: fetch: there's nothing to ask while the file is loading",
		`for(;;);`: "crash: it calculated for more than 2 seconds",
	} {
		p := plugin(t, code+`exports.x={check(){},tools:{}}`)
		_, err := once(t.Context(), p, api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check"})
		if !strings.HasPrefix(says(err), want) {
			t.Errorf("%s: %s", code, says(err))
		}
	}
}

// What isn't JavaScript is said once, and then nothing starts any more.
func TestCodeThatDoesNotCompile(t *testing.T) {
	for _, code := range []string{"exports.x = {", "\x00", "exports.x = {} // ends without a line\u2028}"} {
		p := plugin(t, code)
		for range 3 {
			_, err := once(t.Context(), p, api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check"})
			if !strings.HasPrefix(says(err), "crash: SyntaxError") {
				t.Fatalf("%q: %s", code, says(err))
			}
		}
		if n := started(p); n != 1 {
			t.Errorf("%q: %d children started", code, n)
		}
	}
}

// The largest file that's allowed, and what several sessions of it need.
func TestALargeScript(t *testing.T) {
	line := "function f(){return [1,2,{a:3}]}\n"
	code := `exports.x={check(){},tools:{good(){return 7}}};` + strings.Repeat(line, (1<<20)/len(line)-2)
	p := plugin(t, code)
	o := api.Opening{Family: "tools", Kind: "x", Tools: []string{"good"}}
	at := time.Now()
	sessions := []*Session{}
	for range 4 {
		s := p.Open(o)
		defer s.Close()
		sessions = append(sessions, s)
	}
	for _, s := range sessions {
		if out, err := s.Do(t.Context(), Call{Fn: "tools.good"}); string(out) != "7" {
			t.Fatal(says(err))
		}
	}
	t.Log("four sessions with 1 MB of code:", time.Since(at))
	if n := started(p); n != 1 {
		t.Errorf("%d children started", n)
	}
}

// One call takes all the memory there is and its process with it. The others, which had done nothing
// yet, don't notice.
func TestSomebodyElsesCrash(t *testing.T) {
	came, crashed := make(chan struct{}, 10), make(chan struct{})
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hold" {
			came <- struct{}{}
			select {
			case <-crashed:
			case <-r.Context().Done():
			}
		}
		fmt.Fprint(w, "{}")
	})
	p, o := tools(t, map[string]string{
		"greedy": `let a=[];for(;;)a.push(new Uint8Array(5e7))`,
		"slow":   `for(let i=0;i<60;i++)fetch(input);fetch(input+"/hold");return 7`, // twice this is over the limit
		"change": `fetch(input,{method:"POST"}).expect();fetch(input+"/hold");return 7`,
	})
	in := scope.Settings["address"]
	type result struct {
		out string
		err error
	}
	results := map[string]chan result{}
	for _, name := range []string{"slow", "change", "greedy"} {
		c := make(chan result, 1)
		results[name] = c
		s := fresh(scope)
		go func() {
			out, err := once(limit(t, 10*time.Second), p, o, Call{Fn: "tools." + name, In: in, Scope: s})
			if name == "change" && s.Report().Changed == "" {
				err = errors.New("the report doesn't say that it changed something")
			}
			c <- result{out, err}
		}()
		if name != "greedy" { // which comes when the others are in the middle
			select {
			case <-came:
			case <-time.After(soon):
				t.Fatal(name, "didn't get there")
			}
		}
	}
	for until := time.Now().Add(soon); crashes(p) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("nothing crashed")
		}
	}
	close(crashed)
	if r := <-results["slow"]; r.out != "7" {
		t.Error("slow:", says(r.err))
	}
	// This one may have done something, so nobody repeats it.
	if r := <-results["change"]; !errors.Is(r.err, ErrGone) {
		t.Error("change:", r.out, says(r.err))
	}
	if r := <-results["greedy"]; !errors.Is(r.err, ErrGone) {
		t.Error("greedy:", r.out, says(r.err))
	}
}

// Four plugins take all they can at once. The server has to live through that, and so has the page
// that has to go out meanwhile. CI runs this in 512 MB, where only one may be awake beside the page.
func TestGreedyPlugins(t *testing.T) {
	h := host(t)
	const greedy = `let a=[];for(;;)a.push(new Array(1e4).fill(1.5))`
	ctx := limit(t, 7*time.Second)
	// By the clock, because ctx says so only when its timer has had a turn, and on one processor these
	// loops can be ahead of it.
	end, _ := ctx.Deadline()
	gone := make(chan error, 8)
	for range 4 {
		p := h.Plugin(cage.Script, []byte(`exports.x={check(){`+greedy+`},tools:{}}`))
		go func() {
			for time.Now().Before(end) {
				_, err := once(ctx, p, api.Opening{Family: "tools", Kind: "x"}, Call{Fn: "check"})
				if time.Now().Before(end) && !errors.Is(err, ErrGone) && !strings.Contains(says(err), "2 seconds") {
					gone <- err
				}
			}
			gone <- nil
		}()
	}
	pages := h.Plugin(cage.Script, []byte(`exports.ring={send(_,{id}){return{ref:id}}}`))
	for n := range 10 {
		at := time.Now()
		out, err := once(limit(t, 5*time.Second), pages, api.Opening{Family: "channel", Kind: "ring"}, Call{Fn: "send", In: api.Page{ID: fmt.Sprint(n)}})
		if out != fmt.Sprintf(`{"ref":"%d"}`, n) {
			t.Errorf("page %d after %v: %s", n, time.Since(at), says(err))
		}
		time.Sleep(500 * time.Millisecond)
	}
	for left := 4; left > 0; {
		if err := <-gone; err != nil {
			t.Error(says(err))
		} else {
			left--
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	t.Logf("with %d awake at once, %d children started; the server has %d MB from the system", h.most, startsOf(h), m.Sys>>20)
}
