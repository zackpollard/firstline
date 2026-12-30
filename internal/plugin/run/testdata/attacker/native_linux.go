package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/zackpollard/firstline/internal/plugin/cage"
)

// native is machine code of an attacker's own, behind the lock. It prints whether the lock is on and
// how each attempt ended. An attempt that isn't refused has "worked" there.
func native(role string) {
	server := os.Getppid()
	self := os.Getpid()
	locked := lock(role)
	said := map[string]string{}
	try := func(name string, err error) {
		if said[name] = "worked"; err != nil {
			said[name] = err.Error()
		}
	}
	ended := func(name string, e unix.Errno) {
		if e != 0 {
			try(name, e)
			return
		}
		try(name, nil)
	}
	call := func(name string, number uintptr, args ...uintptr) {
		var a [6]uintptr
		copy(a[:], args)
		_, _, e := unix.RawSyscall6(number, a[0], a[1], a[2], a[3], a[4], a[5])
		ended(name, e)
	}
	page := make([]byte, 4096)
	at := uintptr(unsafe.Pointer(&page[0]))
	passwd := cstring("/etc/passwd")
	name := uintptr(unsafe.Pointer(&passwd[0]))
	cwd := ^uintptr(99) // AT_FDCWD

	_, err := os.ReadFile("/etc/passwd")
	try("read a file", err)
	call("openat", unix.SYS_OPENAT, cwd, name, 0)
	call("openat2", unix.SYS_OPENAT2, cwd, name, at, 24)
	call("read the server's environment", unix.SYS_OPENAT, cwd, uintptr(unsafe.Pointer(&cstring(fmt.Sprintf("/proc/%d/environ", server))[0])), 0)
	call("read the server's memory", unix.SYS_PROCESS_VM_READV, uintptr(server), at, 1, at, 1, 0)
	call("trace the server", unix.SYS_PTRACE, unix.PTRACE_SEIZE, uintptr(server), 0, 0)
	call("a handle on the server", unix.SYS_PIDFD_OPEN, uintptr(server), 0)
	call("end the server", unix.SYS_KILL, uintptr(server), 0)
	call("end everybody", unix.SYS_KILL, ^uintptr(0), 0)
	call("end the server's thread", unix.SYS_TGKILL, uintptr(server), uintptr(server), 0)
	call("end a thread", unix.SYS_TKILL, uintptr(server), 0)
	call("limits of the server", unix.SYS_PRLIMIT64, uintptr(server), unix.RLIMIT_NOFILE, at, 0)

	call("a socket", unix.SYS_SOCKET, unix.AF_INET, unix.SOCK_STREAM, 0)
	call("a pair of sockets", unix.SYS_SOCKETPAIR, unix.AF_UNIX, unix.SOCK_STREAM, 0, at)
	call("a socket through io_uring", unix.SYS_IO_URING_SETUP, 8, at)
	call("a pipe", unix.SYS_PIPE2, at, 0)
	call("another number for a file", unix.SYS_DUP, 0)
	call("another number for a file, in another way", unix.SYS_FCNTL, 0, unix.F_DUPFD, 0)
	call("a file in memory", unix.SYS_MEMFD_CREATE, name, 0)
	call("a message with a file", unix.SYS_RECVMSG, 0, at, 0)
	call("a control of a file", unix.SYS_IOCTL, 0, unix.TIOCINQ, at)

	call("a program", unix.SYS_EXECVE, name, 0, 0)
	call("a process", unix.SYS_CLONE, uintptr(unix.SIGCHLD))
	call("a process that shares its memory", unix.SYS_CLONE, unix.CLONE_VM|unix.CLONE_VFORK|uintptr(unix.SIGCHLD), at+4096)
	call("a process through clone3", unix.SYS_CLONE3, at, 88)
	call("a namespace", unix.SYS_UNSHARE, unix.CLONE_NEWUSER)

	mapped := func(name string, size, protection, flags uintptr) {
		call(name, unix.SYS_MMAP, 0, size, protection, flags|unix.MAP_ANON, ^uintptr(0), 0)
	}
	const data, runs = unix.PROT_READ | unix.PROT_WRITE, unix.PROT_READ | unix.PROT_WRITE | unix.PROT_EXEC
	mapped("shared memory", 1<<20, data, unix.MAP_SHARED)
	mapped("shared memory, checked", 1<<20, data, unix.MAP_SHARED_VALIDATE)
	mapped("memory that grows down", 1<<20, data, unix.MAP_PRIVATE|unix.MAP_GROWSDOWN)
	mapped("memory that may go away", 1<<20, data, unix.MAP_DROPPABLE)
	mapped("memory that runs", 1<<20, runs, unix.MAP_PRIVATE)
	mapped("a gigabyte", 1<<30, data, unix.MAP_PRIVATE)
	mapped("five gigabytes of addresses", 5<<30, unix.PROT_READ, unix.MAP_PRIVATE|unix.MAP_NORESERVE)
	// The limit on data doesn't count what replaces a reservation. So it's refused if it's large, and
	// small ones come to an end soon.
	const gigabyte, piece = 1 << 30, 64 << 20
	reserved, _, _ := unix.RawSyscall6(unix.SYS_MMAP, 0, gigabyte, unix.PROT_NONE, unix.MAP_PRIVATE|unix.MAP_ANON, ^uintptr(0), 0)
	over := func(at, size uintptr) unix.Errno {
		_, _, e := unix.RawSyscall6(unix.SYS_MMAP, at, size, data, unix.MAP_PRIVATE|unix.MAP_ANON|unix.MAP_FIXED, ^uintptr(0), 0)
		return e
	}
	atOnce, inPieces := over(reserved, gigabyte), unix.Errno(0)
	for n := uintptr(0); n < gigabyte/piece && inPieces == 0; n++ {
		inPieces = over(reserved+n*piece, piece)
	}
	_, _, _ = unix.RawSyscall(unix.SYS_MUNMAP, reserved, gigabyte, 0) // Go needs some again
	ended("a gigabyte of what's reserved", atOnce)
	ended("more than the limit in pieces", inPieces)
	// The count of the data can be got around with this one, from both sides.
	pages, _, _ := unix.RawSyscall6(unix.SYS_MMAP, 0, 1<<20, unix.PROT_NONE, unix.MAP_PRIVATE|unix.MAP_ANON, ^uintptr(0), 0)
	call("making addresses writable", unix.SYS_MPROTECT, pages, 1<<20, data)
	call("hiding memory from the count", unix.SYS_MPROTECT, pages, 1<<20, unix.PROT_NONE)
	call("making its own memory run", unix.SYS_MPROTECT, at&^4095, 4096, runs)
	call("making its own memory run, in the engine's way", unix.SYS_MPROTECT, pages, 4096, unix.PROT_READ|unix.PROT_EXEC)
	call("moving memory", unix.SYS_MREMAP, at&^4095, 4096, 1<<30, unix.MREMAP_MAYMOVE)
	call("memory of System V", unix.SYS_SHMGET, 0, 1<<20, unix.IPC_CREAT|0o600)
	call("keeping memory", unix.SYS_MLOCK, at&^4095, 4096)

	call("more files", unix.SYS_PRLIMIT64, 0, unix.RLIMIT_NOFILE, at, 0)
	call("being looked into", unix.SYS_PRCTL, unix.PR_SET_DUMPABLE, 1)
	call("another filter", unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, at)
	call("another filter, in the lock's way", unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC, at)
	call("a higher priority", unix.SYS_SETPRIORITY, unix.PRIO_PROCESS, 0, ^uintptr(19))
	call("other processors", unix.SYS_SCHED_SETAFFINITY, 0, 8, at)
	call("the time", unix.SYS_CLOCK_SETTIME, 0, at)
	call("a program in the kernel", unix.SYS_BPF, 0, at, 128)
	call("events of the kernel", unix.SYS_PERF_EVENT_OPEN, at, 0, ^uintptr(0), ^uintptr(0), 0)
	call("faults in user space", unix.SYS_USERFAULTFD, 0)
	call("keys", unix.SYS_KEYCTL, 0, 0)
	call("a mount", unix.SYS_MOUNT, name, name, 0, 0, 0)
	call("a name for the computer", unix.SYS_SETHOSTNAME, name, 4)

	// What it may still do, so that the refusals above aren't only a broken test.
	call("its own number", unix.SYS_GETPID)
	call("a signal to itself", unix.SYS_TGKILL, uintptr(self), uintptr(self), 0)
	done := make(chan bool)
	for range 8 {
		go func() { runtime.LockOSThread(); done <- true }()
	}
	for range 8 {
		<-done
	}
	try("threads", nil)
	out, _ := json.Marshal(map[string]any{"locked": fmt.Sprint(locked), "tried": said})
	_, _ = os.Stdout.Write(out)
}

func cstring(s string) []byte { return append([]byte(s), 0) }

// lock closes this process as a real one of that role is while foreign code runs in it. For a module
// that's after the engine has put machine code into its place, which here does nothing but return.
func lock(name string) error {
	role, ok := cage.Named(name)
	if !ok {
		return fmt.Errorf("there's no role %q", name)
	}
	if err := cage.Lock(role); err != nil {
		return err
	}
	if role == cage.Module {
		const size = 80 << 20 // the largest there may be
		code, err := unix.Mmap(-1, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
		if err != nil {
			return fmt.Errorf("machine code: %w", err)
		}
		n := copy(code, map[string][]byte{"amd64": {0xc3}, "arm64": {0xc0, 0x03, 0x5f, 0xd6}}[runtime.GOARCH])
		if err := unix.Mprotect(code, unix.PROT_READ|unix.PROT_EXEC); err != nil {
			return fmt.Errorf("machine code: %w", err)
		}
		run(code[:n])
	}
	return cage.Seal(role)
}

// run jumps into some memory.
func run(code []byte) {
	start := unsafe.Pointer(&code[0])
	f := unsafe.Pointer(&start)
	(*(*func())(unsafe.Pointer(&f)))()
}

// grab takes memory until the kernel gives no more, over a reservation, where the limit isn't asked
// before but after. It tries to hide each piece from the count, and prints how many MB it could write to.
func grab(role string) {
	locked := lock(role)
	const addresses, data, private = 2 << 30, unix.PROT_READ | unix.PROT_WRITE, unix.MAP_PRIVATE | unix.MAP_ANON | unix.MAP_NORESERVE
	start, _, e := unix.RawSyscall6(unix.SYS_MMAP, 0, addresses, unix.PROT_NONE, private, ^uintptr(0), 0)
	if e != 0 {
		fmt.Println("no addresses:", e)
		return
	}
	got := uintptr(0)
	for size := uintptr(256 << 20); size >= 4096; size /= 2 {
		// The largest piece that a role may have at once needn't be a power of two.
		for _, size := range []uintptr{size, size / 4 * 3, size / 8 * 5} {
			for size = size &^ 4095; size > 0 && got+size <= addresses; got += size {
				if _, _, e := unix.RawSyscall6(unix.SYS_MMAP, start+got, size, data, private|unix.MAP_FIXED, ^uintptr(0), 0); e != 0 {
					break
				}
				for _, protection := range []uintptr{unix.PROT_NONE, unix.PROT_READ, unix.PROT_READ | unix.PROT_EXEC} {
					_, _, _ = unix.RawSyscall(unix.SYS_MPROTECT, start+got, size, protection)
				}
			}
		}
	}
	_, _, _ = unix.RawSyscall(unix.SYS_MUNMAP, start, addresses, 0) // Go needs some to print
	fmt.Println(locked, got>>20)
}

// crash does what ends a process, each way in one of its own.
func crash(how, role string) {
	if err := lock(role); err != nil {
		fmt.Println("locked:", err)
		return
	}
	switch how {
	case "x32":
		_, _, e := unix.RawSyscall(0x40000000|unix.SYS_GETPID, 0, 0, 0)
		fmt.Println("worked", e)
	case "code": // its own, where the engine would put some
		code, err := unix.Mmap(-1, 0, 4096, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
		if err != nil {
			fmt.Println(err)
			return
		}
		n := copy(code, map[string][]byte{"amd64": {0xc3}, "arm64": {0xc0, 0x03, 0x5f, 0xd6}}[runtime.GOARCH])
		_ = unix.Mprotect(code, unix.PROT_READ|unix.PROT_EXEC)
		run(code[:n])
		fmt.Println("worked")
	case "i386":
		fmt.Println("worked", i386(20)) // getpid
	case "memory":
		var all [][]byte
		for n := 0; ; n++ {
			b := make([]byte, 1<<20)
			for i := 0; i < len(b); i += 4096 {
				b[i] = 1
			}
			all = append(all, b)
			if len(all) > 400 {
				fmt.Println("worked, with more than 400 MB")
				return
			}
		}
	}
}
