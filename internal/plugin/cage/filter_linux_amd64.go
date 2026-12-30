package cage

import "golang.org/x/sys/unix"

const (
	arch        = unix.AUDIT_ARCH_X86_64
	threadFlags = thread | unix.CLONE_SETTLS
)

var ownAllowed = []uint32{unix.SYS_EPOLL_WAIT}
