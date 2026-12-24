package cage

import "golang.org/x/sys/unix"

const (
	arch        = unix.AUDIT_ARCH_AARCH64
	threadFlags = thread
)

var ownAllowed []uint32
