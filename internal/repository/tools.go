package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/storer"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func (s *Service) Tools(ctx context.Context) ([]domain.ToolSpec, error) {
	rows, err := s.db.Repositories(ctx)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	names := make([]string, len(rows))
	for i, v := range rows {
		names[i] = v.Name
	}
	spec := func(name, description string, fields ...string) domain.ToolSpec {
		props := map[string]any{"repository": map[string]any{"type": "string", "enum": names}, "path": map[string]any{"type": "string", "maxLength": 1024}}
		var required []string
		if len(names) > 1 {
			required = append(required, "repository")
		}
		for _, field := range fields {
			switch field {
			case "start", "end":
				props[field] = map[string]any{"type": "integer", "minimum": 1, "maximum": 10000000}
			case "revision", "base":
				props[field] = map[string]any{"type": "string", "pattern": hashPattern.String()}
			case "query":
				required = append(required, field)
				props[field] = map[string]any{"type": "string", "minLength": 1, "maxLength": 512}
			default:
				props[field] = map[string]any{"type": "string", "maxLength": 64}
			}
		}
		schema := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		raw, _ := json.Marshal(schema)
		return domain.ToolSpec{Name: name, Class: domain.ClassRead, Description: description, Schema: raw}
	}
	const revision = " Use a full or unique short commit hash on the branch, or omit revision for the latest."
	specs := []domain.ToolSpec{
		spec("repo_log", "Recent commits and changed files, optionally under path and between RFC 3339 times since and until.", "since", "until"),
		spec("repo_show", "Show the diff for revision, or from base to revision, optionally under path."+revision, "base", "revision"),
		spec("repo_read", "List a directory (root by default) or read a file from start to end, inclusive line numbers starting at 1."+revision, "revision", "start", "end"),
		spec("repo_search", "Find literal query text in files, optionally under path."+revision, "revision", "query"),
	}
	var writable []string
	for _, v := range rows {
		if v.Changes != nil {
			writable = append(writable, v.Name)
		}
	}
	if len(writable) > 0 {
		specs = append(specs, changeSpec(writable))
	}
	return specs, nil
}

type query struct {
	Repository, Path, Revision, Base, Query string
	Since, Until                            *time.Time
	Start, End                              int
}

var hashPattern = regexp.MustCompile("^[a-fA-F0-9]{1,40}$")

func (s *Service) Call(ctx context.Context, tool string, raw json.RawMessage, version string) (core.RunnerResult, error) {
	fail := func(msg string) (core.RunnerResult, error) { return core.RunnerResult{Output: msg, IsError: true}, nil }
	var q query
	if json.Unmarshal(raw, &q) != nil {
		return fail("check the arguments and use RFC 3339 times")
	}
	if q.Start > 0 && q.End > 0 && q.End < q.Start {
		return fail("end must be at or after start")
	}
	if q.Since != nil && q.Until != nil && q.Until.Before(*q.Since) {
		return fail("until must be at or after since")
	}
	for _, h := range []string{q.Revision, q.Base} {
		if h != "" && !hashPattern.MatchString(h) {
			return fail("give a commit hash on the configured branch")
		}
	}
	notWhatWasAllowed := func(why string) (core.RunnerResult, error) {
		return core.RunnerResult{Output: "This wasn't run, because " + why + ".", IsError: true, NotSent: true}, nil
	}
	rows, err := s.db.Repositories(ctx)
	if err != nil {
		return fail("could not load repository settings")
	}
	for _, v := range rows {
		if q.Repository != v.Name && (q.Repository != "" || len(rows) != 1) {
			continue
		}
		changed := "the settings of the repository " + v.Name + " changed since it was allowed"
		if version != "" && version != store.RepositoryVersion(v) {
			return notWhatWasAllowed(changed)
		}
		q.Path = strings.TrimSuffix(q.Path, "/")
		if q.Path == "." {
			q.Path = ""
		}
		if q.Path != "" && (path.Clean(q.Path) != q.Path || strings.HasPrefix(q.Path, "/") || strings.HasPrefix(q.Path, "../") || q.Path == ".." || hidden(v, q.Path)) {
			return fail("path not found")
		}
		out, err := s.use(ctx, v, func(ctx context.Context, r *git.Repository, head plumbing.Hash) (string, error) {
			if tool == "repo_log" {
				return q.log(ctx, v, r, head)
			}
			commit, err := resolve(ctx, r, head, q.Revision)
			if err != nil {
				return "", err
			}
			if tool == "repo_show" {
				var base *object.Commit
				if q.Base != "" {
					base, err = resolve(ctx, r, head, q.Base)
					if err != nil {
						return "", err
					}
				}
				return q.show(ctx, v, base, commit)
			}
			return q.files(ctx, v, commit, tool == "repo_search")
		})
		if version != "" && errors.Is(err, errChanged) {
			return notWhatWasAllowed(changed)
		}
		if err != nil {
			return fail(out + err.Error())
		}
		return core.RunnerResult{Output: out}, nil
	}
	if version != "" {
		return notWhatWasAllowed("the repository " + q.Repository + " isn't connected any more")
	}
	return fail("choose a connected repository by name")
}

// A bare repository can still contain objects from before a force push.
func resolve(ctx context.Context, r *git.Repository, head plumbing.Hash, hash string) (*object.Commit, error) {
	hash = strings.ToLower(hash)
	if hash == "" {
		return r.CommitObject(head)
	}
	iter, err := r.Log(&git.LogOptions{From: head})
	if err != nil {
		return nil, errMissing
	}
	defer iter.Close()
	var found *object.Commit
	err = iter.ForEach(func(c *object.Commit) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if strings.HasPrefix(c.Hash.String(), hash) {
			if found != nil {
				return errors.New("ambiguous commit hash, use more digits")
			}
			found = c
			if len(hash) == 40 {
				return storer.ErrStop
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, errMissing
	}
	return found, nil
}

func hidden(v domain.Repository, name string) bool {
	for name != "" && name != "." && name != "/" {
		base := path.Base(name)
		for _, p := range []string{".env", ".env.*", "*.pem", "*.key", "id_*"} {
			if ok, _ := path.Match(p, strings.ToLower(base)); ok {
				return true
			}
		}
		for _, p := range v.Hidden {
			if domain.Glob(p, name) || domain.Glob(p, base) {
				return true
			}
		}
		name = path.Dir(name)
	}
	return false
}

func (q query) includes(name string) bool {
	return q.Path == "" || q.Path == name || strings.HasPrefix(name, q.Path+"/")
}

type output struct {
	strings.Builder
	cut bool
}

func (o *output) add(format string, args ...any) {
	if o.cut {
		return
	}
	s := fmt.Sprintf(format, args...)
	if o.Len()+len(s) > 46<<10 {
		o.cut = true
		o.WriteString("[remaining output omitted]\n")
		return
	}
	o.WriteString(s)
}
