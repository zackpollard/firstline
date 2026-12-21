package app

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func TestGitHubSecrets(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	raw := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	github := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/app-manifests/one-time-code/conversions":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 18, "name": "Demo", "slug": "demo", "owner": map[string]string{"login": "team"}, "pem": raw, "client_secret": "client-marker", "webhook_secret": "hook-marker"})
		case "/api/v3/repos/team/app/installation":
			fmt.Fprint(w, `{"id":67,"app_id":18,"permissions":{"contents":"read"}}`)
		case "/api/v3/app/installations/67/access_tokens":
			fmt.Fprintf(w, `{"token":"installation-marker","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339))
		case "/team/app.git/info/refs":
			_, token, _ := r.BasicAuth()
			if token != "installation-marker" {
				t.Error("missing installation token")
			}
			http.Error(w, "installation-marker", http.StatusForbidden)
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(github.Close)
	cert := filepath.Join(t.TempDir(), "root.crt")
	must(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: github.Certificate().Raw}), 0600))
	t.Setenv("SSL_CERT_FILE", cert)
	servers(t, func(s *server) {
		var form struct{ Address string }
		s.call("POST", "/api/v1/github-app/manifest", map[string]any{"server": github.URL, "read": true, "changes": false}, &form)
		u, err := url.Parse(form.Address)
		must(s.t, err)
		state := u.Query().Get("state")
		if state == "" || strings.Contains(s.dump()["github_states"], state) {
			s.t.Fatal("manifest state was missing or stored in clear")
		}
		var app store.GitHubApp
		s.call("POST", "/api/v1/github-app/convert", map[string]string{"code": "one-time-code", "state": state}, &app)
		var repo domain.Repository
		s.call("POST", "/api/v1/repositories", map[string]any{"name": "deploy", "branch": "main", "url": github.URL + "/team/app.git", "credential": map[string]bool{"githubApp": true}}, &repo)
		w := s.as(caller{cookie: s.cookie}, "POST", "/api/v1/repositories/"+repo.ID+"/test", "")
		if w.Code != 422 || !strings.Contains(w.Body.String(), "403") || strings.Contains(w.Body.String(), "marker") {
			s.t.Fatal("unexpected Git error", w.Code)
		}
		for name, rows := range s.dump() {
			if strings.Contains(rows, "PRIVATE KEY") || strings.Contains(rows, "-marker") || strings.Contains(rows, "one-time-code") {
				s.t.Error("credential in", name)
			}
		}
	})
}
