package repository

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/diff"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"
	gitdiff "github.com/go-git/go-git/v5/utils/diff"
	"github.com/sergi/go-diff/diffmatchpatch"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// These are for one file. Without them, one that changes on every other line takes minutes, and
// so does a long one that repeats itself, because go-git's shortcuts don't watch the time.
const (
	diffLimit = time.Second
	diffLines = 50_000
)

func changes(ctx context.Context, base, c *object.Commit) (object.Changes, error) {
	var before *object.Tree
	var err error
	if base == nil && c.NumParents() > 0 {
		base, err = c.Parent(0)
		if err != nil {
			return nil, err
		}
	}
	if base != nil {
		before, err = base.Tree()
		if err != nil {
			return nil, err
		}
	}
	after, err := c.Tree()
	if err != nil {
		return nil, err
	}
	return object.DiffTreeContext(ctx, before, after)
}

func heading(c *object.Commit) string {
	title, _, _ := strings.Cut(redact.Secrets(c.Message), "\n")
	author := redact.Secrets(c.Author.Name)
	if strings.Contains(author, "@") {
		author = "[name omitted]"
	}
	return fmt.Sprintf("%s %s %s — %s\n", c.Hash.String()[:12], c.Committer.When.UTC().Format(time.RFC3339), author, title)
}

func (q query) log(ctx context.Context, v domain.Repository, r *git.Repository, head plumbing.Hash) (string, error) {
	it, err := r.Log(&git.LogOptions{From: head, Order: git.LogOrderCommitterTime})
	if err != nil {
		return "", errors.New("could not read history")
	}
	defer it.Close()
	var out output
	count := 0
	err = it.ForEach(func(c *object.Commit) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// With these in LogOptions, a walk that finds nothing couldn't be stopped.
		if when := c.Committer.When; q.Since != nil && when.Before(*q.Since) || q.Until != nil && when.After(*q.Until) {
			return nil
		}
		if count == 30 || out.cut {
			out.add("Older commits omitted.\n")
			return storer.ErrStop
		}
		diff, err := changes(ctx, nil, c)
		if err != nil {
			return errors.New("could not list changed files")
		}
		var files []string
		for _, d := range diff {
			name := cmp.Or(d.To.Name, d.From.Name)
			if !q.includes(name) || hidden(v, name) {
				continue
			}
			if len(files) == 24 {
				files = append(files, "…")
				break
			}
			files = append(files, redact.Secrets(name))
		}
		if q.Path != "" && len(files) == 0 {
			return nil
		}
		count++
		out.add("%s  %s\n", heading(c), strings.Join(files, ", "))
		return nil
	})
	if err == nil && count == 0 {
		return "No commit on this branch matches. Check path, since and until.\n", nil
	}
	return out.String(), err
}

func (q query) show(ctx context.Context, v domain.Repository, base, c *object.Commit) (string, error) {
	diff, err := changes(ctx, base, c)
	if err != nil {
		return "", errors.New("could not compare trees")
	}
	var out output
	if base != nil {
		out.add("From %s to ", base.Hash.String()[:12])
	}
	out.add("%s", heading(c))
	omitted, private := 0, 0
	for _, d := range diff {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		name := cmp.Or(d.To.Name, d.From.Name)
		if !q.includes(name) {
			continue
		}
		if hidden(v, name) {
			private++
			continue
		}
		if d.From.TreeEntry.Mode == filemode.Symlink || d.To.TreeEntry.Mode == filemode.Symlink {
			out.add("%s changed (symlink, target omitted)\n", redact.Secrets(name))
			continue
		}
		if out.cut || d.From.TreeEntry.Mode == filemode.Submodule || d.To.TreeEntry.Mode == filemode.Submodule {
			omitted++
			continue
		}
		before, after, err := d.Files()
		if err != nil {
			omitted++
			continue
		}
		a, e1 := text(before)
		b, e2 := text(after)
		if e1 != nil || e2 != nil {
			omitted++
			continue
		}
		name = redact.Secrets(name)
		if a == b {
			out.add("%s changed (mode or masked content)\n", name)
			continue
		}
		patch, ok := unified(a, b)
		if !ok {
			omitted++
			continue
		}
		out.add("--- a/%s\n+++ b/%s\n", name, name)
		for line := range strings.Lines(patch) {
			out.add("%s", redact.Secrets(line))
			if out.cut {
				break
			}
		}
	}
	if private > 0 {
		fmt.Fprintf(&out.Builder, "%d hidden files changed\n", private)
	}
	if omitted > 0 {
		fmt.Fprintf(&out.Builder, "%d files omitted (binary, oversized, submodule, unreadable, too much to compare or output limit)\n", omitted)
	}
	return out.String(), nil
}

// unified compares two file images. Mask them first for read tools. It gives up when that would take too long.
func unified(a, b string) (string, bool) {
	if max(strings.Count(a, "\n"), strings.Count(b, "\n")) > diffLines {
		return "", false
	}
	start := time.Now()
	var p patch
	for _, d := range gitdiff.DoWithTimeout(a, b, diffLimit) {
		if d.Text != "" {
			p = append(p, chunk{d})
		}
	}
	// Past its limit the comparison takes all that's left as replaced.
	if time.Since(start) >= diffLimit {
		return "", false
	}
	var out strings.Builder
	err := diff.NewUnifiedEncoder(&out, diff.DefaultContextLines).Encode(p)
	return out.String(), err == nil
}

// patch is one file for go-git's encoder. The encoder's own header names blobs by the hash of
// what's in them, secrets too, so it gets no files to write one for.
type patch []diff.Chunk

func (p patch) Message() string               { return "" }
func (p patch) FilePatches() []diff.FilePatch { return []diff.FilePatch{p} }
func (p patch) IsBinary() bool                { return false }
func (p patch) Files() (from, to diff.File)   { return nil, nil }
func (p patch) Chunks() []diff.Chunk          { return p }

type chunk struct{ diffmatchpatch.Diff }

func (c chunk) Content() string { return c.Text }

func (c chunk) Type() diff.Operation {
	switch c.Diff.Type {
	case diffmatchpatch.DiffInsert:
		return diff.Add
	case diffmatchpatch.DiffDelete:
		return diff.Delete
	}
	return diff.Equal
}
