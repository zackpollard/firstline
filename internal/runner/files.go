package runner

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func beneath(dir, name string) bool {
	rel, err := filepath.Rel(dir, name)
	return err == nil && filepath.IsLocal(rel) && filepath.Clean(name) == name
}

// Open the allowed directory first. All subsequent resolution, including
// links and concurrent renames, stays inside that directory.
func (h host) openAllowed(c config, name string) (*os.File, error) {
	for _, dir := range c.Paths {
		if !beneath(dir, name) {
			continue
		}
		root, err := os.OpenRoot(h.root)
		if err != nil {
			return nil, err
		}
		defer func() { _ = root.Close() }()
		allowed, err := root.OpenRoot(filepath.Join(".", strings.TrimPrefix(dir, "/")))
		if err != nil {
			return nil, err
		}
		defer func() { _ = allowed.Close() }()
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return nil, err
		}
		info, err := allowed.Stat(rel)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return nil, errors.New("expected a regular file or a directory")
		}
		return allowed.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	return nil, denied("paths", c.Paths)
}

func (h host) files(c config, tool string, a runnerproto.Arguments) (string, error) {
	name := a.String("path")
	if len(name) > 1 {
		name = strings.TrimSuffix(name, "/")
	}
	f, err := h.openAllowed(c, name)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if tool == "list_dir" {
		if !info.IsDir() {
			return "", errors.New("expected a directory")
		}
		return listDir(f)
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("expected a regular file")
	}
	return readSlice(f, int64(a.Int("offset", 0)), a.Int("limit", runnerproto.MaxOutput))
}

func listDir(f *os.File) (string, error) {
	entries, err := f.ReadDir(1001)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	var names []string
	for _, e := range entries[:min(len(entries), 1000)] {
		n := oneLine(e.Name())
		if e.IsDir() {
			n += "/"
		}
		names = append(names, n)
	}
	slices.Sort(names)
	if len(entries) > 1000 {
		names = append(names, "... more entries omitted ...")
	}
	return strings.Join(names, "\n"), nil
}

// oneLine quotes a name with a line break or another control character in it, which
// could otherwise pass for several rows of output.
func oneLine(name string) string {
	if strings.ContainsFunc(name, unicode.IsControl) {
		return strconv.Quote(name)
	}
	return name
}

// readSlice reads up to limit bytes from offset. A NUL in the slice or at the start of
// the file marks it as binary.
func readSlice(f *os.File, offset int64, limit int) (string, error) {
	var header [4096]byte
	n, err := f.ReadAt(header[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	// Read some of what comes before too. Only that shows that the slice starts
	// partway through a secret.
	before := min(offset, 16<<10)
	data := make([]byte, int(before)+limit)
	m, err := f.ReadAt(data, offset-before)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	data = data[:m]
	if bytes.IndexByte(header[:n], 0) >= 0 || bytes.IndexByte(data, 0) >= 0 {
		return "", errors.New("cannot read binary data")
	}
	if int64(len(data)) <= before {
		return "", nil
	}
	return dropPartialRunes(afterSecret(string(data), int(before))), nil
}

// afterSecret returns text from start on, with the rest of any secret that began before
// start masked.
func afterSecret(text string, start int) string {
	const mask = "[redacted]"
	lineStart := strings.LastIndexByte(text[:start], '\n') + 1
	lineEnd := len(text)
	if i := strings.IndexByte(text[start:], '\n'); i >= 0 {
		lineEnd = start + i
	}
	checked := start // where the key, if there is one, is known to have begun
	if lineStart < start {
		checked = lineEnd
	}
	if endsInKey(text[:checked]) {
		_, after, _ := strings.Cut(text[checked:], keyEnd)
		_, after, _ = strings.Cut(after, "\n")
		return mask + "\n" + after
	}
	if line := text[lineStart:lineEnd]; lineStart < start && redact.Secrets(line) != line {
		return mask + text[lineEnd:]
	}
	return text[start:]
}

// dropPartialRunes removes what's left of characters that a slice cut in two.
func dropPartialRunes(s string) string {
	for range utf8.UTFMax - 1 {
		if s == "" || utf8.RuneStart(s[0]) {
			break
		}
		s = s[1:]
	}
	for i := 1; i <= min(utf8.UTFMax-1, len(s)); i++ {
		if tail := s[len(s)-i:]; utf8.RuneStart(tail[0]) {
			if !utf8.FullRuneInString(tail) {
				s = s[:len(s)-i]
			}
			break
		}
	}
	return s
}
