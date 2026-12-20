package runner

import (
	"bytes"
	"errors"
)

// Filter whole lines before limiting output so a match in the middle of a
// large journal is retained. A Docker frame may end in the middle of a line.
type capture struct {
	grep       string
	line       []byte
	head, tail []byte
	next       int
}

func (b *capture) Write(p []byte) (int, error) {
	if b.grep == "" {
		b.keep(p)
		return len(p), nil
	}
	n := len(p)
	for len(p) > 0 {
		end := bytes.IndexByte(p, '\n') + 1
		size := end
		if end == 0 {
			size = len(p)
		}
		if len(b.line)+size > 1<<20 {
			return n - len(p), errors.New("log line too long to filter")
		}
		b.line = append(b.line, p[:size]...)
		p = p[size:]
		if end > 0 {
			b.finishLine()
		}
	}
	return n, nil
}

func (b *capture) finishLine() {
	if len(b.line) > 0 && bytes.Contains(b.line, []byte(b.grep)) {
		b.keep(b.line)
	}
	b.line = b.line[:0]
}

// Keep extra context on both sides for redaction. The tail is a ring so
// short writes don't repeatedly copy the entire buffer.
func (b *capture) keep(p []byte) {
	const size = 128 << 10
	n := min(len(p), size-len(b.head))
	b.head = append(b.head, p[:n]...)
	p = p[n:]
	if len(p) >= size {
		b.tail = append(b.tail[:0], p[len(p)-size:]...)
		b.next = 0
		return
	}
	n = min(len(p), size-len(b.tail))
	b.tail = append(b.tail, p[:n]...)
	p = p[n:]
	if len(p) == 0 {
		return
	}
	n = copy(b.tail[b.next:], p)
	copy(b.tail, p[n:])
	b.next = (b.next + len(p)) % size
}

func (b *capture) String() string {
	b.finishLine()
	return string(b.head) + string(b.tail[b.next:]) + string(b.tail[:b.next])
}
