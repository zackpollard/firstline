package tools

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

func webAddress(v domain.Repository) (string, error) {
	_, web, err := codehost.Resolve(v.URL)
	return web, err
}

func (s *Service) changeHost(ctx context.Context, v domain.Repository) (codehost.Host, error) {
	provider, web, err := codehost.Resolve(v.URL)
	if err != nil {
		return nil, codehost.Refused(err.Error())
	}
	access := codehost.Access{Download: integration.NewRuntime(s.downloads, s.Clock, s.Log).HTTP()}
	switch {
	case v.Changes.GitHubApp && !provider.Has("app"):
		return nil, codehost.Refused(provider.Name + " can't use the GitHub App")
	case v.Changes.GitHubApp:
		access.Renew = func(ctx context.Context, denied string) (string, error) {
			return s.appTokens.Token(ctx, s.Store, s.Box, web, "actions", denied)
		}
		access.Token, err = access.Renew(ctx, "")
	case provider.Has("token"):
		access.Token, err = s.Box.Open(v.ID, v.TokenEnc)
	}
	if err != nil {
		return nil, err
	}
	return provider.Open(integration.NewRuntime(s.actions, s.Clock, s.Log), web, v.Changes.Workflow, access)
}

func (s *Service) advance(ctx context.Context, call domain.ToolCall, c store.Change) error {
	v, err := s.Store.Repository(ctx, c.RepositoryID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	version, err := s.Store.CallServerVersion(ctx, c.ID)
	if err != nil {
		return err
	}
	if v.Changes == nil || version != store.RepositoryVersion(v) {
		if c.State == "waiting" {
			return s.transition(ctx, call, c, "withdrawn", "The repository settings changed. Read the repository again.")
		}
		return s.transition(ctx, call, c, "unknown", "The repository settings changed. Check the workflow before trying again.")
	}
	g, err := s.changeHost(ctx, v)
	var final codehost.Refused
	var limited codehost.Limited
	hopeless := errors.As(err, &final)
	if err != nil && (hopeless || v.Changes.GitHubApp) && c.State == "waiting" && ctx.Err() == nil {
		return s.transition(ctx, call, c, "withdrawn", "The workflow did not start. "+err.Error())
	}
	if hopeless {
		return s.transition(ctx, call, c, "unknown", codehost.CannotFollow(err.Error()))
	}
	if errors.As(err, &limited) {
		return s.retryPoll(ctx, c, limited.Until)
	}
	if err != nil {
		return err
	}
	switch c.State {
	case "waiting":
		return s.dispatch(ctx, call, c, v, g)
	case "starting":
		runs, why := g.Find(ctx, v.Changes.Branch, c.ID, *call.StartedAt)
		if why != "" {
			return s.transition(ctx, call, c, "unknown", why)
		}
		if len(runs) > 1 {
			return s.transition(ctx, call, c, "unknown", "More than one workflow run has this change's name, so Firstline can't tell which is its own. Check them before trying again.")
		}
		if len(runs) == 1 {
			return s.started(ctx, call, c, g, runs[0])
		}
	case "running":
		return s.follow(ctx, call, c, g)
	}
	return s.retryPoll(ctx, c, g.RetryAt())
}

func (s *Service) started(ctx context.Context, call domain.ToolCall, c store.Change, g codehost.Host, run int64) error {
	c.RunURL = g.RunURL(run)
	return s.transition(ctx, call, c, "running", g.Started())
}

func (s *Service) retryPoll(ctx context.Context, c store.Change, retry time.Time) error {
	if retry.After(time.UnixMilli(c.Next)) {
		return s.Store.MoveChange(ctx, c, retry)
	}
	return nil
}

func (s *Service) dispatch(ctx context.Context, call domain.ToolCall, c store.Change, v domain.Repository, g codehost.Host) error {
	_, patch, err := s.openChange(ctx, call)
	if err != nil {
		return err
	}
	base, err := s.Repositories.ChangeBase(ctx, v, &patch, nil)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.transition(ctx, call, c, "withdrawn", "The approved files changed or could not be read. Read the latest files before proposing another change.")
	}
	inc, err := s.Store.Incident(ctx, *call.IncidentID)
	if err != nil {
		return err
	}
	link := s.PublicURL.JoinPath("app", "incidents", strconv.FormatInt(inc.Number, 10)).String()
	body, err := g.Prepare(codehost.Change{ID: c.ID, Title: c.Title, Reason: c.Reason, Link: link, Base: base, Branch: patch.Branch, Diff: patch.Diff, Undo: patch.Undo})
	if err != nil {
		return s.transition(ctx, call, c, "withdrawn", err.Error())
	}
	// Commit the claim before the only POST. Even a lost response leads only to GETs.
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.Store.LockToolCalls(ctx, inc.ID); err != nil {
			return err
		}
		// A leader of an earlier version ends calls without this lock.
		if err := s.Store.HoldRunningCall(ctx, call.ID); err != nil {
			return err
		}
		if err := s.transition(ctx, call, c, "starting", "Firstline is starting the workflow."); err != nil {
			return err
		}
		// The note on the timeline holds the incident by now. Whoever resolves it, stops the run or
		// edits settings needs one of these locks too, so what this finds stays true until the commit.
		_, err := s.stillAllowed(ctx, call)
		return err
	})
	var why refused
	if errors.As(err, &why) {
		return s.transition(ctx, call, c, "withdrawn", "The change was withdrawn because "+why.Error()+".")
	}
	if err != nil {
		return err
	}
	c.Revision++
	c.Next = s.Clock.Now().Add(pollInterval).UnixMilli()
	c.State = "starting"
	c.Sentence = "Firstline is starting the workflow."
	run, whyNot := g.Start(ctx, body)
	if whyNot != "" {
		return s.transition(ctx, call, c, "refused", whyNot)
	}
	if run > 0 {
		return s.started(ctx, call, c, g, run)
	}
	return s.retryPoll(ctx, c, g.RetryAt())
}

func (s *Service) follow(ctx context.Context, call domain.ToolCall, c store.Change, g codehost.Host) error {
	data, why := g.Follow(ctx, c.RunURL)
	if why != "" {
		return s.transition(ctx, call, c, "unknown", why)
	}
	if data == nil {
		return s.retryPoll(ctx, c, g.RetryAt())
	}
	r, ok := readResult(data)
	if !ok {
		return s.transition(ctx, call, c, "unknown", "The workflow returned an invalid result. Check the run before trying again.")
	}
	if r.Pull > 0 {
		c.PullURL = g.PullURL(r.Pull)
	}
	c.Commit = r.Commit
	sentence := map[string]string{"merged": "The workflow merged commit " + c.Commit + ".", "refused": "The workflow refused the change.", "failed": "The workflow failed."}[r.State]
	if r.Reason != "" {
		if _, patch, err := s.openChange(ctx, call); err != nil || repeats(r.Reason, patch) {
			r.Reason = seeRun
		}
		sentence += " " + r.Reason
	}
	return s.transition(ctx, call, c, r.State, sentence)
}

const seeRun = "See the workflow run for details."

// encoded is longer than a word, a path segment or a digest.
var encoded = regexp.MustCompile(`[A-Za-z0-9+/=]{65,}`)

// repeats reports whether a workflow's reason holds the patch it was sent, encoded or a line of it, or a
// word from the files that's masked for everyone but the approver.
func repeats(reason string, p domain.ChangePatch) bool {
	if encoded.MatchString(reason) {
		return true
	}
	for line := range strings.Lines(p.Diff) {
		// As the reason was made fit to show, so a line with a tab or a masked word matches too.
		if text := visible(redact.StoredText(strings.TrimSpace(line[1:]))); len(text) > 3 && strings.Contains(reason, text) {
			return true
		}
	}
	between := func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("\"'`=:,;", r) }
	for _, f := range p.Files {
		for _, text := range []string{f.Before, f.After} {
			shown := map[string]bool{}
			for word := range strings.FieldsFuncSeq(redact.NumberedText(text), between) {
				shown[word] = true
			}
			for word := range strings.FieldsFuncSeq(text, between) {
				if len(word) > 3 && !shown[word] && strings.Contains(reason, word) {
					return true
				}
			}
		}
	}
	return false
}

type workflowResult struct {
	State, Reason, Commit string
	Pull                  int64
}

var commitHash = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

func readResult(raw []byte) (workflowResult, bool) {
	var result workflowResult
	if len(raw) > 16<<10 {
		return result, false
	}
	fields, err := parseArgs(raw)
	if err != nil {
		return result, false
	}
	for k := range fields {
		switch k {
		case "state", "reason", "pull", "commit":
		default:
			return result, false
		}
	}
	if json.Unmarshal(raw, &result) != nil || fields["pull"] != nil && result.Pull <= 0 || result.Pull > 9007199254740991 {
		return result, false
	}
	if result.State != "merged" && result.State != "failed" && result.State != "refused" {
		return result, false
	}
	if (result.State == "merged" || result.Commit != "") && !commitHash.MatchString(result.Commit) {
		return result, false
	}
	result.Reason = visible(redact.StoredText(result.Reason))
	if len(result.Reason) > 4000 || strings.Contains(result.Reason, "://") {
		result.Reason = seeRun
	}
	return result, true
}
