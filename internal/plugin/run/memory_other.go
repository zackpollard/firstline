//go:build !linux

package run

// memory isn't known here, where only authors try their own plugins.
func memory() uint64 { return 0 }
