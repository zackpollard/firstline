package tools

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/providers/examples/localrunner"
	"github.com/zackpollard/firstline/internal/repository/repotest"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type workflowRun struct {
	ID      int64     `json:"id"`
	Event   string    `json:"event"`
	Title   string    `json:"display_title"`
	Created time.Time `json:"created_at"`
	Padding string    `json:"repository"`
}

// fakeActions is GitHub as a change sees it. Its run is number 12.
type fakeActions struct {
	t        *testing.T
	mu       sync.Mutex
	requests []string
	sent     map[string]string // the inputs of the only dispatch
	// answer takes over a request when it returns true.
	answer func(w http.ResponseWriter, r *http.Request) bool
	runs   []workflowRun // newest first
	run    string
	result string
}

func (f *fakeActions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path)
	if r.Method == http.MethodPost {
		var body struct{ Inputs map[string]string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.sent = body.Inputs
	}
	if f.answer != nil && f.answer(w, r) {
		return
	}
	switch _, path, _ := strings.Cut(r.URL.Path, "/actions/"); path {
	case "workflows/apply.yml/dispatches":
		w.WriteHeader(http.StatusNoContent)
	case "workflows/apply.yml/runs":
		q := r.URL.Query()
		since, err := time.Parse(time.RFC3339, strings.TrimPrefix(q.Get("created"), ">="))
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("per_page"))
		found := []workflowRun{}
		for _, run := range f.runs {
			if err != nil || !run.Created.Before(since) {
				found = append(found, run)
			}
		}
		at := max(page-1, 0) * size
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(found), "workflow_runs": found[min(at, len(found)):min(at+size, len(found))]})
	case "runs/12":
		_, _ = io.WriteString(w, f.run)
	case "runs/12/artifacts":
		if f.result == "" {
			_, _ = io.WriteString(w, `{"artifacts":[]}`)
			return
		}
		_, _ = io.WriteString(w, `{"artifacts":[{"id":22,"name":"result"}]}`)
	case "artifacts/22/zip":
		_, _ = w.Write(archiveResult(f.t, f.result))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeActions) asked(request string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, r := range f.requests {
		if strings.HasSuffix(r, request) {
			n++
		}
	}
	return n
}

// following is a change that an admin approved and the tick has just claimed.
type following struct {
	*env
	remote *repotest.Server
	hub    *fakeActions
	svc    *Service
	id     string
}

func follow(t *testing.T, e *env) *following {
	t.Helper()
	f := &following{env: e, remote: setupChange(t, e), hub: &fakeActions{t: t, run: `{"status":"completed","conclusion":"success","run_attempt":1}`}}
	e.user.Role = domain.RoleAdmin
	must(t, e.s.PutUser(bg, e.user))
	f.approve(proposal)
	server := httptest.NewServer(f.hub)
	t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	must(t, err)
	f.svc = New(e.Deps)
	f.svc.actions.Transport = actionsTransport{target}
	return f
}

func (f *following) approve(raw string) {
	f.t.Helper()
	f.id = f.call(f.agent(), propose, raw, domain.CallPendingApproval).CallID
	f.decide(f.id, core.ApprovalDecision{Approve: true})
	must(f.t, f.s.StartToolCall(bg, f.id, f.clk.Now(), f.clk.Now().Add(30*time.Minute)))
	f.hub.runs = []workflowRun{{ID: 12, Event: "workflow_dispatch", Title: "Firstline change " + f.id, Created: f.clk.Now()}}
}

func (f *following) change() store.Change {
	f.t.Helper()
	c, err := f.s.Change(bg, f.id)
	must(f.t, err)
	return c
}

// polls does the work of that many ticks, and checks the state after them.
func (f *following) polls(n int, want string) store.Change {
	f.t.Helper()
	for range n {
		must(f.t, f.svc.advance(bg, f.row(f.id), f.change()))
	}
	c := f.change()
	if c.State != want {
		f.t.Fatalf("%s: %s, want %s", c.State, c.Sentence, want)
	}
	return c
}

// signalling tells when the files have been read for the last time before the dispatch.
type signalling struct {
	core.Repositories
	read chan struct{}
}

func (s signalling) ChangeBase(ctx context.Context, v domain.Repository, p *domain.ChangePatch, raw json.RawMessage) (string, error) {
	defer close(s.read)
	return s.Repositories.ChangeBase(ctx, v, p, raw)
}

func TestNothingIsSentOnceSomethingElseWasDecided(t *testing.T) {
	config := func(write func(context.Context, *following) error) func(context.Context, *following) error {
		return func(ctx context.Context, f *following) error {
			return errors.Join(f.s.LockConfigApply(ctx), write(ctx, f))
		}
	}
	for name, edit := range map[string]func(context.Context, *following) error{
		"proposals turned off": config(func(ctx context.Context, f *following) error {
			v, err := f.s.Repository(ctx, f.change().RepositoryID)
			v.Changes, v.TokenEnc = nil, ""
			return errors.Join(err, f.s.PutRepository(ctx, v))
		}),
		"denied": config(func(ctx context.Context, f *following) error {
			return f.s.ReplacePolicyRules(ctx, []domain.PolicyRule{{Name: "no", Tools: []string{propose}, Effect: domain.EffectDeny, Enabled: true}})
		}),
		"resolved": func(ctx context.Context, f *following) error {
			i, err := f.s.IncidentForChange(ctx, f.incident.ID)
			now := f.clk.Now()
			i.Status, i.ResolvedAt = domain.IncidentResolved, &now
			return errors.Join(err, f.s.UpdateIncident(ctx, &i))
		},
		"ended by a leader of an earlier version": func(ctx context.Context, f *following) error {
			return f.s.FinishToolCall(ctx, f.id, domain.CallCancelled, domain.RanNo, "", true)
		},
		"stopped": func(ctx context.Context, f *following) error {
			err := errors.Join(f.s.LockToolCalls(ctx, f.incident.ID), f.s.LockIncident(ctx, f.incident.ID))
			run, runErr := f.s.Run(ctx, f.run.ID)
			return errors.Join(err, runErr, f.s.EndRun(ctx, run, domain.RunStopped, ""))
		},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				read := make(chan struct{})
				f.svc.Repositories = signalling{f.svc.Repositories, read}
				call, c, ended := f.row(f.id), f.change(), make(chan error, 1)
				must(t, e.s.Tx(bg, func(ctx context.Context) error {
					if err := edit(ctx, f); err != nil {
						return err
					}
					go func() { ended <- f.svc.advance(bg, call, c) }()
					<-read
					time.Sleep(200 * time.Millisecond) // for the dispatch to get as far as this lets it
					return nil
				}))
				if err := <-ended; err != nil && !errors.Is(err, domain.ErrConflict) {
					t.Fatal(err)
				}
				f.tick()
				if n := f.hub.asked("/dispatches"); n != 0 || f.change().State != "withdrawn" {
					t.Fatalf("sent %d times, %s", n, f.change().State)
				}
			})
		})
	}
}

// A workflow without the undo input refuses a request that has it, so only an undo may.
func TestAnUndoNamesTheChangeItReverses(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		f := follow(t, e)
		merge := func(commit, says string) {
			t.Helper()
			f.hub.result = fmt.Sprintf(`{"state":"merged","commit":%q}`, strings.Repeat(commit, 40))
			f.polls(3, "merged")
			if got := f.row(f.id).Output; !strings.Contains(got, says) {
				t.Errorf("%q doesn't say %q", got, says)
			}
		}
		merge("a", "propose undo with ID "+f.id)
		if _, sent := f.hub.sent["undo"]; sent || f.hub.sent["change"] != f.id {
			t.Fatal(f.hub.sent)
		}
		first := f.id
		f.remote.Push("merge", map[string]string{"app.yaml": strings.Replace(original, "/bad", "/ready", 1)})
		undo := `{"title":"Go back","reason":"Still 404","checks":"Expect 404","undo":%q}`
		f.approve(fmt.Sprintf(undo, first))
		merge("b", "propose the original change again")
		if f.hub.sent["undo"] != first || f.hub.sent["change"] != f.id {
			t.Fatal(f.hub.sent)
		}
		f.remote.Push("undone", map[string]string{"app.yaml": original})
		e.refused(e.agent(), propose, fmt.Sprintf(undo, f.id), "Propose the original change again")
	})
}

func TestTheExampleWorkflowTakesWhatFirstlineSends(t *testing.T) {
	data, err := os.ReadFile("../../deploy/github/apply.yml")
	must(t, err)
	var workflow struct {
		RunName string `yaml:"run-name"`
		On      struct {
			Dispatch struct {
				Inputs map[string]struct{ Required bool }
			} `yaml:"workflow_dispatch"`
		}
	}
	must(t, yaml.Unmarshal(data, &workflow))
	if workflow.RunName != "Firstline change ${{ inputs.change }}" {
		t.Error(workflow.RunName)
	}
	for _, undo := range []string{"", "tcl_1"} {
		provider, web, err := codehost.Resolve("https://example.invalid/team/repo")
		must(t, err)
		host, err := provider.Open(integration.NewRuntime(nil, nil, nil), web, "apply.yml", codehost.Access{})
		must(t, err)
		raw, err := host.Prepare(codehost.Change{Undo: undo})
		must(t, err)
		var body struct{ Inputs map[string]string }
		must(t, json.Unmarshal(raw, &body))
		for name, input := range workflow.On.Dispatch.Inputs {
			if _, sent := body.Inputs[name]; !sent && (input.Required || undo != "") {
				t.Errorf("%s is never sent", name)
			}
			delete(body.Inputs, name)
		}
		if len(body.Inputs) > 0 {
			t.Errorf("it doesn't take %v", body.Inputs)
		}
	}
}

func TestWhatAWorkflowSaysCannotHoldThePatch(t *testing.T) {
	wrapped := func(s string) string { // as openssl does it, in shorter lines than base64
		var b strings.Builder
		for ; len(s) > 64; s = s[64:] {
			b.WriteString(s[:64] + "\n")
		}
		return b.String() + s
	}
	decoded := func(f *following) string {
		data, err := base64.StdEncoding.DecodeString(f.hub.sent["patch"])
		must(f.t, err)
		z, err := gzip.NewReader(bytes.NewReader(data))
		must(f.t, err)
		patch, err := io.ReadAll(z)
		must(f.t, err)
		return string(patch)
	}
	for name, tc := range map[string]struct {
		state  string
		reason func(f *following) string
		kept   bool
	}{
		"the input": {state: "failed", reason: func(f *following) string {
			if !strings.Contains(decoded(f), "plantedsensitivevalue") {
				f.t.Fatal("the input has nothing to hide")
			}
			return "Bad patch: " + f.hub.sent["patch"]
		}},
		"in plain text": {state: "failed", reason: func(f *following) string {
			_, hunk, _ := strings.Cut(decoded(f), " @@\n")
			return "error: while searching for:\n" + hunk
		}},
		"a line of it":      {state: "refused", reason: func(*following) string { return "The guard doesn't allow 'probe: /ready'." }},
		"wrapped":           {state: "refused", reason: func(f *following) string { return wrapped(f.hub.sent["patch"]) }},
		"merged":            {state: "merged", reason: func(f *following) string { return "Applied " + f.hub.sent["patch"] }},
		"a credential":      {state: "refused", reason: func(*following) string { return "Line 1 may not hold 'plantedsensitivevalue'." }},
		"a usual sentence":  {state: "refused", reason: func(*following) string { return "The new value of probe in app.yaml, /ready, isn't on the list." }, kept: true},
		"a digest it knows": {state: "failed", reason: func(*following) string { return "It never used sha256:" + strings.Repeat("0a", 32) + "." }, kept: true},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				f.polls(2, "running")
				reason := tc.reason(f)
				raw, err := json.Marshal(map[string]string{"state": tc.state, "reason": reason, "commit": strings.Repeat("0a", 20)})
				must(t, err)
				f.hub.result = string(raw)
				c := f.polls(1, tc.state)
				entries, err := e.s.Timeline(bg, e.incident.ID, 0, 100)
				must(t, err)
				seen := fmt.Sprint(c.RepositoryChange, e.row(f.id), e.messages(), entries)
				if tc.kept {
					if !strings.Contains(c.Sentence, reason) {
						t.Fatal(c.Sentence)
					}
					return
				}
				if strings.Contains(seen, "plantedsensitivevalue") || strings.Contains(seen, f.hub.sent["patch"][:60]) || !strings.Contains(c.Sentence, "See the workflow run") {
					t.Fatal(c.Sentence)
				}
			})
		})
	}
}

func TestTheRunIsTheOneThatWasStarted(t *testing.T) {
	for name, told := range map[string]bool{"GitHub says which": true, "GitHub doesn't say": false} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				f.hub.result = `{"state":"merged","commit":"0123456789012345678901234567890123456789"}`
				// Somebody starts another run and calls it the same.
				f.hub.runs = append([]workflowRun{{ID: 13, Event: "workflow_dispatch", Title: f.hub.runs[0].Title, Created: e.clk.Now()}}, f.hub.runs...)
				if !told {
					if c := f.polls(2, "unknown"); c.RunURL != "" || !strings.Contains(c.Sentence, "More than one") {
						t.Fatal(c.Sentence, c.RunURL)
					}
					return
				}
				f.hub.answer = func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method == http.MethodPost {
						fmt.Fprint(w, `{"workflow_run_id":12,"run_url":"https://elsewhere.invalid","html_url":"https://elsewhere.invalid"}`)
					}
					return r.Method == http.MethodPost
				}
				if c := f.polls(1, "running"); !strings.HasSuffix(c.RunURL, "/team/deploy/actions/runs/12") {
					t.Fatal(c.RunURL)
				}
				f.polls(1, "merged")
			})
		})
	}
}

func TestFindingARunAmongManyOthers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		f := follow(t, e)
		ours := f.hub.runs[0]
		ours.Padding = strings.Repeat("x", 22<<10) // GitHub describes the repository twice in each
		f.hub.runs = nil
		for i := range 250 {
			run := ours
			if i != 133 {
				run.ID, run.Title = int64(1000-i), "Firstline change tcl_other"
			}
			run.Created = e.clk.Now().Add(time.Duration(133-i) * time.Minute)
			f.hub.runs = append(f.hub.runs, run)
		}
		// Another one starts between any two pages, which puts the last of a page on the next one too.
		newest := f.hub.runs[0]
		f.hub.answer = func(_ http.ResponseWriter, r *http.Request) bool {
			if r.URL.Query().Has("page") && r.URL.Query().Get("page") != "1" {
				f.hub.runs = append([]workflowRun{newest}, f.hub.runs...)
			}
			return false
		}
		f.polls(2, "running")
		if n := f.hub.asked("/runs"); n > 9 {
			t.Errorf("read %d pages, and most are older than the change", n)
		}
	})
}

// GitHub shows the newest 1,000 at most, and the right one may be behind them.
func TestOneMatchIsNotEnoughWhenGitHubHidesTheRest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		f := follow(t, e)
		copied := f.hub.runs[0]
		f.hub.runs = make([]workflowRun, 1000)
		for i := range f.hub.runs {
			f.hub.runs[i] = workflowRun{ID: int64(2000 - i), Event: copied.Event, Title: "Firstline change tcl_other", Created: copied.Created}
		}
		f.hub.runs[3] = copied
		f.polls(2, "starting")
	})
}

func TestOneAddressForEveryWayToConnect(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/team/app":                   "https://github.com/team/app",
		"https://github.com:443/team/app.git/":          "https://github.com/team/app",
		"ssh://git@github.com:22/team/app.git":          "https://github.com/team/app",
		"https://git.example.invalid:8443/team/app.git": "https://git.example.invalid:8443/team/app",
	} {
		if got, err := webAddress(domain.Repository{URL: raw}); got != want || err != nil {
			t.Errorf("%s: %s %v, want %s", raw, got, err, want)
		}
	}
}

func TestARunThatEndedWithoutItsOwnResult(t *testing.T) {
	for name, tc := range map[string]struct{ run, result, why string }{
		"cancelled":      {`{"status":"completed","conclusion":"cancelled","run_attempt":1}`, "", "without a result"},
		"run once more":  {`{"status":"completed","conclusion":"cancelled","run_attempt":2}`, `{"state":"merged","commit":"0123456789012345678901234567890123456789"}`, "again"},
		"another answer": {`{"status":"completed","conclusion":"success","run_attempt":2}`, `{"state":"refused"}`, "again"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				f.polls(2, "running")
				f.hub.run, f.hub.result = strings.Replace(tc.run, "completed", "in_progress", 1), tc.result
				f.polls(1, "running")
				f.hub.run = tc.run
				if c := f.polls(1, "unknown"); !strings.Contains(c.Sentence, tc.why) || c.Commit != "" {
					t.Fatal(c.Sentence)
				}
			})
		})
	}
}

func TestWhatGitHubRefuses(t *testing.T) {
	reset := func(e *env) http.Header {
		return http.Header{"X-Ratelimit-Remaining": {"0"}, "X-Ratelimit-Reset": {strconv.FormatInt(e.clk.Now().Add(7*time.Minute).Unix(), 10)}}
	}
	none := func(*env) http.Header { return nil }
	for name, tc := range map[string]struct {
		at      string // the end of the path that fails
		polls   int
		status  int
		headers func(e *env) http.Header
		body    string
		want    string
		why     string
		wait    time.Duration // how long nothing more is asked
	}{
		"dispatch, no permission":  {"/dispatches", 1, 403, none, `{"message":"Resource not accessible"}`, "refused", "permission", 0},
		"dispatch, used up":        {"/dispatches", 1, 403, reset, "", "refused", "limit", 0},
		"dispatch, too many":       {"/dispatches", 1, 429, none, "", "refused", "limit", 0},
		"dispatch, secondary":      {"/dispatches", 1, 403, none, `{"message":"You have exceeded a secondary rate limit"}`, "refused", "limit", 0},
		"dispatch, moved":          {"/dispatches", 1, 307, none, "", "refused", "address", 0},
		"dispatch, server error":   {"/dispatches", 1, 502, none, "", "starting", "starting", 0},
		"search, revoked":          {"apply.yml/runs", 2, 401, none, "", "unknown", "token", 0},
		"search, no permission":    {"apply.yml/runs", 2, 403, none, "", "unknown", "token", 0},
		"search, not found":        {"apply.yml/runs", 2, 404, none, "", "unknown", "find", 0},
		"search, used up":          {"apply.yml/runs", 2, 403, reset, "", "starting", "", 7 * time.Minute},
		"search, too many":         {"apply.yml/runs", 2, 429, none, "", "starting", "", time.Minute},
		"search, server error":     {"apply.yml/runs", 2, 500, none, "", "starting", "", 0},
		"follow, revoked":          {"/runs/12", 3, 401, none, "", "unknown", "token", 0},
		"follow, not found":        {"/runs/12", 3, 404, none, "", "unknown", "find", 0},
		"follow, used up":          {"/runs/12", 3, 403, reset, "", "running", "", 7 * time.Minute},
		"artifacts, no permission": {"/artifacts", 3, 403, none, "", "unknown", "token", 0},
		"result, expired":          {"/zip", 3, 410, none, "", "unknown", "find", 0},
		"result, server error":     {"/zip", 3, 503, none, "", "running", "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				f.hub.result = `{"state":"refused","reason":"No."}`
				f.hub.answer = func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, tc.at) {
						return false
					}
					for k, v := range tc.headers(e) {
						w.Header()[k] = v
					}
					w.WriteHeader(tc.status)
					_, _ = io.WriteString(w, tc.body)
					return true
				}
				c := f.polls(tc.polls, tc.want)
				if !strings.Contains(c.Sentence, tc.why) {
					t.Errorf("%q doesn't mention %q", c.Sentence, tc.why)
				}
				if wait := time.UnixMilli(c.Next).Sub(e.clk.Now()); tc.wait > 0 && (wait < tc.wait || wait > tc.wait+time.Second) {
					t.Errorf("waits %s, want %s", wait, tc.wait)
				}
				if n := f.hub.asked("/dispatches"); n != 1 {
					t.Errorf("sent %d times", n)
				}
			})
		})
	}
}

// watched is a code host that can't use any access, and keeps what it was given.
type watched struct {
	codehost.Host
	access *codehost.Access
}

func init() {
	d := localrunner.Definition()
	d.Kind = "watched"
	open := d.Open
	d.Open = func(rt integration.Runtime, web, workflow string, access codehost.Access) (codehost.Host, error) {
		h, err := open(rt, web, workflow, access)
		return watched{h, &access}, err
	}
	codehost.Register(d)
}

func TestACodeHostGetsOnlyTheAccessItTakes(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		box, err := secretbox.New(strings.Repeat("k", 32))
		must(t, err)
		e.Box = box
		v := domain.Repository{ID: "repo_1", URL: localrunner.Definition().Example.Address, TokenEnc: box.Seal("repo_1", "private-value"), Changes: &domain.ChangeSettings{Workflow: "preview"}}
		h, err := e.changeHost(bg, v)
		must(t, err)
		if access := h.(watched).access; access.Token != "" || access.Renew != nil || access.Download == nil {
			t.Errorf("a host without credentials got %+v", access)
		}
		v.Changes.GitHubApp = true
		if _, err := e.changeHost(bg, v); !errors.Is(err, codehost.Refused("Local runner can't use the GitHub App")) {
			t.Errorf("used the app anyway: %v", err)
		}
	})
}

// A code host can go missing with a downgrade. Its changes end then, so that people don't wait
// for them forever.
func TestAChangeWithoutItsCodeHostEnds(t *testing.T) {
	for state, want := range map[string]string{"waiting": "withdrawn", "starting": "unknown"} {
		t.Run(state, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				if state == "starting" {
					f.hub.runs = nil
					f.polls(1, "starting")
				}
				// The settings are the ones that were approved, as when only Firstline changes.
				id := f.change().RepositoryID
				e.exec(`UPDATE repositories SET url = ? WHERE id = ?`, "http://code.example.invalid/app", id)
				v, err := e.s.Repository(bg, id)
				must(t, err)
				e.exec(`UPDATE tool_calls SET server_version = ? WHERE id = ?`, store.RepositoryVersion(v), f.id)
				if _, _, err := codehost.Resolve(v.URL); err == nil {
					t.Fatal("the test needs an address that nobody takes")
				}
				c := f.polls(1, want)
				if !strings.Contains(c.Sentence, "has no code host for this address") {
					t.Error(c.Sentence)
				}
			})
		})
	}
}
