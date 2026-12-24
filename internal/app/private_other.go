//go:build !linux

package app

// hideMemory has nothing to do where one process can't read another one's memory without more rights.
func hideMemory() error { return nil }
