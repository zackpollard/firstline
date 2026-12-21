package tools

import (
	"cmp"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/repository/settings"
	"github.com/zackpollard/firstline/internal/store"
)

func TestGitHubAppWorkflow(t *testing.T) {
	root := httptest.NewTLSServer(http.NotFoundHandler())
	cert := filepath.Join(t.TempDir(), "root.crt")
	must(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Certificate().Raw}), 0600))
	root.Close()
	t.Setenv("SSL_CERT_FILE", cert)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	each(t, func(t *testing.T, e *env) {
		git := setupChange(t, e)
		archive := archiveResult(t, `{"state":"merged","commit":"0123456789012345678901234567890123456789","pull":17,"reason":"ok"}`)
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			switch {
			case strings.HasPrefix(path, "/team/deploy.git/"):
				user, pass, ok := r.BasicAuth()
				if !ok || user != "x-access-token" || pass != "contents-only" {
					t.Error("incorrect Git authorization")
				}
				git.ServeHTTP(w, r)
			case strings.HasSuffix(path, "/installation"):
				fmt.Fprint(w, `{"id":1,"app_id":2,"permissions":{"contents":"read","actions":"write"}}`)
			case strings.HasSuffix(path, "/access_tokens"):
				var b struct {
					Permissions  map[string]string
					Repositories []string
				}
				if json.NewDecoder(r.Body).Decode(&b) != nil || len(b.Permissions) != 1 || len(b.Repositories) != 1 || b.Repositories[0] != "deploy" {
					t.Error("incorrect scope")
				}
				for permission := range b.Permissions {
					fmt.Fprintf(w, `{"token":"%s-only","expires_at":%q}`, permission, time.Now().Add(time.Hour).Format(time.RFC3339))
				}
			default:
				if r.Header.Get("Authorization") != "Bearer actions-only" {
					t.Error("incorrect workflow authorization")
				}
				switch {
				case strings.HasSuffix(path, "/dispatches"):
					fmt.Fprint(w, `{"workflow_run_id":12}`)
				case strings.HasSuffix(path, "/runs/12"):
					fmt.Fprint(w, `{"status":"completed"}`)
				case strings.HasSuffix(path, "/12/artifacts"):
					fmt.Fprint(w, `{"artifacts":[{"id":22,"name":"result"}]}`)
				case strings.HasSuffix(path, "/22/zip"):
					_, _ = w.Write(archive)
				default:
					t.Error(path)
					w.WriteHeader(404)
				}
			}
		}))
		defer srv.Close()
		sealed, err := githubapp.Seal(e.Box, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
		must(t, err)
		must(t, e.s.PutGitHubApp(bg, e.Box, store.GitHubApp{ID: 2, Server: srv.URL, KeyEnc: sealed}))
		rows, err := e.s.Repositories(bg)
		must(t, err)
		git.Input.URL = srv.URL + "/team/deploy.git"
		git.Input.Credential = &settings.RepositoryCredential{GitHubApp: true}
		git.Input.Changes.GitHubApp = true
		git.Input.Changes.Token = ""
		v, err := git.Input.Apply(e.Box, rows[0])
		must(t, err)
		must(t, e.s.PutRepository(bg, v))
		id := e.call(e.agent(), propose, proposal, domain.CallPendingApproval).CallID
		e.user.Role = domain.RoleAdmin
		must(t, e.s.PutUser(bg, e.user))
		e.decide(id, core.ApprovalDecision{Approve: true})
		_, err = New(e.Deps).Tick(bg)
		must(t, err)
		waitChange(t, e, id, func(c store.Change) bool { return c.State == "running" })
		e.clk.Advance(time.Minute)
		_, err = New(e.Deps).Tick(bg)
		must(t, err)
		e.settled(id, domain.CallSucceeded)
	})
}

func TestAppReplacementEndsApproval(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		remote := setupChange(t, e)
		app := store.GitHubApp{ID: 2, Server: "https://github.com", KeyEnc: e.Box.Seal("github-app", "first")}
		must(t, e.s.PutGitHubApp(bg, e.Box, app))
		rows, err := e.s.Repositories(bg)
		must(t, err)
		remote.Input.Changes.Token = ""
		remote.Input.Changes.GitHubApp = true
		v, err := remote.Input.Apply(e.Box, rows[0])
		must(t, err)
		must(t, e.s.PutRepository(bg, v))
		id := e.call(e.agent(), propose, proposal, domain.CallPendingApproval).CallID
		app, err = e.s.GitHubApp(bg)
		must(t, err)
		app.KeyEnc = e.Box.Seal("github-app", "second")
		must(t, e.s.PutGitHubApp(bg, e.Box, app))
		e.user.Role = domain.RoleAdmin
		must(t, e.s.PutUser(bg, e.user))
		_, err = e.Decide(bg, e.user.ID, id, core.ApprovalDecision{Approve: true})
		if !isConflict(err, "changed") {
			t.Fatal("stale approval", err)
		}
		e.tick()
		e.settled(id, domain.CallCancelled)
	})
}

// TestAppAccessDuringAChange follows a workflow while GitHub takes the app's access away.
func TestAppAccessDuringAChange(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	raw := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	for name, tc := range map[string]struct {
		lookup  int    // the status of the installation lookup, once the workflow has started
		grants  string // what the installation allows by then
		headers bool   // whether GitHub says that the limit is used up
		body    string
		refuses bool // whether GitHub takes back the token it gave first
		early   bool // whether that's before the dispatch
		replica bool // whether another replica follows the workflow, without a token of its own yet
		want    string
		why     string
		wait    time.Duration
	}{
		"revoked":                        {lookup: 401, replica: true, want: "unknown", why: "rejected the app"},
		"suspended":                      {lookup: 403, replica: true, want: "unknown", why: "suspended"},
		"removed":                        {lookup: 404, replica: true, want: "unknown", why: "Repository access"},
		"no permission":                  {grants: "read", replica: true, want: "unknown", why: "actions: write"},
		"used up":                        {lookup: 403, headers: true, replica: true, want: "running", wait: 7 * time.Minute},
		"secondary limit":                {lookup: 403, body: `{"message":"You have exceeded a secondary rate limit"}`, replica: true, want: "running"},
		"server error":                   {lookup: 502, replica: true, want: "running"},
		"token taken back":               {refuses: true, want: "merged", why: "merged"},
		"token taken back, app removed":  {refuses: true, lookup: 404, want: "unknown", why: "Repository access"},
		"token taken back, used up":      {refuses: true, lookup: 403, headers: true, want: "running", wait: 7 * time.Minute},
		"token taken back, server error": {refuses: true, lookup: 502, want: "running"},
		"before the dispatch":            {refuses: true, early: true, want: "refused", why: "workflow token"},
		"before the dispatch, removed":   {refuses: true, early: true, lookup: 404, want: "refused", why: "Repository access"},
		"before the dispatch, used up":   {refuses: true, early: true, lookup: 403, headers: true, want: "refused", why: "workflow token"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				f := follow(t, e)
				f.hub.result = `{"state":"merged","commit":"0123456789012345678901234567890123456789"}`
				var later, minted int
				github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch path := r.URL.Path; {
					case strings.HasPrefix(path, "/team/deploy.git/"):
						f.remote.ServeHTTP(w, r)
					case strings.HasSuffix(path, "/installation"):
						grants := "write"
						if later > 0 {
							if tc.headers {
								w.Header().Set("X-RateLimit-Remaining", "0")
								w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(e.clk.Now().Add(7*time.Minute).Unix(), 10))
							}
							if tc.lookup != 0 {
								w.WriteHeader(tc.lookup)
								_, _ = io.WriteString(w, tc.body)
								return
							}
							grants = cmp.Or(tc.grants, grants)
						}
						fmt.Fprintf(w, `{"id":1,"app_id":2,"permissions":{"contents":"read","actions":%q}}`, grants)
					case strings.HasSuffix(path, "/access_tokens"):
						minted++
						fmt.Fprintf(w, `{"token":"token-%d","expires_at":%q}`, minted, time.Now().Add(time.Hour).Format(time.RFC3339))
					}
				}))
				t.Cleanup(github.Close)
				sealed, err := githubapp.Seal(e.Box, raw)
				must(t, err)
				must(t, e.s.PutGitHubApp(bg, e.Box, store.GitHubApp{ID: 2, Server: github.URL, KeyEnc: sealed}))
				rows, err := e.s.Repositories(bg)
				must(t, err)
				in := f.remote.Input
				in.URL, in.Credential = github.URL+"/team/deploy.git", &settings.RepositoryCredential{GitHubApp: true}
				in.Changes.GitHubApp, in.Changes.Token = true, ""
				v, err := in.Apply(e.Box, rows[0])
				must(t, err)
				must(t, e.s.PutRepository(bg, v))
				e.clk.Advance(time.Minute)
				f.approve(proposal)
				first, err := f.svc.appTokens.Token(bg, e.s, e.Box, v.URL, "actions", "")
				must(t, err)
				f.hub.answer = func(w http.ResponseWriter, r *http.Request) bool {
					if later == 0 || !tc.refuses || r.Header.Get("Authorization") != "Bearer "+first {
						return false
					}
					w.WriteHeader(401)
					return true
				}
				if !tc.early {
					f.polls(1, "starting")
					f.polls(1, "running")
				}
				later++
				if tc.replica {
					transport := f.svc.actions.Transport
					f.svc = New(e.Deps)
					f.svc.actions.Transport = transport
				}
				_ = f.svc.advance(bg, f.row(f.id), f.change())
				c := f.change()
				if c.State != tc.want || !strings.Contains(c.Sentence, tc.why) {
					t.Fatalf("%s: %s", c.State, c.Sentence)
				}
				if wait := time.UnixMilli(c.Next).Sub(e.clk.Now()); tc.wait > 0 && (wait < tc.wait-time.Second || wait > tc.wait+time.Second) {
					t.Errorf("waits %s, want %s", wait, tc.wait)
				}
				if n := f.hub.asked("/dispatches"); n != 1 {
					t.Errorf("sent %d times", n)
				}
				later = 0
				next, err := f.svc.appTokens.Token(bg, e.s, e.Box, v.URL, "actions", "")
				must(t, err)
				if tc.refuses && next == first {
					t.Error("kept a token that GitHub took back")
				}
			})
		})
	}
}
