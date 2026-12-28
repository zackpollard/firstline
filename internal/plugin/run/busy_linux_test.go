package run

import (
	"fmt"
	"net/http"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// On a busy computer a process gets no processor for seconds. A signal does the same here, and
// honest code isn't blamed for it.
func TestCodeThatHadNoProcessor(t *testing.T) {
	var child atomic.Int64
	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if id := int(child.Load()); id != 0 && r.URL.Path == "/stop" {
			_ = syscall.Kill(id, syscall.SIGSTOP)
			time.AfterFunc(api.Calculating+700*time.Millisecond, func() { _ = syscall.Kill(id, syscall.SIGCONT) })
		}
		fmt.Fprint(w, "{}")
	})
	// What it calculated before a request doesn't count after it, so it does some of that too.
	p, o := tools(t, map[string]string{"start": `return 1`, "work": `for(let i=0;i<2;i++){const until=Date.now()+1300;while(Date.now()<until);fetch(input)}
		fetch(input+"/stop");let n=0;for(let i=0;i<1e5;i++)n+=i;return n`})
	if _, err := once(t.Context(), p, o, Call{Fn: "tools.start"}); err != nil {
		t.Fatal(says(err))
	}
	child.Store(int64(pid(t, p)))
	at := time.Now()
	if out, err := once(t.Context(), p, o, Call{Fn: "tools.work", In: scope.Settings["address"], Scope: fresh(scope)}); out != "4999950000" || time.Since(at) < 2*api.Calculating {
		t.Fatalf("%s %s after %v", out, says(err), time.Since(at))
	}
	if n := started(p); n != 1 {
		t.Errorf("%d children started", n)
	}
}

// A session that closes while the process reads nothing for a moment waits for nobody, and leaves the
// calls of the others alone.
func TestClosingBesideALargeMessage(t *testing.T) {
	p := plugin(t, both+`exports.s={check(){},tools:{long(_,{body}){return body.length}}}`)
	kinds := []string{"x", "page", "s"}
	quiet := p.Open(api.Opening{Family: "secretStore", Kind: "x", Kinds: kinds})
	if _, err := quiet.Do(t.Context(), Call{Fn: "list"}); err != nil {
		t.Fatal(says(err))
	}
	id := pid(t, p)
	_ = syscall.Kill(id, syscall.SIGSTOP)
	time.AfterFunc(2*time.Second, func() { _ = syscall.Kill(id, syscall.SIGCONT) })
	type result struct {
		out string
		err error
	}
	message := make(chan result, 1)
	go func() {
		out, err := once(t.Context(), p, api.Opening{Family: "tools", Kind: "s", Kinds: kinds, Tools: []string{"long"}}, Call{Fn: "tools.long", In: struct{}{}, Text: make([]byte, 1<<20)})
		message <- result{out, err}
	}()
	time.Sleep(200 * time.Millisecond) // it fills the pipe
	at := time.Now()
	if quiet.Close(); time.Since(at) > time.Second {
		t.Errorf("closing took %v", time.Since(at))
	}
	if r := <-message; r.out != "1048576" {
		t.Error(r.out, says(r.err))
	}
	if started(p) != 1 || crashes(p) != 0 {
		t.Errorf("%d children started, %d crashed", started(p), crashes(p))
	}
}

// Whoever runs Firstline may have set lower limits than the lock does. Nobody may raise those, and
// they're no reason not to run.
func TestLimitsThatAreLowerAlready(t *testing.T) {
	path := build(t, "child", childEnv)
	h := host(t)
	h.start = func(role string) *exec.Cmd {
		return exec.Command("sh", "-c", `ulimit -s 4096 && ulimit -v 3000000 && exec "$0" "$@"`, path, Command, role)
	}
	if out, err := once(t.Context(), h.Plugin(cage.Script, []byte(both)), aStore, Call{Fn: "list"}); out != "[]" {
		t.Error(out, says(err))
	}
}
