//go:build amd64 || arm64

package cage

import (
	"slices"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

const (
	pass   = uint32(unix.SECCOMP_RET_ALLOW)
	deny   = uint32(unix.SECCOMP_RET_ERRNO) | uint32(unix.EPERM)
	absent = uint32(unix.SECCOMP_RET_ERRNO) | uint32(unix.ENOSYS)
	done   = uint32(unix.SECCOMP_RET_ERRNO) // error 0: the kernel does nothing, and the caller hears that it worked
	kill   = uint32(unix.SECCOMP_RET_KILL_PROCESS)
)

// thread are the flags that Go starts a thread with, beside what a processor needs. Anything else
// could be a process.
const thread = unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_SYSVSEM | unix.CLONE_THREAD

// allowed is what Go's runtime calls, whatever the arguments are.
var allowed = slices.Concat(ownAllowed, []uint32{
	unix.SYS_READ, unix.SYS_WRITE, unix.SYS_CLOSE,
	unix.SYS_MUNMAP, unix.SYS_MADVISE,
	unix.SYS_RT_SIGACTION, unix.SYS_RT_SIGPROCMASK, unix.SYS_RT_SIGRETURN, unix.SYS_SIGALTSTACK,
	unix.SYS_FUTEX, unix.SYS_SCHED_YIELD, unix.SYS_NANOSLEEP, unix.SYS_RESTART_SYSCALL,
	unix.SYS_CLOCK_GETTIME, unix.SYS_GETTIMEOFDAY,
	unix.SYS_GETPID, unix.SYS_GETTID, unix.SYS_GETRANDOM,
	unix.SYS_EPOLL_CTL, unix.SYS_EPOLL_PWAIT,
	unix.SYS_EXIT, unix.SYS_EXIT_GROUP,
})

// The filter reads a struct seccomp_data: the call's number, the processor and the arguments, of
// which the lower halves come first on both processors.
func load(offset uint32) bpf.Instruction { return bpf.LoadAbsolute{Off: offset, Size: 4} }
func arg(n uint32) bpf.Instruction       { return load(16 + 8*n) }
func upper(n uint32) bpf.Instruction     { return load(20 + 8*n) }
func ret(v uint32) bpf.Instruction       { return bpf.RetConstant{Val: v} }

// only gives this verdict if the bits of an argument that count are exactly these, and refuses the rest.
func only(n, bits, want, verdict uint32) []bpf.Instruction {
	return []bpf.Instruction{arg(n), bpf.ALUOpConstant{Op: bpf.ALUOpAnd, Val: bits}, bpf.JumpIf{Cond: bpf.JumpEqual, Val: want, SkipTrue: 1}, ret(deny), ret(verdict)}
}

// rules let through what's listed and refuse the rest. A refused call returns an error, so Go
// carries on without what it can do without.
//
// Memory comes in pieces of a limited size, because the limit on data lets everything through that
// replaces a reservation, however large it is, and notices only the next time. So a process can have one
// piece beyond its limit, and no more.
//
// mprotect gets around the same limit, which counts what can be written to: a process could write to
// memory and then hide it from the count, and when it has used up its addresses, the kernel doesn't even
// ask how much there is. Go wants it for debugging only. The engine for modules wants it for one thing,
// to run what it has written, and what that means is up to the role.
func (r Role) rules(pid uint32) []bpf.Instruction {
	code := []bpf.Instruction{
		// The same numbers mean other calls to another processor's programs, which this one can run too.
		load(4), bpf.JumpIf{Cond: bpf.JumpEqual, Val: arch, SkipTrue: 1}, ret(kill), load(0),
		bpf.JumpIf{Cond: bpf.JumpLessThan, Val: 0x40000000, SkipTrue: 1}, ret(kill),
	}
	add := func(call uint32, body ...bpf.Instruction) {
		code = append(code, bpf.JumpIf{Cond: bpf.JumpEqual, Val: call, SkipFalse: uint8(len(body))})
		code = append(code, body...)
	}
	// is lets the call through if the bits of an argument that count are exactly these.
	is := func(n, bits, want uint32) []bpf.Instruction { return only(n, bits, want, pass) }
	noCode := []bpf.Instruction{arg(2), bpf.JumpIf{Cond: bpf.JumpBitsNotSet, Val: unix.PROT_EXEC, SkipTrue: 1}, ret(deny)}

	inPieces := []bpf.Instruction{
		arg(2), bpf.JumpIf{Cond: bpf.JumpBitsNotSet, Val: unix.PROT_WRITE, SkipTrue: 6}, // only addresses
		upper(1), bpf.JumpIf{Cond: bpf.JumpEqual, Val: 0, SkipTrue: 1}, ret(deny),
		arg(1), bpf.JumpIf{Cond: bpf.JumpLessOrEqual, Val: r.piece, SkipTrue: 1}, ret(deny),
	}

	add(unix.SYS_CLONE, is(0, 0xffffffff, threadFlags)...)
	// The filter can't look at what clone3 points to. Go doesn't need it, and asks for clone.
	add(unix.SYS_CLONE3, ret(absent))
	// Go interrupts its own threads with a signal.
	add(unix.SYS_TGKILL, is(0, 0xffffffff, pid)...)
	// No limit counts shared memory or a stack that grows by itself, and the container's own limit leaves
	// out huge pages.
	add(unix.SYS_MMAP, slices.Concat(noCode, inPieces, is(3, unix.MAP_TYPE|unix.MAP_GROWSDOWN|unix.MAP_HUGETLB, unix.MAP_PRIVATE))...)
	switch r.code {
	case pretend:
		add(unix.SYS_MPROTECT, only(2, 0xffffffff, unix.PROT_READ|unix.PROT_EXEC, done)...)
	case untilSeal:
		add(unix.SYS_MPROTECT, is(2, 0xffffffff, unix.PROT_READ|unix.PROT_EXEC)...)
		add(unix.SYS_SECCOMP, slices.Concat(
			[]bpf.Instruction{arg(1), bpf.JumpIf{Cond: bpf.JumpEqual, Val: unix.SECCOMP_FILTER_FLAG_TSYNC, SkipTrue: 1}, ret(deny)},
			is(0, 0xffffffff, unix.SECCOMP_SET_MODE_FILTER))...)
	}
	add(unix.SYS_FCNTL, is(1, 0xffffffff, unix.F_GETFL)...)
	for _, n := range allowed {
		add(n, ret(pass))
	}
	return append(code, ret(deny))
}
