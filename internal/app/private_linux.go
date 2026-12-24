package app

import "golang.org/x/sys/unix"

// hideMemory closes this process's memory and environment, where its settings and secrets are, to
// every other process of the same user. The code of a plugin runs in one.
func hideMemory() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) }
