package githubapp

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func verify(t *testing.T, key *rsa.PublicKey, header string) {
	t.Helper()
	p := strings.Split(strings.TrimPrefix(header, "Bearer "), ".")
	if len(p) != 3 {
		t.Error("no signed request")
		return
	}
	digest := sha256.Sum256([]byte(p[0] + "." + p[1]))
	sig, _ := base64.RawURLEncoding.DecodeString(p[2])
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig) != nil {
		t.Error("invalid signature")
	}
	raw, _ := base64.RawURLEncoding.DecodeString(p[1])
	var claims struct{ Iat, Exp, Iss int64 }
	if json.Unmarshal(raw, &claims) != nil || claims.Iss != 12 || claims.Exp-claims.Iat > 600 || claims.Exp <= time.Now().Unix() || claims.Iat > time.Now().Unix()-60 {
		t.Error("invalid claims")
	}
}

func TestGitHub(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	box, _ := secretbox.New(strings.Repeat("x", 32))
	if _, err := Seal(box, "bad-key"); err == nil || strings.Contains(err.Error(), "bad-key") {
		t.Fatal("unsafe key validation")
	}
	root := httptest.NewTLSServer(http.NotFoundHandler())
	cert := filepath.Join(t.TempDir(), "root.crt")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	root.Close()
	t.Setenv("SSL_CERT_FILE", cert)
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		var minted atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimPrefix(r.URL.Path, "/api/v3")
			if !strings.HasPrefix(path, "/app-manifests/") {
				verify(t, &key.PublicKey, r.Header.Get("Authorization"))
			}
			switch path {
			case "/app-manifests/code/conversions":
				if r.Method != "POST" || r.Header.Get("Authorization") != "" {
					t.Error("bad conversion")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"id": 12, "slug": "firstline", "name": "Firstline", "owner": map[string]string{"login": "team"}, "pem": raw, "client_secret": "secret-marker", "webhook_secret": "secret-marker"})
			case "/app/installations/45", "/repos/team/app/installation":
				fmt.Fprint(w, `{"id":45,"app_id":12,"account":{"login":"team"},"permissions":{"actions":"write","contents":"read"}}`)
			case "/app/installations/99":
				fmt.Fprint(w, `{"id":99,"app_id":13,"account":{"login":"team"}}`)
			case "/repos/team/limited/installation":
				w.WriteHeader(429)
			case "/repos/team/revoked/installation":
				w.WriteHeader(401)
			case "/repos/team/noactions/installation":
				fmt.Fprint(w, `{"id":45,"app_id":12,"permissions":{"actions":"read"}}`)
			case "/app/installations/45/access_tokens":
				var body struct {
					Repositories []string
					Permissions  map[string]string
				}
				if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Repositories) != 1 || body.Repositories[0] != "app" || len(body.Permissions) != 1 || body.Permissions["contents"] != "read" && body.Permissions["actions"] != "write" {
					t.Error("token scope")
				}
				minted.Add(1)
				fmt.Fprintf(w, `{"token":"token-marker","expires_at":%q}`, time.Now().Add(time.Hour).Format(time.RFC3339))
			default:
				http.Error(w, "secret-marker", 404)
			}
		}))
		defer srv.Close()
		ctx := t.Context()
		if _, err := Convert(ctx, box, srv.URL, "expired"); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Fatal(err)
		}
		a, err := Convert(ctx, box, srv.URL, "code")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = Install(ctx, box, a, 99); err == nil {
			t.Fatal("accepted another app")
		}
		i, err := Install(ctx, box, a, 45)
		if err != nil {
			t.Fatal(err)
		}
		a.Installation = i.ID
		if err = db.PutGitHubApp(ctx, box, a); err != nil {
			t.Fatal(err)
		}
		stored, err := db.GitHubApp(ctx)
		if err != nil {
			t.Fatal(err)
		}
		shown, _ := json.Marshal(stored)
		if strings.Contains(string(shown), "marker") || strings.Contains(string(shown), stored.KeyEnc) || strings.Contains(stored.KeyEnc, "PRIVATE KEY") {
			t.Fatal("leaked a credential")
		}
		for range 2 {
			var replica Cache
			for _, permission := range []string{"contents", "contents", "actions", "actions"} {
				got, err := replica.Token(ctx, db, box, srv.URL+"/team/app.git", permission, "")
				if err != nil || got != "token-marker" {
					t.Fatal("mint", err)
				}
			}
		}
		if minted.Load() != 4 {
			t.Fatal("wrong cache scope", minted.Load())
		}
		var c Cache
		c.tokens = map[scope]token{{stored.Revision, "/team/app", "contents"}: {Token: "old", Expires: time.Now().Add(5 * time.Minute)}}
		if got, err := c.Token(ctx, db, box, srv.URL+"/team/app", "contents", ""); err != nil || got != "token-marker" || minted.Load() != 5 {
			t.Fatal("used a token close to expiry", err)
		}
		if _, err := c.Token(ctx, db, box, "https://other.example.invalid/team/app", "contents", ""); err == nil {
			t.Fatal("used token on wrong host")
		}
		for repo, want := range map[string]string{"absent": "Repository access", "limited": "rate limit", "revoked": "rejected", "noactions": "actions: write"} {
			_, err := c.Token(ctx, db, box, srv.URL+"/team/"+repo, "actions", "")
			if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "marker") {
				t.Fatal(repo, err)
			}
		}
	})
}
