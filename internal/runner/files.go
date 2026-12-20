package runner

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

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
			return nil, errDenied
		}
		return allowed.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	}
	return nil, errDenied
}

func (h host) files(c config, name string, a runnerproto.Arguments) (string, error) {
	f, err := h.openAllowed(c, a.String("path"))
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if name == "list_dir" {
		if !info.IsDir() {
			return "", errors.New("expected a directory")
		}
		entries, err := f.ReadDir(1001)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		var names []string
		for _, e := range entries[:min(len(entries), 1000)] {
			n := e.Name()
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
	if !info.Mode().IsRegular() {
		return "", errors.New("expected a regular file")
	}
	limit, offset := a.Int("limit", runnerproto.MaxOutput), int64(a.Int("offset", 0))
	// Check the header independently of the requested slice. A short limit
	// or a later offset must not make a binary file look like plain text.
	if offset != 0 || limit < 4096 {
		var header [4096]byte
		n, err := f.ReadAt(header[:], 0)
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if binaryData(header[:n]) {
			return "", errors.New("cannot read binary data")
		}
	}
	b := make([]byte, limit)
	n, err := f.ReadAt(b, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	b = b[:n]
	if !utf8.Valid(b) || binaryData(b) {
		return "", errors.New("cannot read binary data")
	}
	return string(b), nil
}

func binaryData(b []byte) bool {
	return slices.ContainsFunc(b, func(v byte) bool { return v < 32 && v != '\t' && v != '\r' && v != '\n' })
}
