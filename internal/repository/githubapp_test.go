package repository

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/repository/repotest"
	"github.com/zackpollard/firstline/internal/repository/settings"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// hub is GitHub with one app, one repository, and a new token each time it's asked. Git only takes the newest.
type hub struct {
	*Service
	db    *store.Store
	clk   *clock.Fake
	v     domain.Repository
	mints int
	reads []string // the tokens that Git was sent
	// lost is what the installation lookup answers instead, and refuse what Git answers to the first token.
	lost, refuse int
	minting      func()
}

func appRepository(t *testing.T) *hub {
	t.Helper()
	db, clk := storetest.New(t)
	box, _ := secretbox.New(strings.Repeat("k", 32))
	h := &hub{Service: New(db, box, clk, t.TempDir()), db: db, clk: clk}
	remote := repotest.Start(t, "Change port", map[string]string{"app.yaml": "port: 9000\n"})
	server := httpsServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation"):
			if h.lost != 0 {
				w.WriteHeader(h.lost)
				return
			}
			fmt.Fprint(w, `{"id":1,"app_id":2,"permissions":{"contents":"read"}}`)
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			if h.minting != nil {
				h.minting()
			}
			h.mints++
			fmt.Fprintf(w, `{"token":"token-%d","expires_at":%q}`, h.mints, time.Now().Add(time.Hour).Format(time.RFC3339))
		default:
			_, token, _ := r.BasicAuth()
			h.reads = append(h.reads, token)
			if h.refuse != 0 && token == "token-1" {
				w.WriteHeader(h.refuse)
				return
			}
			remote.ServeHTTP(w, r)
		}
	})
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	sealed, err := githubapp.Seal(box, string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})))
	must(t, err)
	must(t, db.PutGitHubApp(t.Context(), box, store.GitHubApp{ID: 2, Server: server.URL, KeyEnc: sealed}))
	in := settings.RepositoryInput{Name: "deploy", Branch: "main", URL: server.URL + "/team/deploy.git", Credential: &settings.RepositoryCredential{GitHubApp: true}}
	h.v, err = in.Apply(box, domain.Repository{})
	must(t, err)
	must(t, db.PutRepository(t.Context(), h.v))
	return h
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// replace connects the app again, as an admin does with another key.
func (h *hub) replace(t *testing.T) {
	app, err := h.db.GitHubApp(t.Context())
	must(t, err)
	must(t, h.db.PutGitHubApp(t.Context(), h.box, app))
}

func TestAReadThatWaitedWhileTheAppChanged(t *testing.T) {
	h := appRepository(t)
	read := func(version string) string {
		t.Helper()
		res, err := h.Call(t.Context(), "repo_read", json.RawMessage(`{"path":"app.yaml"}`), version)
		must(t, err)
		if version != "" && res.IsError != res.NotSent {
			t.Fatal(res.Output)
		}
		return res.Output
	}
	if out := read(store.RepositoryVersion(h.v)); !strings.Contains(out, "port: 9000") {
		t.Fatal(out)
	}
	// This one got past the version check, and then had to wait for others. There's a copy it could answer from.
	h.replace(t)
	h.clk.Advance(time.Minute)
	reads := len(h.reads)
	out, err := h.use(t.Context(), h.v, func(context.Context, *git.Repository, plumbing.Hash) (string, error) { return "content", nil })
	if err == nil || out != "" || len(h.reads) != reads {
		t.Errorf("read %q as the new app: %v", out, err)
	}
	h.replace(t)
	h.v, err = h.db.Repository(t.Context(), h.v.ID)
	must(t, err)
	h.minting = func() { h.minting = nil; h.replace(t) }
	if out := read(store.RepositoryVersion(h.v)); !strings.Contains(out, "This wasn't run, because the settings of the repository deploy changed") {
		t.Error(out)
	}
	if out := read(""); !strings.Contains(out, "port: 9000") {
		t.Error(out)
	}
}

func TestATokenThatGitHubTookBack(t *testing.T) {
	for _, status := range []int{401, 403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			h := appRepository(t)
			must(t, h.Test(t.Context(), h.v))
			h.refuse = status
			if err := h.Test(t.Context(), h.v); err != nil || h.mints != 2 {
				t.Fatal("kept using the old token", h.reads, err)
			}
			if err := h.Test(t.Context(), h.v); err != nil || h.mints != 2 {
				t.Fatal("did not keep the new one", h.reads, err)
			}
		})
	}
	h := appRepository(t)
	must(t, h.Test(t.Context(), h.v))
	h.refuse, h.lost = 404, 404
	if err := h.Test(t.Context(), h.v); err == nil || !strings.Contains(err.Error(), "Repository access") {
		t.Fatal("did not say what to change", err)
	}
	h = appRepository(t)
	must(t, h.Test(t.Context(), h.v))
	h.refuse = 429
	if err := h.Test(t.Context(), h.v); err == nil || h.mints != 1 {
		t.Fatal("asked for more when there was too much already", err)
	}
}
