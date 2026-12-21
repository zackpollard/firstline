package tools

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

type github struct {
	root, web, token, workflow string
	version                    string
	client                     *http.Client
	retry                      time.Time
	now                        func() time.Time
	// renew gets another token from the GitHub App once this one is denied, and why says that it can't.
	renew func(ctx context.Context, denied string) (string, error)
	why   string
}

// webAddress is where GitHub shows a repository, however Firstline connects to it.
func webAddress(v domain.Repository) (string, error) {
	u, err := url.Parse(v.URL)
	if err != nil {
		return "", err
	}
	host := u.Host
	if u.Scheme == "ssh" || u.Port() == "443" {
		host = u.Hostname()
	}
	return "https://" + host + strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git"), nil
}

func (s *Service) github(ctx context.Context, v domain.Repository) (*github, error) {
	web, err := webAddress(v)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(web)
	if err != nil {
		return nil, err
	}
	g := &github{web: web, workflow: "/workflows/" + v.Changes.Workflow, client: s.actions, now: s.Clock.Now}
	api := "https://" + u.Host + "/api/v3"
	if strings.EqualFold(u.Host, "github.com") {
		// The first version that says which run a dispatch started. Other servers may not have it.
		api, g.version = "https://api.github.com", "2026-03-10"
	}
	g.root = api + "/repos" + u.Path + "/actions"
	if v.Changes.GitHubApp {
		g.renew = func(ctx context.Context, denied string) (string, error) {
			return s.appTokens.Token(ctx, s.Store, s.Box, web, "actions", denied)
		}
		g.token, err = g.renew(ctx, "")
		return g, err
	}
	g.token, err = s.Box.Open(v.ID, v.TokenEnc)
	return g, err
}

const (
	maxArchive = 1 << 20
	// GitHub takes 10 to 25 KB to describe a run, so more could pass that limit.
	runsPerPage = 20
	maxRunPages = 1000 / runsPerPage // GitHub has no more results for one search
)

// request returns no data unless it worked. Status 0 stands for a lost or unusable answer, and 429
// for every rate limit, with retry set to when it ends.
func (g *github) request(ctx context.Context, path string, body []byte) ([]byte, int) {
	data, status := g.send(ctx, path, body)
	if g.renew == nil || !githubapp.Denied(status) {
		return data, status
	}
	token, err := g.renew(ctx, g.token)
	g.renew = nil
	var final githubapp.Refused
	var limited githubapp.Limited
	switch {
	case errors.As(err, &final):
		g.why = err.Error()
		return nil, status
	case body != nil: // Whatever happened to the token, a workflow is only started once.
		return nil, status
	case errors.As(err, &limited):
		g.retry = limited.Until
		return nil, http.StatusTooManyRequests
	case err != nil:
		return nil, 0
	}
	g.token = token
	return g.send(ctx, path, nil)
}

// send never passes the workflow token on to the signed address of an artifact.
func (g *github) send(ctx context.Context, path string, body []byte) ([]byte, int) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, g.root+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Content-Type", "application/json")
	if g.version != "" {
		req.Header.Set("X-GitHub-Api-Version", g.version)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, 0
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusFound && strings.HasSuffix(path, "/zip") {
		loc, err := resp.Location()
		if err != nil || loc.Scheme != "https" || loc.User != nil {
			return nil, 0
		}
		download := outbound.Client(outbound.Options{PublicOnly: true, NoRedirects: true})
		defer download.CloseIdleConnections()
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
		if err != nil {
			return nil, 0
		}
		resp, err = download.Do(req)
		if err != nil {
			return nil, 0
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK { // It says nothing about the token.
			return nil, 0
		}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArchive+1))
	if err != nil || len(data) > maxArchive {
		return nil, 0
	}
	status, retry := githubapp.Status(resp, data, g.now())
	if !retry.IsZero() {
		g.retry = retry
	}
	if status < 200 || status >= 300 {
		return nil, status
	}
	return data, status
}

// final says why asking GitHub again won't help, or nothing when it may.
func (g *github) final(status int) string {
	if g.why != "" {
		return cannotFollow(g.why)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "GitHub refused the workflow token, so the outcome isn't known. Check its permissions, and the workflow before trying again."
	case http.StatusNotFound, http.StatusGone:
		return "GitHub can't find the workflow's run or result, or doesn't show it to this token. Check the workflow before trying again."
	}
	return ""
}

func cannotFollow(why string) string {
	return "Firstline can't follow the workflow any more: " + why + ". Check the workflow before trying again."
}

func dispatchBody(c store.Change, base, link string, patch domain.ChangePatch) ([]byte, error) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(z, patch.Diff); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	inputs := map[string]string{"change": c.ID, "base": base, "title": c.Title, "reason": c.Reason, "link": link, "patch": base64.StdEncoding.EncodeToString(compressed.Bytes())}
	if patch.Undo != "" { // A workflow without this input refuses the whole request.
		inputs["undo"] = patch.Undo
	}
	raw, err := json.Marshal(inputs)
	if err != nil || len(raw) >= 60000 {
		return nil, errors.New("the workflow inputs are too large. Propose a smaller edit")
	}
	return json.Marshal(map[string]any{"ref": patch.Branch, "inputs": inputs})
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
	g, err := s.github(ctx, v)
	if err != nil && v.Changes.GitHubApp && c.State == "waiting" && ctx.Err() == nil {
		return s.transition(ctx, call, c, "withdrawn", "The workflow did not start. "+err.Error())
	}
	var final githubapp.Refused
	var limited githubapp.Limited
	if errors.As(err, &final) {
		return s.transition(ctx, call, c, "unknown", cannotFollow(err.Error()))
	}
	if errors.As(err, &limited) {
		return s.retryPoll(ctx, c, &github{retry: limited.Until})
	}
	if err != nil {
		return err
	}
	switch c.State {
	case "waiting":
		return s.dispatch(ctx, call, c, v, g)
	case "starting":
		runs, status := g.find(ctx, v.Changes.Branch, c.ID, *call.StartedAt)
		if why := g.final(status); why != "" {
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
	return s.retryPoll(ctx, c, g)
}

// find looks for the runs of a change among all that were started since, because a single match could
// be somebody else's copy of it.
func (g *github) find(ctx context.Context, branch, change string, since time.Time) (ids []int64, status int) {
	q := url.Values{"event": {"workflow_dispatch"}, "branch": {branch}, "per_page": {strconv.Itoa(runsPerPage)}}
	q.Set("created", ">="+since.Add(-5*time.Minute).UTC().Format(time.RFC3339)) // GitHub's clock may be behind
	for page := 1; page <= maxRunPages; page++ {
		q.Set("page", strconv.Itoa(page))
		data, status := g.request(ctx, g.workflow+"/runs?"+q.Encode(), nil)
		var list struct {
			Runs []struct {
				ID    int64
				Event string
				Title string `json:"display_title"`
			} `json:"workflow_runs"`
		}
		if json.Unmarshal(data, &list) != nil {
			return nil, status
		}
		for _, r := range list.Runs {
			// A run that starts meanwhile moves the others along, so one can come up twice.
			if r.ID > 0 && r.Event == "workflow_dispatch" && r.Title == "Firstline change "+change && !slices.Contains(ids, r.ID) {
				ids = append(ids, r.ID)
			}
		}
		if len(list.Runs) < runsPerPage {
			return ids, http.StatusOK
		}
	}
	return nil, 0 // There are more, and GitHub doesn't show them.
}

func (s *Service) started(ctx context.Context, call domain.ToolCall, c store.Change, g *github, run int64) error {
	c.RunURL = fmt.Sprintf("%s/actions/runs/%d", g.web, run)
	return s.transition(ctx, call, c, "running", "GitHub started the workflow.")
}

func (s *Service) retryPoll(ctx context.Context, c store.Change, g *github) error {
	if g.retry.After(time.UnixMilli(c.Next)) {
		return s.Store.MoveChange(ctx, c, g.retry)
	}
	return nil
}

func (s *Service) dispatch(ctx context.Context, call domain.ToolCall, c store.Change, v domain.Repository, g *github) error {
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
	body, err := dispatchBody(c, base, link, patch)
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
	data, status := g.request(ctx, g.workflow+"/dispatches", body)
	switch {
	case g.why != "":
		return s.transition(ctx, call, c, "refused", "GitHub refused to start the workflow: "+g.why+".")
	case status == http.StatusTooManyRequests:
		return s.transition(ctx, call, c, "refused", "GitHub's rate limit kept the workflow from starting, so nothing ran. Propose the change again after "+g.retry.UTC().Format("15:04")+" UTC if it's still needed.")
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return s.transition(ctx, call, c, "refused", "GitHub refused the workflow token. Check its permissions.")
	case status >= 300 && status < 500 && status != http.StatusRequestTimeout:
		return s.transition(ctx, call, c, "refused", "GitHub refused to start the workflow. Check the repository's address and the workflow's name, branch and inputs.")
	}
	var run struct {
		ID int64 `json:"workflow_run_id"`
	}
	if json.Unmarshal(data, &run) == nil && run.ID > 0 {
		return s.started(ctx, call, c, g, run.ID)
	}
	return s.retryPoll(ctx, c, g)
}

func (s *Service) follow(ctx context.Context, call domain.ToolCall, c store.Change, g *github) error {
	path := "/runs/" + c.RunURL[strings.LastIndex(c.RunURL, "/")+1:]
	data, status := g.request(ctx, path, nil)
	if why := g.final(status); why != "" {
		return s.transition(ctx, call, c, "unknown", why)
	}
	var run struct {
		Status  string
		Attempt int `json:"run_attempt"`
	}
	if json.Unmarshal(data, &run) != nil || run.Status != "completed" {
		return s.retryPoll(ctx, c, g)
	}
	if run.Attempt > 1 { // The results of all attempts are in one list.
		return s.transition(ctx, call, c, "unknown", "Somebody ran the workflow again, so Firstline can't tell which attempt counts. Check the run before trying again.")
	}
	var list struct {
		Artifacts []struct {
			ID      int64
			Name    string
			Expired bool
		}
	}
	data, status = g.request(ctx, path+"/artifacts?name=result", nil)
	if why := g.final(status); why != "" {
		return s.transition(ctx, call, c, "unknown", why)
	}
	if json.Unmarshal(data, &list) != nil {
		return s.retryPoll(ctx, c, g)
	}
	for _, a := range list.Artifacts {
		if a.ID <= 0 || a.Expired || a.Name != "result" {
			continue
		}
		data, status := g.request(ctx, fmt.Sprintf("/artifacts/%d/zip", a.ID), nil)
		if why := g.final(status); why != "" {
			return s.transition(ctx, call, c, "unknown", why)
		}
		if status != http.StatusOK {
			return s.retryPoll(ctx, c, g)
		}
		r, ok := readResult(data)
		if !ok {
			return s.transition(ctx, call, c, "unknown", "The workflow returned an invalid result. Check the run before trying again.")
		}
		if r.Pull > 0 {
			c.PullURL = fmt.Sprintf("%s/pull/%d", g.web, r.Pull)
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
	return s.transition(ctx, call, c, "unknown", "The workflow ended without a result. Check the run before trying again.")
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

func readResult(data []byte) (workflowResult, bool) {
	var result workflowResult
	if len(data) > maxArchive {
		return result, false
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) != 1 {
		return result, false
	}
	f := archive.File[0]
	const limit = 16 << 10
	if f.Name != "result.json" || !f.Mode().IsRegular() || f.UncompressedSize64 > limit {
		return result, false
	}
	file, err := f.Open()
	if err != nil {
		return result, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(raw) > limit {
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
