package auth

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/zackpollard/firstline/internal/id"
)

type issuer struct {
	*fixture
	url         string
	down        atomic.Bool
	discoveries atomic.Int32
	codes       sync.Map
	key         *rsa.PrivateKey
	published   rsa.PublicKey
	userinfo    map[string]any
}

type grant struct{ challenge, token string }

func newIssuer(t *testing.T, f *fixture) *issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	must(t, err)
	p := &issuer{fixture: f, key: key, published: key.PublicKey}
	server := httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(server.Close)
	p.url = server.URL
	f.cfg.OIDC.Issuer = p.url
	f.cfg.OIDC.ClientID = "console"
	f.cfg.OIDC.ClientSecret = "secret for test client"
	f.cfg.OIDC.RoleClaim = "realm.groups"
	f.cfg.PublicURL.Scheme = "https"
	f.Service = New(f.deps)
	return p
}

func (p *issuer) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		p.discoveries.Add(1)
		if p.down.Load() {
			w.WriteHeader(503)
			return
		}
		doc := map[string]any{"issuer": p.url, "authorization_endpoint": p.url + "/authorize", "token_endpoint": p.url + "/token",
			"jwks_uri": p.url + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}}
		if p.userinfo != nil {
			doc["userinfo_endpoint"] = p.url + "/userinfo"
		}
		enc.Encode(doc)
	case "/userinfo":
		if r.Header.Get("Authorization") != "Bearer unused" {
			w.WriteHeader(401)
			return
		}
		if p.userinfo["error"] != nil {
			w.WriteHeader(403)
		}
		enc.Encode(p.userinfo)
	case "/keys":
		b64 := base64.RawURLEncoding.EncodeToString
		enc.Encode(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "kid": "key", "use": "sig", "alg": "RS256",
			"n": b64(p.published.N.Bytes()), "e": b64(big.NewInt(int64(p.published.E)).Bytes())}}})
	case "/token":
		client, secret, ok := r.BasicAuth()
		v, found := p.codes.Load(r.FormValue("code"))
		if !ok || client != "console" || secret != url.QueryEscape("secret for test client") || !found || r.Method != "POST" ||
			r.FormValue("grant_type") != "authorization_code" || r.FormValue("redirect_uri") != "https://localhost:8080/api/v1/auth/oidc/callback" ||
			oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != v.(grant).challenge {
			w.WriteHeader(400)
			return
		}
		// Deliberately allow reuse so state replay tests depend on Firstline.
		enc.Encode(map[string]any{"access_token": "unused", "token_type": "Bearer", "id_token": v.(grant).token})
	default:
		http.NotFound(w, r)
	}
}

func (p *issuer) signed(t *testing.T, claims map[string]any) string {
	t.Helper()
	b64 := base64.RawURLEncoding.EncodeToString
	body, err := json.Marshal(claims)
	must(t, err)
	input := b64([]byte(`{"alg":"RS256","kid":"key","typ":"JWT"}`)) + "." + b64(body)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	must(t, err)
	return input + "." + b64(sig)
}

func (p *issuer) get(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", oidcPath+path, nil)
	r.Header.Set("Sec-Fetch-Site", "same-origin") // as from a link in the console
	for _, c := range cookies {
		if c != nil {
			r.AddCookie(c)
		}
	}
	w := httptest.NewRecorder()
	p.Middleware(p.OIDCHandler()).ServeHTTP(w, r)
	return w
}

type handshake struct {
	callback string
	cookie   *http.Cookie
}

func (p *issuer) startFlow(t *testing.T, params string, session *http.Cookie, overrides map[string]any) handshake {
	t.Helper()
	w := p.get("start?"+params, session)
	loc, err := url.Parse(w.Header().Get("Location"))
	must(t, err)
	q := loc.Query()
	cookies := w.Result().Cookies()
	if w.Code != 302 || loc.Scheme+"://"+loc.Host+loc.Path != p.url+"/authorize" || len(cookies) != 1 ||
		q.Get("response_type") != "code" || q.Get("client_id") != "console" || q.Get("state") == "" || q.Get("nonce") == "" ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Get("scope") != "openid profile email" {
		t.Fatalf("unexpected start response %d %s", w.Code, loc.Path)
	}
	c := cookies[0]
	if !c.HttpOnly || !c.Secure || c.MaxAge != 600 || c.SameSite != http.SameSiteLaxMode || strings.Contains(c.Value, q.Get("nonce")) {
		t.Fatal("bad flow cookie")
	}
	claims := map[string]any{"iss": p.url, "sub": "subject", "aud": "console", "nonce": q.Get("nonce"), "exp": p.clk.Now().Add(time.Hour).Unix(),
		"iat": p.clk.Now().Unix(), "auth_time": p.clk.Now().Unix(), "email": "a@example.org", "email_verified": true, "name": "Example", "realm": map[string]any{"groups": "firstline-responder"}}
	for k, v := range overrides {
		claims[k] = v
	}
	code := id.Token("")
	p.codes.Store(code, grant{q.Get("code_challenge"), p.signed(t, claims)})
	return handshake{"callback?code=" + code + "&state=" + q.Get("state"), c}
}

func (p *issuer) finish(t *testing.T, h handshake, session *http.Cookie, want string) *http.Cookie {
	t.Helper()
	w := p.get(h.callback, h.cookie, session)
	if loc := w.Header().Get("Location"); w.Code != 302 || loc != want {
		t.Fatalf("callback got %d %q, want %q", w.Code, loc, want)
	}
	var signedIn *http.Cookie
	cleared := false
	for _, c := range w.Result().Cookies() {
		if c.Name == h.cookie.Name && c.MaxAge < 0 {
			cleared = true
		}
		if c.Name == "__Host-firstline_session" {
			signedIn = c
		}
	}
	if !cleared {
		t.Fatal("state cookie not cleared")
	}
	if strings.HasPrefix(want, "/app/login?error=") && signedIn != nil {
		t.Fatal("session issued on failure")
	}
	return signedIn
}

func (p *issuer) signOn(t *testing.T, claims map[string]any, want string) *http.Cookie {
	t.Helper()
	h := p.startFlow(t, "", nil, claims)
	return p.finish(t, h, nil, want)
}
