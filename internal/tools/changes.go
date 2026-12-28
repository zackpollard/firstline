package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
)

const propose = "propose_change"
const pollInterval = 30 * time.Second

func reasonLimit(name string) int {
	if name == propose {
		return 4000
	}
	return maxReason
}

type draft struct {
	change store.Change
	patch  domain.ChangePatch
}

func digest(c store.Change, p domain.ChangePatch) string {
	b, _ := json.Marshal([]any{c.RepositoryID, c.Repository, c.Title, c.Reason, c.Checks, p})
	return id.Hash(string(b))
}

const versionWarning = "This changes which version runs. An older version may not work with data that a newer one has already changed."

// versioned finds a name that ends in image, tag, version or digest and gets a value, in any style,
// a digest in a list, and FROM in a Dockerfile.
var versioned = regexp.MustCompile(`(?:(?:^|[^A-Za-z])(?i:image|tag|version|digest)|[a-z](?:Image|Tag|Version|Digest))["']?\s*[:=]|@sha256:|^\s*FROM\s`)

func setsVersion(diff string) bool {
	for line := range strings.Lines(diff) {
		text := strings.ReplaceAll(line[1:], "apiVersion", "") // of a Kubernetes object, not of what runs
		if (line[0] == '+' || line[0] == '-') && !strings.HasPrefix(strings.TrimSpace(text), "#") && versioned.MatchString(text) {
			return true
		}
	}
	return false
}

// changeFiles lists what a proposal would edit, for policy. An undo edits what the change did.
func (s *Service) changeFiles(ctx context.Context, args json.RawMessage) ([]string, error) {
	var a struct {
		Undo  string
		Edits []struct{ Path string }
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, err
	}
	files := []string{} // never nil, which would say that nothing is known about them
	for _, e := range a.Edits {
		files = append(files, e.Path)
	}
	if a.Undo != "" {
		old, err := s.Store.Change(ctx, a.Undo)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return nil, err
		}
		files = append(files, old.Files...)
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

func (s *Service) prepareChange(ctx context.Context, caller core.ToolCaller, p *prepared) error {
	var a struct {
		Repository, Title, Checks, Undo string
		Edits                           []struct{ Path string }
	}
	if err := json.Unmarshal(p.args, &a); err != nil {
		return err
	}
	if (a.Undo == "") == (a.Edits == nil) {
		return domain.Invalid("edits", "give edits or a merged change ID to undo, but not both")
	}
	rows, err := s.Store.Repositories(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(rows, func(v domain.Repository) bool { return v.Name == a.Repository && v.Changes != nil })
	if i < 0 {
		return domain.Invalid("repository", "choose a repository configured for changes")
	}
	v := rows[i]
	address, err := webAddress(v)
	if err != nil {
		return err
	}
	c := store.Change{RepositoryID: v.ID, Address: strings.ToLower(address), RepositoryChange: domain.RepositoryChange{
		Repository: v.Name, Title: strings.Join(strings.Fields(plainText(a.Title)), " "),
		Reason: p.reason, Checks: plainText(a.Checks),
		State: "waiting", Sentence: "Waiting for an admin to approve this change.",
	}}
	if c.Title == "" || c.Checks == "" {
		return domain.Invalid("title", "give a title and say how to check the result")
	}
	p.texts["title"], p.texts["checks"] = c.Title, c.Checks
	args := map[string]any{"repository": c.Repository, "title": c.Title, "checks": c.Checks}
	if a.Undo != "" {
		args["undo"] = a.Undo
	}
	// Whether an edit fits already says something about the files, so a denied call doesn't get that far.
	_, d, err := s.consider(ctx, caller, *p)
	if err != nil {
		return err
	}
	if d.Effect == domain.EffectDeny {
		args["files"] = p.texts["files"]
		p.args, err = canonical(args)
		return err
	}
	patch := domain.ChangePatch{Version: store.RepositoryVersion(v), Address: c.Address, Branch: v.Changes.Branch, Files: map[string]domain.ChangeFile{}}
	if a.Undo != "" {
		old, err := s.Store.Change(ctx, a.Undo)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		var prev domain.ChangePatch
		if old.State == "merged" {
			if err = s.Box.OpenJSON(old.ID, old.PatchEnc, &prev); err != nil {
				return err
			}
		}
		if prev.Address != patch.Address || prev.Branch != patch.Branch {
			return domain.Invalid("undo", "choose a merged change in this repository, on the same branch")
		}
		if prev.Undo != "" {
			return domain.Invalid("undo", "an undo can't be undone. Propose the original change again, with edits")
		}
		patch.Undo = a.Undo
		for name, f := range prev.Files {
			f.Before, f.After = f.After, f.Before
			patch.Files[name] = f
		}
	}
	if _, err = s.Repositories.ChangeBase(ctx, v, &patch, p.args); err != nil {
		return domain.Invalid("edits", "%s", err)
	}
	c.Files = slices.Sorted(maps.Keys(patch.Files))
	p.texts["files"] = c.Files
	if setsVersion(patch.Diff) {
		c.Warning = versionWarning
	}
	// Keep the original argument for subsequent policy checks only inside the seal.
	patch.Edits, _ = p.texts["edits"].(string)
	p.draft = &draft{c, patch}
	args["files"], args["hash"] = c.Files, digest(c, patch)
	p.args, err = canonical(args)
	return err
}

func (s *Service) saveChange(ctx context.Context, call domain.ToolCall, d *draft) error {
	version, err := s.Store.CallServerVersion(ctx, call.ID)
	if err != nil {
		return err
	}
	if version != d.patch.Version {
		return domain.Conflict("The repository changed. Read it again.")
	}
	c := d.change
	c.ID = call.ID
	if call.Status == domain.CallApproved {
		c.Sentence = call.DecisionWhy + " Firstline will check the files again."
		body := strings.TrimSpace(call.DecisionWhy + "\n" + c.Warning)
		if err = s.note(ctx, domain.System, call, domain.TimelineApproval, domain.Visible(c.Title)+" — allowed by a rule", body); err != nil {
			return err
		}
	}
	c.PatchEnc, err = s.Box.SealJSON(c.ID, d.patch)
	if err != nil {
		return err
	}
	return s.Store.InsertRepositoryChange(ctx, *call.IncidentID, c)
}

func (s *Service) openChange(ctx context.Context, call domain.ToolCall) (store.Change, domain.ChangePatch, error) {
	var patch domain.ChangePatch
	c, err := s.Store.Change(ctx, call.ID)
	if err != nil {
		return c, patch, err
	}
	if err = s.Box.OpenJSON(call.ID, c.PatchEnc, &patch); err != nil {
		return c, patch, err
	}
	var a struct{ Hash string }
	if json.Unmarshal(call.Args, &a) != nil || digest(c, patch) != a.Hash || call.Reason != c.Reason {
		return c, patch, refused("the saved change no longer matches the approval")
	}
	return c, patch, nil
}

func (s *Service) pollChange(ctx context.Context, call domain.ToolCall) (time.Time, error) {
	c, err := s.Store.Change(ctx, call.ID)
	if err != nil {
		return time.Time{}, err
	}
	now := s.Clock.Now()
	if c.State != "waiting" && c.State != "starting" && c.State != "running" {
		return time.Time{}, nil
	}
	if !now.Before(*call.DeadlineAt) {
		if c.State == "waiting" {
			return time.Time{}, s.transition(ctx, call, c, "withdrawn", "The change expired before dispatch.")
		}
		return time.Time{}, s.transition(ctx, call, c, "unknown", "Firstline could not confirm the outcome in 30 minutes. Check the workflow before trying again.")
	}
	if next := time.UnixMilli(c.Next); next.After(now) {
		if next.After(*call.DeadlineAt) {
			next = *call.DeadlineAt
		}
		return next, nil
	}
	next := now.Add(pollInterval)
	if next.After(*call.DeadlineAt) {
		next = *call.DeadlineAt
	}
	if err = s.Store.MoveChange(ctx, c, next); err != nil {
		return time.Time{}, err
	}
	c.Revision++
	c.Next = next.UnixMilli()
	go func() {
		ctx, cancel := context.WithTimeout(ctx, min(28*time.Second, call.DeadlineAt.Sub(now)))
		defer cancel()
		if err := s.advance(ctx, call, c); err != nil && ctx.Err() == nil && !errors.Is(err, domain.ErrConflict) {
			s.Log.Error("Could not follow a repository change", "call", call.ID, "error", err)
		}
	}()
	return next, nil
}

// settleOrphans ends the changes that nothing follows any more, so that their repositories take new ones.
func (s *Service) settleOrphans(ctx context.Context) error {
	changes, err := s.Store.OrphanedChanges(ctx)
	errs := []error{err}
	for _, c := range changes {
		errs = append(errs, s.Store.Tx(ctx, func(ctx context.Context) error {
			call, err := s.Store.ToolCall(ctx, c.ID)
			if err != nil {
				return err
			}
			if err := s.resultRoom(ctx, &call); err != nil {
				return err
			}
			if c.State == "waiting" {
				c.State, c.Sentence = "withdrawn", "The approval request was cancelled."
			} else {
				c.State, c.Sentence = "unknown", "Firstline lost track of this change. Check the workflow before trying again."
			}
			if err := s.Store.MoveChange(ctx, c, time.Time{}); err != nil {
				return err
			}
			if err := s.noteChange(ctx, call, c); err != nil {
				return err
			}
			return s.changed(ctx, call)
		}))
	}
	return errors.Join(errs...)
}

// noteChange writes the state of a change on the timeline.
func (s *Service) noteChange(ctx context.Context, call domain.ToolCall, c store.Change) error {
	return s.note(ctx, domain.System, call, domain.TimelineTool, domain.Visible(c.Title)+" — "+c.State, changeText(c))
}

func changeText(c store.Change) string {
	return strings.TrimSpace(c.Sentence + "\n" + c.RunURL + "\n" + c.PullURL)
}

func (s *Service) transition(ctx context.Context, call domain.ToolCall, c store.Change, state, sentence string) error {
	c.State, c.Sentence = state, sentence
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.resultRoom(ctx, &call); err != nil {
			return err
		}
		if err := s.Store.MoveChange(ctx, c, s.Clock.Now().Add(pollInterval)); err != nil {
			return err
		}
		if err := s.noteChange(ctx, call, c); err != nil {
			return err
		}
		if state == "starting" || state == "running" {
			return s.changed(ctx, call)
		}
		res := failed(changeText(c), true)
		switch state {
		case "withdrawn":
			res = result{status: domain.CallCancelled, ran: domain.RanNo, output: sentence}
		case "merged":
			next := "propose undo with ID " + c.ID + " instead of another idea."
			var a struct{ Undo string }
			if json.Unmarshal(call.Args, &a) == nil && a.Undo != "" {
				next = "propose the original change again, with edits. An undo can't be undone."
			}
			res = succeeded(fmt.Sprintf("Merged commit %s. Hosts pick it up by themselves. Use docker_list to verify the new version is running, then do the checks you named and say whether it worked. If it did not, %s", c.Commit, next), false)
		case "unknown":
			res.ran = domain.RanUnknown
		}
		_, err := s.finishIn(ctx, call, &res)
		return err
	})
}
