//go:build wasip1

package firstline

import (
	"runtime/debug"
	"sync"
	"unsafe"
)

// By itself Go lets garbage grow to the size of what's in use before it cleans up, and a module that holds
// 30 MB ends at its limit of 64 MB. This lets it hold 50.
func init() { debug.SetMemoryLimit(48 << 20) }

//go:wasmimport firstline_1 call
func hostCall(head unsafe.Pointer, headLength uint32, body unsafe.Pointer, bodyLength uint32) uint64

//go:wasmimport firstline_1 take
func hostTake(head, body unsafe.Pointer)

//go:wasmexport firstline
func run(head, body uint32) { say(serve(take(head, body))) }

// say tells Firstline something that has no answer.
func say(s said, body []byte) { tell(s, body) }

// Firstline keeps only the last answer. Making room for it can let another goroutine run.
var talking sync.Mutex

func tell(s said, body []byte) ([]byte, []byte) {
	head := encode(s)
	talking.Lock()
	defer talking.Unlock()
	n := hostCall(at(head), uint32(len(head)), at(body), uint32(len(body)))
	if s.Op != "http" {
		return nil, nil
	}
	return take(uint32(n>>32), uint32(n))
}

// ask sends a request and returns what came back.
func ask(s said, body []byte) (heard, []byte) {
	raw, rest := tell(s, body)
	return readAnswer(raw), rest
}

func take(head, body uint32) ([]byte, []byte) {
	h, b := make([]byte, head), make([]byte, body)
	hostTake(at(h), at(b))
	return h, b
}

func at(b []byte) unsafe.Pointer {
	if len(b) == 0 {
		return nil
	}
	return unsafe.Pointer(&b[0])
}
