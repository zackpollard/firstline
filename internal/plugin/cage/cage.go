// Package cage takes away from this process what running a plugin's code doesn't need: files,
// sockets, other programs and memory without end. It's for good, needs no root and no capability,
// and holds for the threads that are there already.
//
// It's the second wall. The first is the language, which has no way to ask for any of that.
package cage

import (
	"errors"
	"slices"
)

// Role is what a process is for. Each has limits and a filter of its own.
type Role struct {
	name string
	// memory is what it may take for data, the engine and Go's own included.
	memory uint64
	// piece is how much of that it may take in one go, before Seal.
	piece uint32
	// seconds of a processor are all that it gets in its life, or 0 for as many as it needs.
	seconds uint64
	code    codeRule
}

// codeRule is what happens when a process wants to run memory that it has written to.
type codeRule int

const (
	never     codeRule = iota
	pretend            // it's told that this worked, and nothing has changed
	untilSeal          // it can, until Seal
)

const mega = 1 << 20

// These are the roles there are. A module needs more memory than a script, and making machine code of
// one the most.
//
// A module's machine code is one piece of memory with four times the size of the module, and that's the
// only thing that needs more than Go takes at once. 96 MB are enough for the largest module there may be.
var (
	// Script is a process that runs JavaScript. Nothing in it ever has to turn memory into code.
	Script = Role{name: "script", memory: 192 * mega, piece: 64 * mega}
	// Module is one that runs a WebAssembly module, from machine code that another process has made. It
	// has to be sealed between the two. About 65 MB of this are addresses that Go sets aside and hardly
	// uses, so what's left is for two calls with all that a module may have, and for the process itself.
	Module = Role{name: "module", memory: 272 * mega, piece: 96 * mega, code: untilSeal}
	// CompileNew and CompileKnown make that machine code, and run none of it. The first is for a module
	// that somebody wants to install, and the second for one that was let in: it mustn't fail on a busy
	// day, or because a new release of Firstline takes a little more. Below what it needs a process
	// sometimes gets through, so the first is above that for the libraries that a module is made for.
	CompileNew   = Role{name: "compile-new", memory: 352 * mega, piece: 96 * mega, seconds: 20, code: pretend}
	CompileKnown = Role{name: "compile-known", memory: 384 * mega, piece: 96 * mega, seconds: 40, code: pretend}
)

// Named returns the role that a process was started for.
func Named(name string) (Role, bool) {
	all := []Role{Script, Module, CompileNew, CompileKnown}
	if n := slices.IndexFunc(all, func(r Role) bool { return r.name == name }); n >= 0 {
		return all[n], true
	}
	return Role{}, false
}

func (r Role) String() string { return r.name }

// Seconds is how much of a processor it gets in its life, or 0 if nobody counts.
func (r Role) Seconds() uint64 { return r.seconds }

// ErrCannot is a computer or a build that has no lock. Whoever started the process decides what
// that means, so it has to be told.
var ErrCannot = errors.New("this process can't be locked here")
