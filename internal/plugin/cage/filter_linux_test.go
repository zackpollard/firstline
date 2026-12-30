//go:build amd64 || arm64

package cage

import (
	"encoding/binary"
	"testing"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

const (
	pid     = 4242
	anon    = unix.MAP_PRIVATE | unix.MAP_ANON
	data    = unix.PROT_READ | unix.PROT_WRITE
	runs    = unix.PROT_READ | unix.PROT_EXEC
	numbers = 1024
)

func judge(t *testing.T, vm *bpf.VM, processor, call uint32, args ...uint64) uint32 {
	t.Helper()
	b := make([]byte, 64)
	binary.BigEndian.PutUint32(b, call) // bpf's machine reads this order, and the kernel its own
	binary.BigEndian.PutUint32(b[4:], processor)
	for i, a := range args {
		binary.BigEndian.PutUint32(b[16+8*i:], uint32(a))
		binary.BigEndian.PutUint32(b[20+8*i:], uint32(a>>32))
	}
	n, err := vm.Run(b)
	if err != nil {
		t.Fatal(err)
	}
	return uint32(n)
}

// The attacks in ../run ask the kernel itself. This finds a hole in the list on any computer.
func TestTheFilter(t *testing.T) {
	for _, r := range []Role{Script, Module, CompileNew, CompileKnown} {
		t.Run(r.String(), func(t *testing.T) { testFilter(t, r) })
	}
}

// others are what the filter of a role says differently from a script's.
var others = map[string]map[string]uint32{
	"module":        {"more memory than that": pass, "a module's machine code": pass, "making memory run": pass, "one more filter": pass},
	"compile-new":   {"more memory than that": pass, "a module's machine code": pass, "making memory run": done},
	"compile-known": {"more memory than that": pass, "a module's machine code": pass, "making memory run": done},
}

func testFilter(t *testing.T, r Role) {
	vm, err := bpf.NewVM(r.rules(pid))
	if err != nil {
		t.Fatal(err)
	}
	other := others[r.String()]
	used := 0
	for _, c := range []struct {
		what string
		call uint32
		args []uint64
		want uint32
	}{
		{"a thread", unix.SYS_CLONE, []uint64{threadFlags}, pass},
		{"a process", unix.SYS_CLONE, []uint64{uint64(unix.SIGCHLD)}, deny},
		{"a process that shares all memory", unix.SYS_CLONE, []uint64{unix.CLONE_VM | unix.CLONE_VFORK}, deny},
		{"a thread in a namespace of its own", unix.SYS_CLONE, []uint64{threadFlags | unix.CLONE_NEWNET}, deny},
		{"a thread, in the half that doesn't count", unix.SYS_CLONE, []uint64{threadFlags << 32}, deny},
		{"clone3", unix.SYS_CLONE3, nil, absent},
		{"a signal to itself", unix.SYS_TGKILL, []uint64{pid, 1, 23}, pass},
		{"a signal to another", unix.SYS_TGKILL, []uint64{1, 1, 9}, deny},
		{"a signal to everybody", unix.SYS_TGKILL, []uint64{^uint64(0), 1, 9}, deny},
		{"memory", unix.SYS_MMAP, []uint64{0, 4096, data, anon}, pass},
		{"memory at an address", unix.SYS_MMAP, []uint64{0, 4096, data, anon | unix.MAP_FIXED}, pass},
		{"as much memory as Go takes at once", unix.SYS_MMAP, []uint64{0, 64 << 20, data, anon}, pass},
		{"more memory than that", unix.SYS_MMAP, []uint64{0, 64<<20 + 4096, data, anon | unix.MAP_FIXED}, deny},
		{"a module's machine code", unix.SYS_MMAP, []uint64{0, 96 << 20, data, anon}, deny},
		{"more memory than that and a module's code", unix.SYS_MMAP, []uint64{0, 96<<20 + 4096, data, anon}, deny},
		{"more, in the half that doesn't count", unix.SYS_MMAP, []uint64{0, 1<<32 + 4096, data, anon}, deny},
		{"addresses without memory", unix.SYS_MMAP, []uint64{0, 1 << 30, unix.PROT_NONE, anon}, pass},
		{"shared memory", unix.SYS_MMAP, []uint64{0, 4096, data, unix.MAP_SHARED | unix.MAP_ANON}, deny},
		{"shared memory, checked", unix.SYS_MMAP, []uint64{0, 4096, data, unix.MAP_SHARED_VALIDATE | unix.MAP_ANON}, deny},
		{"memory that can go away", unix.SYS_MMAP, []uint64{0, 4096, data, unix.MAP_DROPPABLE | unix.MAP_ANON}, deny},
		{"memory that grows down", unix.SYS_MMAP, []uint64{0, 4096, data, anon | unix.MAP_GROWSDOWN}, deny},
		{"huge pages", unix.SYS_MMAP, []uint64{0, 2 << 20, data, anon | unix.MAP_HUGETLB}, deny},
		{"memory that runs", unix.SYS_MMAP, []uint64{0, 4096, runs, anon}, deny},
		{"memory that runs and can be written to", unix.SYS_MMAP, []uint64{0, 4096, runs | data, anon}, deny},
		{"making memory run", unix.SYS_MPROTECT, []uint64{0, 4096, runs}, deny},
		{"making memory run and writable", unix.SYS_MPROTECT, []uint64{0, 4096, runs | data}, deny},
		{"making memory only run", unix.SYS_MPROTECT, []uint64{0, 4096, unix.PROT_EXEC}, deny},
		{"making a stack run", unix.SYS_MPROTECT, []uint64{0, 4096, runs | unix.PROT_GROWSDOWN}, deny},
		{"making memory run, with more in the half that doesn't count", unix.SYS_MPROTECT, []uint64{0, 4096, runs << 32}, deny},
		{"making memory writable", unix.SYS_MPROTECT, []uint64{0, 4096, data}, deny},
		{"hiding memory from the count", unix.SYS_MPROTECT, []uint64{0, 4096, unix.PROT_NONE}, deny},
		{"one more filter", unix.SYS_SECCOMP, []uint64{unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC}, deny},
		{"a filter for one thread", unix.SYS_SECCOMP, []uint64{unix.SECCOMP_SET_MODE_FILTER, 0}, deny},
		{"a filter that somebody else answers for", unix.SYS_SECCOMP, []uint64{unix.SECCOMP_SET_MODE_FILTER, unix.SECCOMP_FILTER_FLAG_TSYNC | unix.SECCOMP_FILTER_FLAG_NEW_LISTENER}, deny},
		{"no calls any more", unix.SYS_SECCOMP, []uint64{unix.SECCOMP_SET_MODE_STRICT, unix.SECCOMP_FILTER_FLAG_TSYNC}, deny},
		{"asking how a file is open", unix.SYS_FCNTL, []uint64{0, unix.F_GETFL}, pass},
		{"copying a file", unix.SYS_FCNTL, []uint64{0, unix.F_DUPFD}, deny},
		{"changing how a file is open", unix.SYS_FCNTL, []uint64{0, unix.F_SETFL}, deny},
		{"a call of x32", 0x40000000 | unix.SYS_READ, nil, kill},
		{"no call at all", 0xffffffff, nil, kill},
	} {
		want := c.want
		if v, ok := other[c.what]; ok {
			want = v
			used++
		}
		if got := judge(t, vm, arch, c.call, c.args...); got != want {
			t.Errorf("%s: %#x, want %#x", c.what, got, want)
		}
		if c.want == pass && want != pass {
			t.Errorf("%s: a sealed process needs it, and couldn't do it", c.what)
		}
	}
	if used != len(other) {
		t.Errorf("%d of %d differences belong to nothing here", len(other)-used, len(other))
	}
	for name, processor := range map[string]uint32{"i386": unix.AUDIT_ARCH_I386, "arm": unix.AUDIT_ARCH_ARM, "x86-64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64} {
		if processor != arch && judge(t, vm, processor, unix.SYS_READ) != kill {
			t.Errorf("a program for %s can read", name)
		}
	}
	// With nothing in its arguments only what's always allowed gets through, so a new line in the
	// list has to be written here too.
	if want := 22 + len(ownAllowed); len(allowed) != want {
		t.Errorf("%d calls are allowed, want %d", len(allowed), want)
	}
	through := 0
	for call := range uint32(numbers) {
		if judge(t, vm, arch, call) == pass {
			through++
		}
	}
	if want := len(allowed); through != want {
		t.Errorf("%d calls get through, want %d", through, want)
	}
	for name, call := range map[string]uint32{
		"openat": unix.SYS_OPENAT, "openat2": unix.SYS_OPENAT2, "socket": unix.SYS_SOCKET, "connect": unix.SYS_CONNECT,
		"execve": unix.SYS_EXECVE, "execveat": unix.SYS_EXECVEAT, "ptrace": unix.SYS_PTRACE, "kill": unix.SYS_KILL, "tkill": unix.SYS_TKILL,
		"process_vm_readv": unix.SYS_PROCESS_VM_READV, "pidfd_open": unix.SYS_PIDFD_OPEN, "pidfd_getfd": unix.SYS_PIDFD_GETFD,
		"memfd_create": unix.SYS_MEMFD_CREATE, "shmget": unix.SYS_SHMGET, "shmat": unix.SYS_SHMAT, "mremap": unix.SYS_MREMAP,
		"io_uring_setup": unix.SYS_IO_URING_SETUP, "bpf": unix.SYS_BPF, "prctl": unix.SYS_PRCTL, "seccomp": unix.SYS_SECCOMP,
		"prlimit64": unix.SYS_PRLIMIT64, "setrlimit": unix.SYS_SETRLIMIT, "setpriority": unix.SYS_SETPRIORITY, "unshare": unix.SYS_UNSHARE,
		"dup": unix.SYS_DUP, "pipe2": unix.SYS_PIPE2, "sendmsg": unix.SYS_SENDMSG, "recvmsg": unix.SYS_RECVMSG, "ioctl": unix.SYS_IOCTL,
	} {
		if judge(t, vm, arch, call) != deny {
			t.Errorf("%s isn't refused", name)
		}
	}
}
