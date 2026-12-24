//go:build !linux || !(amd64 || arm64)

package run

// serve is only for a test of what the kernel does.
func serve(string) {}
