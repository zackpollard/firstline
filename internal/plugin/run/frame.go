// Package run starts the processes that plugins run in, and does for them what they ask for. The
// server's side never believes what a process says, and never waits for it without a limit.
package run

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// The server and the child are the same binary, so these can change with any release.
type kind byte

const (
	kReady  kind = iota + 1 // from the child, once: whether it's locked
	kLoad                   // to it, once: the code
	kLoaded                 // from it, once: whether the code is ready to run
	kOpen                   // to it: a session begins
	kCall                   // to it: a session's next call
	kAsk                    // from it, during a call
	kAnswer                 // to it, for an ask
	kDone                   // from it: the end of a call
	kStop                   // to it: end the call now
	kClose                  // to it: the session is over
	kKept                   // to it, before the code of a module: its machine code
	kKeep                   // from one that compiles, instead of kLoaded: machine code
)

// frame is one message, with raw bytes beside its JSON. What each kind may hold is checked before
// any of it is read.
type frame struct {
	kind
	session, call uint32
	head          []byte
	body          []byte
}

type ready struct {
	Locked bool `json:"locked"`
}

type loaded struct {
	// Locked says that the lock is as it has to be while foreign code runs.
	Locked bool    `json:"locked"`
	Crash  *string `json:"crash,omitempty"`
	// Stale means that the machine code is no good, and says nothing about the module.
	Stale bool `json:"stale,omitempty"`
}

type keep struct {
	Digest string  `json:"digest,omitempty"` // SHA-256 of the unpacked module, in hex
	Crash  *string `json:"crash,omitempty"`
}

type calling struct {
	Fn string          `json:"fn"`
	In json.RawMessage `json:"in,omitempty"`
	// Text says that the body is a text of the input, which may be empty.
	Text bool `json:"text,omitempty"`
}

type done struct {
	Problem *api.Problem `json:"problem,omitempty"`
	Crash   *string      `json:"crash,omitempty"`
	// Short says that it crashed without memory that other calls had.
	Short bool            `json:"short,omitempty"`
	Said  string          `json:"said,omitempty"`
	State json.RawMessage `json:"state,omitempty"`
}

const (
	headerSize = 17
	// mostHead is the JSON of any frame from the child. The largest is a done with a full log and
	// a full state, where JSON can need six bytes for one.
	mostHead = 1 << 20
	// mostKept is machine code as it's kept, which is packed.
	mostKept = 24 << 20
	// writeTime is how long a write waits for a child that doesn't read.
	writeTime = 5 * time.Second
)

type pipe struct {
	mu sync.Mutex
	w  *os.File
	r  *bufio.Reader
	// stuck is called when a write takes too long, and has to end it.
	stuck func()
}

func newPipe(r io.Reader, w *os.File, stuck func()) *pipe {
	return &pipe{w: w, r: bufio.NewReaderSize(r, 64<<10), stuck: stuck}
}

// send writes one frame, and gives up after a while. Waiting for somebody else's frame counts too.
func (p *pipe) send(patience time.Duration, is kind, session, call uint32, head any, body []byte) error {
	var raw []byte
	if head != nil {
		var err error
		if raw, err = json.Marshal(head); err != nil {
			return err
		}
	}
	first := make([]byte, headerSize, headerSize+len(raw))
	first[0] = byte(is)
	for i, n := range []uint32{session, call, uint32(len(raw)), uint32(len(body))} {
		binary.LittleEndian.PutUint32(first[1+4*i:], n)
	}
	if p.stuck != nil {
		// A deadline on the pipe would be simpler, and doesn't work on Windows.
		defer time.AfterFunc(patience, p.stuck).Stop()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.w.Write(append(first, raw...)); err != nil {
		return err
	}
	if len(body) == 0 {
		return nil
	}
	_, err := p.w.Write(body)
	return err
}

// size is what a frame says about itself before it comes.
type size struct {
	kind
	session, call uint32
	head, body    int64
}

func (p *pipe) next() (s size, err error) {
	var h [headerSize]byte
	if _, err = io.ReadFull(p.r, h[:]); err != nil {
		return s, err
	}
	n := func(i int) uint32 { return binary.LittleEndian.Uint32(h[1+4*i:]) }
	return size{kind(h[0]), n(0), n(1), int64(n(2)), int64(n(3))}, nil
}

func (p *pipe) read(s size) (frame, error) {
	raw := make([]byte, s.head+s.body)
	_, err := io.ReadFull(p.r, raw)
	return frame{s.kind, s.session, s.call, raw[:s.head:s.head], raw[s.head:]}, err
}

var errStrange = errors.New("the plugin's process sent something that makes no sense")
