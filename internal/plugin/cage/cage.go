// Package cage takes away from this process what running a plugin's code doesn't need: files,
// sockets, other programs and memory without end. It's for good, needs no root and no capability,
// and holds for the threads that are there already.
//
// It's the second wall. The first is the language, which has no way to ask for any of that.
package cage

import "errors"

// Role is what a process is for. Each has limits and a filter of its own.
type Role struct {
	name string
	// memory is what it may take for data, the engine and Go's own included.
	memory uint64
}

// Script is a process that runs JavaScript. Nothing in it ever has to turn memory into code.
var Script = Role{name: "script", memory: 192 << 20}

// Named returns the role that a process was started for.
func Named(name string) (Role, bool) {
	if name == Script.name {
		return Script, true
	}
	return Role{}, false
}

func (r Role) String() string { return r.name }

// ErrCannot is a computer or a build that has no lock. Whoever started the process decides what
// that means, so it has to be told.
var ErrCannot = errors.New("this process can't be locked here")
