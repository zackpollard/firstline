package runner

import (
	"bytes"
	"errors"
	"fmt"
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

// Open the allowed directory first. All subsequent resolution, including
// links and concurrent renames, stays inside that directory.
func (h host) openAllowed(c config, name string) (*os.File, error) {
	if c.approved.path != "" {
		return h.openApproved(name)
	}
	for _, dir := range c.Paths {
		if !runnerproto.Beneath([]string{dir}, name) {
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

// openApproved opens exactly the path that a person approved. A link would lead somewhere they didn't
// see, so it's named instead. What was opened is compared in the end, because names can change.
func (h host) openApproved(name string) (*os.File, error) {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return nil, errors.New("give a clean absolute path")
	}
	if real := h.resolve(name); real != name {
		return nil, linked(name, real)
	}
	root, err := os.OpenRoot(h.root)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	rel := filepath.Join(".", strings.TrimPrefix(name, "/"))
	info, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() && !info.IsDir() {
		return nil, errors.New("expected a regular file or a directory")
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	base, err := root.Open(".")
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	defer func() { _ = base.Close() }()
	top, topErr := openedAs(base)
	opened, err := openedAs(f)
	if topErr != nil || err != nil || opened != filepath.Join(top, name) {
		_ = f.Close()
		return nil, errors.New("another file was opened than the approved one, so it wasn't read. Ask again")
	}
	return f, nil
}

func linked(name, real string) error {
	return fmt.Errorf("%s is a link to %s. Ask for that instead", oneLine(name), oneLine(real))
}

// openedAs is what the kernel calls a file that's open, with every link followed.
func openedAs(f *os.File) (string, error) {
	return os.Readlink("/proc/self/fd/" + strconv.Itoa(int(f.Fd())))
}

// resolve follows the links in a path as the host would, below its root. It only finds the words for
// a refusal, so a path that can't be followed stays as far as it got.
func (h host) resolve(name string) string {
	done, rest := "/", strings.Split(strings.Trim(name, "/"), "/")
	for links := 0; len(rest) > 0; {
		part := rest[0]
		rest = rest[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			done = filepath.Dir(done)
			continue
		}
		next := filepath.Join(done, part)
		target, err := os.Readlink(filepath.Join(h.root, next))
		if err != nil {
			done = next // no link, or nothing there
			continue
		}
		if links++; links > 40 {
			return next
		}
		if filepath.IsAbs(target) {
			done = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return done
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
