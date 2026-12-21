package repository

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

const maxFile = 1 << 20

var errFile = errors.New("binary, oversized or unreadable file")

func text(f *object.File) (string, error) {
	raw, err := rawText(f)
	return redact.NumberedText(raw), err
}
func rawText(f *object.File) (string, error) {
	if f == nil {
		return "", nil
	}
	if f.Size > maxFile {
		return "", errFile
	}
	reader, err := f.Reader()
	if err != nil {
		return "", errFile
	}
	defer reader.Close()
	b, err := io.ReadAll(io.LimitReader(reader, maxFile+1))
	if err != nil || len(b) > maxFile || !utf8.Valid(b) || strings.IndexByte(string(b), 0) >= 0 {
		return "", errFile
	}
	return string(b), nil
}

func (q query) files(ctx context.Context, v domain.Repository, c *object.Commit, search bool) (string, error) {
	tree, err := c.Tree()
	if err != nil {
		return "", errors.New("could not read the commit tree")
	}
	var out output
	out.add("%s\n", c.Hash.String()[:12])
	scanned := 0
	var visit func(*object.Tree, string, int) error
	visit = func(t *object.Tree, prefix string, depth int) error {
		if depth > 100 {
			return errors.New("directory nesting limit reached")
		}
		for _, e := range t.Entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if out.cut {
				return nil
			}
			name := path.Join(prefix, e.Name)
			if hidden(v, name) {
				continue
			}
			if !search {
				suffix := ""
				switch e.Mode {
				case filemode.Dir:
					suffix = "/"
				case filemode.Symlink:
					suffix = " (symlink)"
				case filemode.Submodule:
					suffix = " (submodule)"
				}
				out.add("%s%s\n", redact.Secrets(e.Name), suffix)
				continue
			}
			if e.Mode == filemode.Dir {
				sub, err := t.Tree(e.Name)
				if err != nil {
					return errors.New("could not read directory")
				}
				if err := visit(sub, name, depth+1); err != nil {
					return err
				}
			} else if e.Mode.IsFile() && e.Mode != filemode.Symlink {
				f, err := t.TreeEntryFile(&e)
				if err != nil || f.Size > maxFile {
					continue
				}
				scanned += int(f.Size)
				if scanned > 32<<20 {
					return errors.New("search stopped after 32 MiB")
				}
				_ = q.lines(&out, f, name, true)
			}
		}
		return nil
	}
	if q.Path != "" {
		entry, err := tree.FindEntry(q.Path)
		if err != nil {
			return "", errors.New("path not found")
		}
		switch entry.Mode {
		case filemode.Dir:
			tree, err = tree.Tree(q.Path)
			if err != nil {
				return "", errors.New("could not read directory")
			}
		case filemode.Symlink:
			return "symlink (not followed)", nil
		case filemode.Submodule:
			return "submodule (not followed)", nil
		default:
			f, err := tree.File(q.Path)
			if err != nil {
				return "", errFile
			}
			err = q.lines(&out, f, q.Path, search)
			return out.String(), err
		}
	}
	err = visit(tree, q.Path, 0)
	return out.String(), err
}

func (q query) lines(out *output, f *object.File, name string, search bool) error {
	content, err := text(f)
	if err != nil {
		return err
	}
	n := 0
	for line := range strings.Lines(content) {
		n++
		if out.cut || q.End > 0 && n > q.End {
			break
		}
		if n < q.Start {
			continue
		}
		line = redact.Secrets(strings.TrimSuffix(line, "\n"))
		if search {
			if strings.Contains(line, q.Query) {
				out.add("%s:%d:%s\n", redact.Secrets(name), n, line)
			}
		} else {
			out.add("%d: %s\n", n, line)
		}
	}
	return nil
}
