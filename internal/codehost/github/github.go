// Package github starts and follows changes with GitHub Actions.
package github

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

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/integration"
)

type github struct {
	root, web, workflow string
	version             string
	client              integration.HTTP
	access              codehost.Access
	retry               time.Time
	now                 func() time.Time
	// why says that the GitHub App can't give another token once this one is denied.
	why string
}

var githubPath = regexp.MustCompile(`^/[a-zA-Z0-9_-]+/\.?[a-zA-Z0-9_-][a-zA-Z0-9_.-]*/?$`)

// onGitHub reports whether an address has an owner and a repository. GitHub takes a name like .github, but not .git.
func onGitHub(u *url.URL) bool {
	return githubPath.MatchString(u.Path) && u.RawPath == "" && !strings.HasSuffix(strings.TrimSuffix(u.Path, "/"), "/.git")
}

var workflow = regexp.MustCompile(`^[a-zA-Z0-9_.-]+\.ya?ml$`)

func Definition() codehost.Definition {
	return codehost.Definition{
		Info: integration.Info{
			Kind: "github", Name: "GitHub", Description: "Start a workflow for an approved change.", Docs: "docs/config-files.md#allowing-proposals",
			Capabilities: []integration.Capability{{Name: "token"}, {Name: "app"}},
		},
		Fallback: true, // GitHub Enterprise can be anywhere
		Address:  webAddress,
		Workflow: func(name string) error {
			if !workflow.MatchString(name) {
				return errors.New("give a workflow file name ending in .yml or .yaml")
			}
			return nil
		},
		Open: open,
		Example: codehost.Example{
			Address: "https://example.invalid/team/app.git", NotAddresses: []string{"https://example.invalid/", "https://example.invalid/team", "http://example.invalid/team/app"},
			Workflow: "apply.yml", NotWorkflows: []string{"../apply.yml", "apply"},
		},
	}
}

// webAddress is where GitHub shows a repository, however Firstline connects to it.
func webAddress(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || !onGitHub(u) || u.Hostname() == "" || (u.Scheme != "ssh" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("use a GitHub owner and repository name")
	}
	host := u.Host
	if u.Scheme == "ssh" || u.Port() == "443" {
		host = u.Hostname()
	}
	return "https://" + host + strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), ".git"), nil
}

func open(rt integration.Runtime, web, file string, access codehost.Access) (codehost.Host, error) {
	u, err := url.Parse(web)
	if err != nil {
		return nil, err
	}
	g := &github{web: web, workflow: "/workflows/" + file, client: rt.HTTP(), access: access, now: rt.Now}
	api := "https://" + u.Host + "/api/v3"
	if strings.EqualFold(u.Host, "github.com") {
		// The first version that says which run a dispatch started. Other servers may not have it.
		api, g.version = "https://api.github.com", "2026-03-10"
	}
	g.root = api + "/repos" + u.Path + "/actions"
	return g, nil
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
	if g.access.Renew == nil || !Denied(status) {
		return data, status
	}
	token, err := g.access.Renew(ctx, g.access.Token)
	g.access.Renew = nil
	var final codehost.Refused
	var limited codehost.Limited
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
	g.access.Token = token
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
	req.Header.Set("Authorization", "Bearer "+g.access.Token)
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
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, loc.String(), nil)
		if err != nil {
			return nil, 0
		}
		resp, err = g.access.Download.Do(req)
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
	status, retry := Status(resp, data, g.now())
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
		return codehost.CannotFollow(g.why)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return "GitHub refused the workflow token, so the outcome isn't known. Check its permissions, and the workflow before trying again."
	case http.StatusNotFound, http.StatusGone:
		return "GitHub can't find the workflow's run or result, or doesn't show it to this token. Check the workflow before trying again."
	}
	return ""
}

func (g *github) Prepare(c codehost.Change) ([]byte, error) {
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	if _, err := io.WriteString(z, c.Diff); err != nil {
		return nil, err
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	inputs := map[string]string{"change": c.ID, "base": c.Base, "title": c.Title, "reason": c.Reason, "link": c.Link, "patch": base64.StdEncoding.EncodeToString(compressed.Bytes())}
	if c.Undo != "" { // A workflow without this input refuses the whole request.
		inputs["undo"] = c.Undo
	}
	raw, err := json.Marshal(inputs)
	if err != nil || len(raw) >= 60000 {
		return nil, errors.New("the workflow inputs are too large. Propose a smaller edit")
	}
	return json.Marshal(map[string]any{"ref": c.Branch, "inputs": inputs})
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

func (g *github) Find(ctx context.Context, branch, change string, since time.Time) ([]int64, string) {
	runs, status := g.find(ctx, branch, change, since)
	return runs, g.final(status)
}

func (g *github) RunURL(run int64) string   { return fmt.Sprintf("%s/actions/runs/%d", g.web, run) }
func (g *github) PullURL(pull int64) string { return fmt.Sprintf("%s/pull/%d", g.web, pull) }
func (g *github) Started() string           { return "GitHub started the workflow." }
func (g *github) RetryAt() time.Time        { return g.retry }

func (g *github) Start(ctx context.Context, body []byte) (int64, string) {
	data, status := g.request(ctx, g.workflow+"/dispatches", body)
	switch {
	case g.why != "":
		return 0, "GitHub refused to start the workflow: " + g.why + "."
	case status == http.StatusTooManyRequests:
		return 0, "GitHub's rate limit kept the workflow from starting, so nothing ran. Propose the change again after " + g.retry.UTC().Format("15:04") + " UTC if it's still needed."
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return 0, "GitHub refused the workflow token. Check its permissions."
	case status >= 300 && status < 500 && status != http.StatusRequestTimeout:
		return 0, "GitHub refused to start the workflow. Check the repository's address and the workflow's name, branch and inputs."
	}
	var run struct {
		ID int64 `json:"workflow_run_id"`
	}
	if json.Unmarshal(data, &run) == nil && run.ID > 0 {
		return run.ID, ""
	}
	return 0, ""
}

func (g *github) Follow(ctx context.Context, runURL string) ([]byte, string) {
	path := "/runs/" + runURL[strings.LastIndex(runURL, "/")+1:]
	data, status := g.request(ctx, path, nil)
	if why := g.final(status); why != "" {
		return nil, why
	}
	var run struct {
		Status  string
		Attempt int `json:"run_attempt"`
	}
	if json.Unmarshal(data, &run) != nil || run.Status != "completed" {
		return nil, ""
	}
	if run.Attempt > 1 { // The results of all attempts are in one list.
		return nil, "Somebody ran the workflow again, so Firstline can't tell which attempt counts. Check the run before trying again."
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
		return nil, why
	}
	if json.Unmarshal(data, &list) != nil {
		return nil, ""
	}
	for _, a := range list.Artifacts {
		if a.ID <= 0 || a.Expired || a.Name != "result" {
			continue
		}
		data, status := g.request(ctx, fmt.Sprintf("/artifacts/%d/zip", a.ID), nil)
		if why := g.final(status); why != "" {
			return nil, why
		}
		if status != http.StatusOK {
			return nil, ""
		}
		raw, ok := resultFile(data)
		if !ok {
			return nil, "The workflow returned an invalid result. Check the run before trying again."
		}
		return raw, ""
	}
	return nil, "The workflow ended without a result. Check the run before trying again."
}

func resultFile(data []byte) ([]byte, bool) {
	if len(data) > maxArchive {
		return nil, false
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(archive.File) != 1 {
		return nil, false
	}
	f := archive.File[0]
	const limit = 16 << 10
	if f.Name != "result.json" || !f.Mode().IsRegular() || f.UncompressedSize64 > limit {
		return nil, false
	}
	file, err := f.Open()
	if err != nil {
		return nil, false
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(raw) > limit {
		return nil, false
	}
	return raw, true
}

// Status is 429 for every rate limit, and otherwise the one GitHub sent. It also returns when to ask again,
// if that's known.
func Status(res *http.Response, data []byte, now time.Time) (status int, retry time.Time) {
	status = res.StatusCode
	after, used := res.Header.Get("Retry-After"), res.Header.Get("X-RateLimit-Remaining") == "0"
	if status == http.StatusForbidden && (after != "" || used || bytes.Contains(data, []byte("rate limit"))) {
		status = http.StatusTooManyRequests
	}
	if n, err := strconv.ParseUint(after, 10, 32); err == nil {
		retry = now.Add(time.Duration(n) * time.Second)
	} else if at, err := http.ParseTime(after); err == nil {
		retry = at
	} else if status == http.StatusTooManyRequests {
		retry = now.Add(time.Minute) // what GitHub asks for when it doesn't say
		if n, err := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && used {
			retry = time.Unix(n, 0)
		}
	}
	return status, retry
}

// Denied reports whether GitHub no longer takes a token for what it was asked.
func Denied(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusNotFound
}
