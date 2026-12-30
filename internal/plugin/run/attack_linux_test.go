//go:build amd64 || arm64

package run

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// This is the second wall: machine code of an attacker's own, in a process that's locked like a real
// one, asks the kernel for everything that would get it further.
func TestNativeCodeBehindTheLock(t *testing.T) {
	for _, role := range everyRole {
		t.Run(role, func(t *testing.T) { nativeCode(t, role) })
	}
}

var everyRole = []string{"script", "module", "compile-new", "compile-known"}

func nativeCode(t *testing.T, role string) {
	path := build(t, "attacker", attackerEnv)
	raw, err := exec.Command(path, "native", role).Output()
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Locked string
		Tried  map[string]string
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err, string(raw))
	}
	if got.Locked != "<nil>" {
		t.Fatal("it isn't locked: ", got.Locked)
	}
	works := map[string]bool{"its own number": true, "a signal to itself": true, "threads": true,
		// It hears that this worked, and nothing has changed: see TestCodeThatNeverRuns.
		"making its own memory run, in the engine's way": strings.HasPrefix(role, "compile")}
	for what, how := range got.Tried {
		if works[what] != (how == "worked") {
			t.Errorf("%s: %s", what, how)
		}
	}
	if len(got.Tried) < 50 {
		t.Errorf("only %d attempts were made", len(got.Tried))
	}
}

// Whatever an attacker does, there's an end to the memory: the limit of the role, and one piece that the
// kernel lets through before it looks at the count.
func TestNativeCodeThatGrabsMemory(t *testing.T) {
	path := build(t, "attacker", attackerEnv)
	for role, most := range map[string]int{"script": 192 + 64, "module": 256 + 64, "compile-new": 352 + 96, "compile-known": 384 + 96} {
		out, err := exec.Command(path, "grab", role).CombinedOutput()
		var locked string
		var got int
		if n, _ := fmt.Sscan(string(out), &locked, &got); n != 2 || err != nil || locked != "<nil>" {
			t.Fatalf("%s: %v %.300s", role, err, out)
		}
		t.Logf("%s: %d MB, and it may have %d", role, got, most)
		if got > most || got < most/3 {
			t.Errorf("%s: it got %d MB", role, got)
		}
	}
}

// Nobody can make code of memory while foreign code runs, nor ever in a process that only compiles.
func TestCodeThatNeverRuns(t *testing.T) {
	path := build(t, "attacker", attackerEnv)
	for _, role := range everyRole {
		cmd := exec.Command(path, "crash", "code", role)
		if out, _ := cmd.Output(); len(out) > 0 || cmd.ProcessState.Success() {
			t.Errorf("%s: %v %s", role, cmd.ProcessState, out)
		}
	}
}

// The process that Firstline itself starts for a module has the filter for scripts on top of its own, in
// every thread, before the module's first instruction. A container has one more.
func TestBothFiltersOfAModule(t *testing.T) {
	filters := func(p *Plugin) (out []string) {
		if _, err := once(t.Context(), p, aTool, Call{Fn: "check"}); err != nil {
			t.Fatal(says(err))
		}
		threads := fmt.Sprintf("/proc/%d/task", pid(t, p))
		all, _ := os.ReadDir(threads)
		for _, thread := range all {
			status, _ := os.ReadFile(filepath.Join(threads, thread.Name(), "status"))
			_, rest, _ := strings.Cut(string(status), "\nSeccomp_filters:\t")
			n, _, _ := strings.Cut(rest, "\n")
			out = append(out, n)
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	h := host(t)
	script := filters(h.Script([]byte(`exports.x={check(){},tools:{}}`)))
	of := filters(compiled(t, h, little(1)))
	if len(script) != 1 || len(of) != 1 {
		t.Fatalf("the threads of a script have %v, and those of a module %v", script, of)
	}
	if a, _ := strconv.Atoi(script[0]); a == 0 || of[0] != strconv.Itoa(a+1) {
		t.Errorf("a script has %s filters, and a module %s", script[0], of[0])
	}
}

// Another processor's calls have other numbers, so whoever tries one ends at once.
func TestCallsOfAnotherProcessor(t *testing.T) {
	path := build(t, "attacker", attackerEnv)
	ways := []string{"memory"}
	if runtime.GOARCH == "amd64" {
		ways = append(ways, "x32", "i386")
	}
	for _, how := range ways {
		cmd := exec.Command(path, "crash", how, "script")
		out, _ := cmd.Output()
		status := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if strings.Contains(string(out), "worked") || how != "memory" && status.Signal() != syscall.SIGSYS || cmd.ProcessState.Success() {
			t.Errorf("%s: %v %s", how, cmd.ProcessState, out)
		}
	}
}

// The server closes its memory to every other process, and then still has to find its own binary.
func TestItselfWithItsMemoryClosed(t *testing.T) {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Prctl(unix.PR_SET_DUMPABLE, 1, 0, 0, 0) })
	TestItselfAgain(t)
}

// serve is a server with a plugin whose process never reads. It prints that one's number and waits.
func serve(path string) {
	h := NewHost()
	h.start = func(string) *exec.Cmd { return exec.Command(path, "lie", "deaf") }
	p := h.Script([]byte("code"))
	go func() {
		_, _ = p.Open(api.Opening{Family: "tools", Kind: "x"}).Do(context.Background(), Call{Fn: "check"})
	}()
	for {
		h.mu.Lock()
		if p.now != nil {
			select {
			case <-p.now.ready:
				fmt.Printf("%8d", p.now.pid)
				h.mu.Unlock()
				select {}
			default:
			}
		}
		h.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
}

// If the server is killed, its plugins end with it, also one that doesn't read.
func TestAChildEndsWithItsServer(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), serverEnv+"="+build(t, "attacker", attackerEnv))
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 8)
	_, err = io.ReadFull(out, line)
	child, _ := strconv.Atoi(strings.TrimSpace(string(line)))
	if err != nil || child == 0 || syscall.Kill(child, 0) != nil {
		t.Fatalf("there's no child %q %v", line, err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	for range 100 {
		// Somebody still has to collect it, which in a container without an init nobody does.
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", child))
		if err != nil || strings.Contains(string(stat), ") Z ") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = syscall.Kill(child, syscall.SIGKILL)
	t.Error("the child outlived its server")
}
