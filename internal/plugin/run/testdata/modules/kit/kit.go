// Package kit is the least that a module in Go needs to talk with Firstline. The tests have one of their
// own, so that they still fail if the real kits and the engine change together.
package kit

import (
	"encoding/json"
	"runtime"
	"unsafe"
)

//go:wasmimport firstline_1 call
func hostCall(head unsafe.Pointer, headLength uint32, body unsafe.Pointer, bodyLength uint32) uint64

//go:wasmimport firstline_1 take
func hostTake(head, body unsafe.Pointer)

// Call is what Firstline begins with.
type Call struct {
	Kind     string
	Fn       string
	Settings map[string]any
	Unread   []string
	State    json.RawMessage
	In       json.RawMessage
	Body     []byte `json:"-"`
}

// Run is the module. It returns an answer, or what else belongs into the last head.
var Run func(*Call) (answer any, more map[string]any)

//go:wasmexport firstline
func firstline(head, body uint32) {
	h, b := take(head, body)
	c := &Call{Body: b}
	if err := json.Unmarshal(h, c); err != nil {
		panic(err)
	}
	answer, more := Run(c)
	end := map[string]any{"op": "done"}
	for k, v := range more {
		end[k] = v
	}
	var out []byte
	if answer != nil {
		out, _ = json.Marshal(answer)
	}
	Say(end, out)
}

// Say says something, and returns the answer.
func Say(head any, body []byte) (json.RawMessage, []byte) {
	h, err := json.Marshal(head)
	if err != nil {
		panic(err)
	}
	n := Raw(at(h), uint32(len(h)), at(body), uint32(len(body)))
	runtime.KeepAlive(h)
	runtime.KeepAlive(body)
	return take(uint32(n>>32), uint32(n))
}

// Raw is the call itself, and Take the other one.
func Raw(head unsafe.Pointer, headLength uint32, body unsafe.Pointer, bodyLength uint32) uint64 {
	return hostCall(head, headLength, body, bodyLength)
}

func Take(head, body unsafe.Pointer) { hostTake(head, body) }

func take(head, body uint32) ([]byte, []byte) {
	h, b := make([]byte, head), make([]byte, body)
	if head+body > 0 {
		hostTake(at(h), at(b))
	}
	return h, b
}

func at(b []byte) unsafe.Pointer { return unsafe.Pointer(unsafe.SliceData(b)) }

// Answer is what comes back for a request.
type Answer struct {
	Status  int
	Headers map[string]string
	Cookies []string
	Problem *struct{ Kind, Text string }
	Body    []byte `json:"-"`
}

// Fetch sends a request.
func Fetch(method, url string, headers map[string]string, body []byte) Answer {
	head := map[string]any{"op": "http", "method": method, "url": url}
	if len(headers) > 0 {
		head["headers"] = headers
	}
	h, b := Say(head, body)
	a := Answer{Body: b}
	if err := json.Unmarshal(h, &a); err != nil {
		panic(err)
	}
	return a
}
