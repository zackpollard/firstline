package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"

	"github.com/zackpollard/firstline/internal/domain"
)

func changeSpec(names []string) domain.ToolSpec {
	required := []string{"title", "checks"}
	if len(names) > 1 {
		required = append(required, "repository")
	}
	str := map[string]any{"type": "string", "minLength": 1}
	edit := map[string]any{
		"type": "object", "additionalProperties": false,
		"required":   []string{"path", "find", "replace"},
		"properties": map[string]any{"path": str, "find": str, "replace": map[string]string{"type": "string"}},
	}
	fields := map[string]any{
		"repository": map[string]any{"type": "string", "enum": names},
		"title":      map[string]any{"type": "string", "minLength": 1, "maxLength": 100},
		"checks":     str, "undo": str,
		"edits": map[string]any{"type": "array", "minItems": 1, "maxItems": 10, "items": edit},
	}
	raw, _ := json.Marshal(map[string]any{"type": "object", "properties": fields, "required": required, "additionalProperties": false})
	return domain.ToolSpec{Name: "propose_change", Class: domain.ClassWrite, TargetArg: "repository", Description: "Propose a small repository change. An admin approves it, unless a rule allows it. Give exact edits with unique find text, or undo with a merged change ID, which reverses all of it. An undo can't be undone. Say how to verify it in checks.", Schema: raw}
}

var safeFile = regexp.MustCompile(`^[a-zA-Z0-9_./@+-]+$`)

func editable(v domain.Repository, name string) bool {
	if !fs.ValidPath(name) || name == "." || len(name) > 1024 || !safeFile.MatchString(name) || hidden(v, name) {
		return false
	}
	return slices.ContainsFunc(v.Changes.Paths, func(pattern string) bool {
		ok, _ := path.Match(pattern, name)
		return ok
	})
}

// ChangeBase always fetches. With no new edits, compare every file with the sealed proposal.
func (s *Service) ChangeBase(ctx context.Context, v domain.Repository, p *domain.ChangePatch, raw json.RawMessage) (string, error) {
	name := v.ID
	if v.Branch != v.Changes.Branch {
		v.Branch, name = v.Changes.Branch, v.ID+".changes"
	}
	return s.readBranch(ctx, v, name, func(_ context.Context, r *git.Repository, head plumbing.Hash) (string, error) {
		c, err := r.CommitObject(head)
		if err != nil {
			return "", errMissing
		}
		read := func(name string) (domain.ChangeFile, error) {
			if !editable(v, name) {
				return domain.ChangeFile{}, errors.New("choose a visible path allowed for changes")
			}
			f, err := c.File(name)
			if err != nil || f.Mode != filemode.Regular && f.Mode != filemode.Executable {
				return domain.ChangeFile{}, errors.New("choose an existing regular file")
			}
			a, err := rawText(f)
			if err != nil {
				return domain.ChangeFile{}, errors.New("choose a UTF-8 text file no larger than 1 MiB")
			}
			return domain.ChangeFile{Before: a, After: a, Mode: uint32(f.Mode)}, nil
		}
		for name, file := range p.Files {
			now, err := read(name)
			if err != nil {
				return "", err
			}
			if now.Before != file.Before || now.Mode != file.Mode {
				return "", errors.New("a file changed. Read the latest version before proposing another edit")
			}
		}
		if raw == nil {
			return head.String(), nil
		}
		var args struct {
			Edits []struct{ Path, Find, Replace string }
		}
		if err := json.Unmarshal(raw, &args); err != nil {
			return "", err
		}
		for _, e := range args.Edits {
			f, ok := p.Files[e.Path]
			if !ok {
				f, err = read(e.Path)
				if err != nil {
					return "", err
				}
			}
			for _, part := range []string{e.Find, e.Replace} {
				if strings.Contains(strings.ToLower(part), "[redacted]") {
					return "", errors.New("choose an anchor without masked text")
				}
				if strings.IndexByte(part, 0) >= 0 {
					return "", errors.New("use text without binary data")
				}
			}
			if e.Find == e.Replace {
				return "", errors.New("choose a replacement that changes the file")
			}
			at := strings.Index(f.After, e.Find)
			if e.Find == "" || at < 0 || at != strings.LastIndex(f.After, e.Find) {
				return "", errors.New("read the file and choose find text that occurs exactly once")
			}
			f.After = strings.Replace(f.After, e.Find, e.Replace, 1)
			if len(f.After) > maxFile {
				return "", errors.New("keep the file under 1 MiB")
			}
			p.Files[e.Path] = f
		}
		var out strings.Builder
		for _, name := range slices.Sorted(maps.Keys(p.Files)) {
			f := p.Files[name]
			if f.Before == f.After {
				return "", errors.New("remove edits that cancel each other out")
			}
			hunk, ok := unified(f.Before, f.After)
			if !ok || hunk == "" {
				return "", errors.New("choose a smaller file to compare")
			}
			fmt.Fprintf(&out, "diff --git a/%[1]s b/%[1]s\n--- a/%[1]s\n+++ b/%[1]s\n%[2]s", name, hunk)
			if out.Len() > 40000 {
				return "", errors.New("choose a smaller edit so the patch fits in 40 KB")
			}
		}
		p.Diff = out.String()
		return head.String(), nil
	}, true)
}
