//go:build amd64 || arm64

package run

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// This is the second wall: machine code of an attacker's own, in a process that's locked like a real
// one, asks the kernel for everything that would get it further.
func TestNativeCodeBehindTheLock(t *testing.T) {
	path := build(t, "attacker", attackerEnv)
	raw, err := exec.Command(path, "native").Output()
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
	works := map[string]bool{"its own number": true, "a signal to itself": true, "threads": true}
	for what, how := range got.Tried {
		if works[what] != (how == "worked") {
			t.Errorf("%s: %s", what, how)
		}
	}
	if len(got.Tried) < 50 {
		t.Errorf("only %d attempts were made", len(got.Tried))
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
		cmd := exec.Command(path, "crash", how)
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
	p := h.Plugin(cage.Script, []byte("code"))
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
