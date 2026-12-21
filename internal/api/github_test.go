package api

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestGitHubManifest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		c.Box, _ = secretbox.New(strings.Repeat("x", 32))
		home, _ := url.Parse("https://console.example.invalid")
		c.Config = &config.Config{PublicURL: home}
		c.request(t, domain.RoleResponder, "GET", "/github-app", "", 403, nil)
		c.request(t, domain.RoleResponder, "POST", "/github-app/manifest", `{"read":true,"changes":true}`, 403, nil)
		u := &domain.User{Email: "admin@example.invalid", Name: "Ada", Role: domain.RoleAdmin}
		must(t, db.PutUser(t.Context(), u))
		ctx := auth.WithPrincipal(t.Context(), &auth.Principal{User: u, SessionID: "original"})
		must(t, db.InsertSession(ctx, domain.Session{ID: "original", TokenHash: "hash", UserID: u.ID, CreatedAt: clk.Now(), LastSeenAt: clk.Now(), ExpiresAt: clk.Now().Add(time.Minute)}))
		start := func() string {
			form, err := c.githubManifest(ctx, &Sent[githubStart]{Body: githubStart{Read: true, Organisation: "team"}})
			must(t, err)
			address, err := url.Parse(form.Address)
			must(t, err)
			var m struct {
				Name        string
				Permissions map[string]string `json:"default_permissions"`
				Redirect    string            `json:"redirect_url"`
				Setup       string            `json:"setup_url"`
				Hook        struct {
					URL    string
					Active *bool
				} `json:"hook_attributes"`
			}
			must(t, json.Unmarshal([]byte(form.Manifest), &m))
			if address.Path != "/organizations/team/settings/apps/new" || !strings.Contains(m.Name, home.Host) || len(m.Permissions) != 2 || m.Permissions["contents"] != "read" || m.Permissions["metadata"] != "read" || m.Redirect != home.String()+"/app/responder/tools/github" || m.Setup != home.String()+"/app/responder/tools/installation" {
				t.Fatal("wrong manifest")
			}
			if m.Hook.URL == "" || m.Hook.Active == nil || *m.Hook.Active {
				t.Fatal("GitHub refuses a webhook without an address, and this one has to be off")
			}
			return address.Query().Get("state")
		}
		// The console posts the manifest to this address as it is.
		form, err := c.githubManifest(ctx, &Sent[githubStart]{Body: githubStart{Read: true, Organisation: "team", Server: "https://GIT.example.invalid:443/"}})
		must(t, err)
		if to, _, _ := strings.Cut(form.Address, "?state="); to != "https://git.example.invalid/organizations/team/settings/apps/new" {
			t.Fatal(form.Address)
		}
		for _, in := range []githubStart{
			{Server: "http://git.example.invalid"}, {Server: "https://git.example.invalid@other.example.invalid"}, {Server: "https://git.example.invalid/elsewhere"},
			{Server: "https://git.example.invalid?next="}, {Server: "javascript:alert(1)"}, {Organisation: "../elsewhere"}, {Organisation: "team?next="},
		} {
			in.Read = true
			if form, err := c.githubManifest(ctx, &Sent[githubStart]{Body: in}); err == nil {
				t.Errorf("%+v gave %s", in, form.Address)
			}
		}
		if form, err := c.githubManifest(ctx, &Sent[githubStart]{Body: githubStart{Read: true, Name: strings.Repeat("a", 35)}}); err == nil {
			t.Error("GitHub refuses this name", form.Manifest)
		}
		state := start()
		finish := func(session, user string) bool {
			server, err := db.FinishGitHub(ctx, state, session, user, "", clk.Now().Unix())
			return err == nil && server == "https://github.com"
		}
		if finish("other", u.ID) || finish("original", "other") || !finish("original", u.ID) || finish("original", u.ID) {
			t.Fatal("foreign or replayed state")
		}
		state = start()
		clk.Advance(2 * time.Minute)
		if !finish("new", u.ID) {
			t.Fatal("could not resume after sign-in")
		}
		state = start()
		clk.Advance(time.Hour)
		if finish("original", u.ID) {
			t.Fatal("expired state accepted")
		}
		must(t, db.PutGitHubApp(ctx, c.Box, store.GitHubApp{ID: 7, KeyEnc: c.Box.Seal("github-app", "key-marker")}))
		var result json.RawMessage
		c.request(t, domain.RoleAdmin, "GET", "/github-app", "", 200, &result)
		if strings.Contains(string(result), "key-marker") || strings.Contains(string(result), "v1.") {
			t.Fatal("exposed key")
		}
		c.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/disconnect", "stale", "{}", 409, nil)
	})
}

func TestGitHubName(t *testing.T) {
	for host, want := range map[string]string{
		"example.org":                                   "Firstline example.org",
		"firstline.some-company.example":                "firstline.some-company.example",
		"firstline.a-much-longer-name-of.a-company.org": "firstline.a-much-longer-name-of.a",
	} {
		if got := githubName(host); got != want || len(got) > 34 {
			t.Errorf("%s: %q", host, got)
		}
	}
}

func TestGitHubReturns(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	raw := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	// first is what GitHub answers about the first installation, when that isn't 200.
	// listed is the installation it names when asked for all of them.
	github := func(first, listed *atomic.Int32) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if status := first.Load(); status != 0 && r.URL.Path == "/api/v3/app/installations/12" {
				w.WriteHeader(int(status))
				return
			}
			switch r.URL.Path {
			case "/api/v3/app/installations/34":
				fmt.Fprint(w, `{"id":34,"app_id":6,"account":{"login":"team"}}`)
			case "/api/v3/app-manifests/example/conversions":
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 6, "name": "Demo", "slug": "demo", "owner": map[string]string{"login": "team", "type": "Organization"}, "client_secret": "client-marker", "webhook_secret": "hook-marker", "pem": raw})
			case "/api/v3/app/installations/12":
				fmt.Fprint(w, `{"id":12,"app_id":6,"account":{"login":"team"},"permissions":{"contents":"read"},"repository_selection":"selected"}`)
			case "/api/v3/app/installations":
				if n := listed.Load(); n != 0 {
					fmt.Fprintf(w, `[{"id":%d}]`, n)
				} else {
					fmt.Fprint(w, `[]`)
				}
			case "/api/v3/app/installations/12/access_tokens", "/api/v3/app/installations/34/access_tokens":
				var b struct{ Permissions map[string]string }
				if json.NewDecoder(r.Body).Decode(&b) != nil || len(b.Permissions) != 1 || b.Permissions["metadata"] != "read" {
					t.Error("expected metadata only")
				}
				fmt.Fprint(w, `{"token":"metadata-marker"}`)
			case "/api/v3/installation/repositories":
				if r.Header.Get("Authorization") != "Bearer metadata-marker" {
					t.Error("expected installation authorization")
				}
				fmt.Fprint(w, `{"repositories":[{"full_name":"team/app"}]}`)
			default:
				http.Error(w, "error-marker", 404)
			}
		}
	}
	root := httptest.NewTLSServer(http.NotFoundHandler())
	root.Close()
	cert := filepath.Join(t.TempDir(), "cert.pem")
	must(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Certificate().Raw}), 0600))
	t.Setenv("SSL_CERT_FILE", cert)
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		var first, listed atomic.Int32
		server := httptest.NewTLSServer(github(&first, &listed))
		t.Cleanup(server.Close)
		a, b := newConsole(db, clk), newConsole(db, clk)
		var output bytes.Buffer
		a.Log = slog.New(slog.NewTextHandler(&output, nil))
		b.Log = a.Log
		a.Box, _ = secretbox.New(strings.Repeat("x", 32))
		b.Box = a.Box
		home, _ := url.Parse("https://console.example.invalid")
		a.Config = &config.Config{PublicURL: home}
		ctx := auth.WithPrincipal(t.Context(), &auth.Principal{SessionID: "session", User: &domain.User{ID: "admin", Role: domain.RoleAdmin}})
		form, err := a.githubManifest(ctx, &Sent[githubStart]{Body: githubStart{Read: true, Server: server.URL}})
		must(t, err)
		address, err := url.Parse(form.Address)
		must(t, err)
		body, _ := json.Marshal(githubReturn{State: address.Query().Get("state"), Code: "example"})
		req := httptest.NewRequestWithContext(ctx, "POST", "/api/v1/github-app/convert", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		b.mux.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal("conversion", w.Code)
		}
		output.Write(w.Body.Bytes())
		var reply json.RawMessage
		tag := a.requestVersion(t, domain.RoleAdmin, "GET", "/github-app", "", "", 200, &reply)
		output.Write(reply)
		a.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":8}`, 422, &reply)
		output.Write(reply)
		a.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":12}`, 200, &reply)
		output.Write(reply)
		b.request(t, domain.RoleAdmin, "POST", "/github-app/check", "", 200, &reply)
		output.Write(reply)
		if !strings.Contains(string(reply), "team/app") {
			t.Fatal("no repository list")
		}
		stale := tag
		tag = b.requestVersion(t, domain.RoleAdmin, "GET", "/github-app", "", "", 200, &reply)
		// Someone installed the app again on GitHub. That only counts once the first installation is gone.
		b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":34}`, 409, &reply)
		if !strings.Contains(string(reply), "already installed for team") {
			t.Fatal(string(reply))
		}
		// The page that says so can be loaded again.
		if again := b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":12}`, 200, nil); again != tag {
			t.Fatal("ended approvals for nothing")
		}
		first.Store(429)
		b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":34}`, 422, nil)
		b.request(t, domain.RoleAdmin, "POST", "/github-app/check", "", 422, &reply)
		if strings.Contains(string(reply), "body.installation") {
			t.Fatal("took a rate limit for a lost installation")
		}
		first.Store(404)
		b.request(t, domain.RoleAdmin, "POST", "/github-app/check", "", 422, &reply)
		if !strings.Contains(string(reply), "body.installation") {
			t.Fatal(string(reply))
		}
		b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", stale, `{"installation":34}`, 409, nil)
		b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":35}`, 422, nil)
		b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/install", tag, `{"installation":34}`, 200, &reply)
		output.Write(reply)
		if app, err := db.GitHubApp(ctx); err != nil || app.ID != 6 || app.Installation != 34 || app.KeyEnc == "" {
			t.Fatal("did not keep the app", app.Installation, err)
		}
		// The tab was closed before GitHub came back with the number, for the first installation or a later one.
		for _, known := range []int64{0, 12} {
			app, err := db.GitHubApp(ctx)
			must(t, err)
			app.Installation = known
			must(t, db.PutGitHubApp(ctx, a.Box, app))
			listed.Store(0)
			b.request(t, domain.RoleAdmin, "POST", "/github-app/check", "", 422, &reply)
			if !strings.Contains(string(reply), "body.installation") {
				t.Fatal(string(reply))
			}
			listed.Store(34)
			b.request(t, domain.RoleAdmin, "POST", "/github-app/check", "", 200, &reply)
			if app, err = db.GitHubApp(ctx); err != nil || app.Installation != 34 || app.Account != "team" || app.KeyEnc == "" {
				t.Fatal("did not find the installation", known, app.Installation, err)
			}
		}
		tag = b.requestVersion(t, domain.RoleAdmin, "GET", "/github-app", "", "", 200, &reply)
		b.requestVersion(t, domain.RoleAdmin, "POST", "/github-app/disconnect", tag, "{}", 200, &reply)
		output.Write(reply)
		app, err := db.GitHubApp(ctx)
		must(t, err)
		if app.KeyEnc != "" || app.ID != 0 {
			t.Fatal("did not forget key")
		}
		audit, err := db.Audit(ctx, 0, 100)
		must(t, err)
		if len(audit) != 14 {
			t.Fatal("audit count", len(audit))
		}
		must(t, json.NewEncoder(&output).Encode(audit))
		if strings.Contains(output.String(), "PRIVATE KEY") || strings.Contains(output.String(), "-marker") {
			t.Fatal("secret in logs, audit or API")
		}
	})
}
