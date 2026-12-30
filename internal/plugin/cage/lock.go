//go:build linux && (amd64 || arm64) && !cgo && !race

package cage

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// Lock closes this process. Call it before anything of a plugin is read. After an error the limits
// may hold and the filter doesn't. A role that turns memory into code needs Seal as well.
func Lock(r Role) error {
	// If the container runs out of memory, this goes before the server does.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	// Go makes its poller for the first timer, and that needs a file.
	<-time.After(time.Microsecond)
	gently()
	limits := map[int]uint64{
		unix.RLIMIT_CORE: 0, unix.RLIMIT_FSIZE: 0, unix.RLIMIT_NOFILE: 0, unix.RLIMIT_MEMLOCK: 0,
		// The first thread's stack grows by itself, and isn't in the count of the data.
		unix.RLIMIT_AS: 4 << 30, unix.RLIMIT_DATA: r.memory, unix.RLIMIT_STACK: 8 << 20,
	}
	if r.seconds > 0 {
		limits[unix.RLIMIT_CPU] = r.seconds
	}
	for what, n := range limits {
		var now unix.Rlimit
		if err := unix.Getrlimit(what, &now); err != nil {
			return fmt.Errorf("limit %d: %w", what, err)
		}
		n = min(n, now.Max) // nobody may go above that, and lower is fine
		if err := unix.Setrlimit(what, &unix.Rlimit{Cur: n, Max: n}); err != nil {
			return fmt.Errorf("limit %d: %w", what, err)
		}
	}
	// Another plugin's process has the same user, and could look into this one otherwise.
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("dumpable: %w", err)
	}
	// This belongs to a thread, and the filter gives it to the others.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs: %w", err)
	}
	return install(r.rules(uint32(os.Getpid())))
}

// Seal is the lock's second step, for a role that has one. It belongs between a module's machine code
// and its first instruction. From then on nothing becomes code any more, and the process has the filter
// of a script. For the other roles there's nothing left to do.
func Seal(r Role) error {
	if r.code != untilSeal {
		return nil
	}
	return install(Script.rules(uint32(os.Getpid())))
}

// gently lowers the priority of every thread. A new one takes it from the one that starts it.
func gently() {
	for seen := map[string]bool{}; ; {
		threads, _ := os.ReadDir("/proc/self/task")
		more := false
		for _, t := range threads {
			if n, err := strconv.Atoi(t.Name()); err == nil && !seen[t.Name()] {
				seen[t.Name()], more = true, true
				_ = unix.Setpriority(unix.PRIO_PROCESS, n, 10)
			}
		}
		if !more {
			return
		}
	}
}

// install gives the filter to every thread, or fails.
func install(rules []bpf.Instruction) error {
	raw, err := bpf.Assemble(rules)
	if err != nil {
		return err
	}
	filter := make([]unix.SockFilter, len(raw))
	for i, r := range raw {
		filter[i] = unix.SockFilter{Code: r.Op, Jt: r.Jt, Jf: r.Jf, K: r.K}
	}
	prog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	thread, _, e := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, uintptr(unsafe.Pointer(&prog))) //nolint:gosec // the kernel wants the address
	if e != 0 {
		return fmt.Errorf("seccomp: %w", e)
	}
	if thread != 0 {
		return fmt.Errorf("seccomp: thread %d didn't take the filter", thread)
	}
	return nil
}
