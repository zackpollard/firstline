//go:build !linux || !(amd64 || arm64) || cgo || race

package cage

// Lock can't do anything on another system. It can't in a build with cgo or with the race detector
// either, because both need more calls than the filter lets through.
func Lock(Role) error { return ErrCannot }

// Seal has nothing to add to that.
func Seal(Role) error { return ErrCannot }
