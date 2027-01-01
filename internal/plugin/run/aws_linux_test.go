//go:build amd64 || arm64

package run

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// AWS's own library is as large as a module usually gets, and has to fit the limits on both processors
// with room to spare. The numbers are in the log of the CI job called plugins.
func TestAWSLibrary(t *testing.T) {
	if os.Getenv(awsEnv) == "" {
		t.Skip("only .github/scripts/plugins.sh builds this one")
	}
	packed := wasm(t, "aws", awsEnv)
	h := host(t)
	var mu sync.Mutex
	started := map[string]*exec.Cmd{}
	start := h.start
	h.start = func(role string) *exec.Cmd {
		cmd := start(role)
		mu.Lock()
		defer mu.Unlock()
		started[role] = cmd
		return cmd
	}
	peak := func(role string) int64 {
		mu.Lock()
		defer mu.Unlock()
		return started[role].ProcessState.SysUsage().(*syscall.Rusage).Maxrss >> 10
	}
	at := time.Now()
	p := h.Module(packed, 0)
	c, err := p.Compile(t.Context())
	if err != nil {
		t.Fatal(says(err))
	}
	may := time.Duration(cage.CompileNew.Seconds()) * time.Second
	t.Logf("%s: %.1f MB packed. Compiling took %v of a processor and may take %v, was done after %v, and needed %d MB. The machine code is %.1f MB, packed",
		runtime.GOARCH, float64(len(packed))/1e6, c.Took.Round(10*time.Millisecond), may, time.Since(at).Round(10*time.Millisecond), peak("compile-new"), float64(len(p.kept))/1e6)
	if c.Took > may*3/4 {
		t.Errorf("that's too close to the limit of %v", may)
	}

	scope, _ := serving(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/") {
			w.WriteHeader(http.StatusForbidden)
		}
		w.Header().Set("Content-Type", "application/x-amz-json-1.1")
		fmt.Fprint(w, `{"Name":"queue","SecretString":"open-sesame"}`)
	})
	o := api.Opening{Family: "secretStore", Kind: "x", Settings: map[string]any{"address": scope.Settings["address"], "id": "AKIDEXAMPLE", "secret": "x"}}
	fetch := func() {
		if out, err := once(t.Context(), p, o, Call{Fn: "fetch", In: "queue", Scope: fresh(scope)}); out != `"open-sesame"` {
			t.Error(out, says(err))
		}
	}
	at = time.Now()
	fetch()
	first := time.Since(at)
	at = time.Now()
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			for range 5 {
				fetch()
			}
		})
	}
	all.Wait()
	rest := time.Since(at)
	pr := p.now
	letGo(p)
	<-pr.gone
	t.Logf("%s: the first call took %v with the start of its process, and 20 more %v. The process needed %d MB",
		runtime.GOARCH, first.Round(time.Millisecond), rest.Round(time.Millisecond), peak("module"))
	if n := startsOf(h); n != 2 {
		t.Errorf("%d children started", n)
	}
}
