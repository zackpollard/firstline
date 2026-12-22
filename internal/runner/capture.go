package runner

import (
	"bytes"
	"strings"

	"github.com/zackpollard/firstline/internal/redact"
)

// longestLine is how much of a line without an end is kept to search it.
const longestLine = 1 << 20

// Filter whole lines before limiting output so a match in the middle of a
// large journal is retained. A Docker frame may end in the middle of a line.
type capture struct {
	private, overflow bool
	grep              string
	line              []byte
	inKey             bool // the last line was inside a private key
	split             bool // a line was too long to search in one piece
	head, tail        []byte
	next              int
}

func (b *capture) Write(p []byte) (int, error) {
	if b.private && (b.overflow || len(b.head)+len(p) > 128<<10) {
		b.overflow = true
		b.head = nil
		return len(p), nil
	}
	if b.grep == "" {
		b.keep(p)
		return len(p), nil
	}
	n := len(p)
	for len(p) > 0 {
		size := bytes.IndexByte(p, '\n') + 1
		if size == 0 {
			size = len(p)
		}
		size = min(size, longestLine-len(b.line))
		b.line = append(b.line, p[:size]...)
		p = p[size:]
		if b.line[len(b.line)-1] == '\n' {
			b.finishLine()
		} else if len(b.line) == longestLine {
			b.split = true
			b.finishLine()
		}
	}
	return n, nil
}

// finishLine keeps a line only if it still matches once its secrets are masked, so that
// a search can't confirm a guess at a password. Lines of a private key are dropped here
// because nothing can recognise them later, on their own.
func (b *capture) finishLine() {
	line := string(b.line)
	b.line = b.line[:0]
	if b.inKey {
		b.inKey = !strings.Contains(line, keyEnd)
		return
	}
	b.inKey = endsInKey(line)
	if !strings.Contains(line, b.grep) {
		return
	}
	if line = redact.Secrets(line); strings.Contains(line, b.grep) {
		b.keep([]byte(line))
	}
}

const keyEnd = "-----END"

// endsInKey reports whether text stops partway through a private key, which is the only
// secret that runs over the end of a line.
func endsInKey(text string) bool {
	const next = "\n."
	return strings.Contains(text, "-----BEGIN") && !strings.HasSuffix(redact.Secrets(text+next), next)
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
	if b.overflow {
		return "Output withheld because it was too long to mask safely."
	}
	text := string(b.head) + string(b.tail[b.next:]) + string(b.tail[:b.next])
	if b.split {
		text += "\n... lines over 1 MiB were searched in pieces, so a match may be missing or cut short ..."
	}
	return text
}
