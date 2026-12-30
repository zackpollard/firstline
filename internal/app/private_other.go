//go:build !linux

package app

// HideMemory has nothing to do where one process can't read another one's memory without more rights.
func HideMemory() error { return nil }
