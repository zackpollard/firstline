package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
)

const (
	accountError = "/app/login?error=account"
	stateError   = "/app/login?error=state"
	linkError    = "/app/login?error=link"
)

func TestOIDCValidation(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		if p.discoveries.Load() != 0 {
			t.Fatal("discovered at startup")
		}
		p.down.Store(true)
		if got := p.get("start").Header().Get("Location"); got != "/app/login?error=provider" {
			t.Fatal(got)
		}
		p.down.Store(false)
		for _, tc := range []struct {
			key   string
			value any
		}{
			{"nonce", "wrong"}, {"aud", "other"}, {"iss", "https://other.org"}, {"exp", f.clk.Now().Add(-time.Second).Unix()}, {"sub", ""},
		} {
			p.signOn(t, map[string]any{tc.key: tc.value}, "/app/login?error=identity")
		}
		// Sign this token with a different key from the published one.
		other, err := rsa.GenerateKey(rand.Reader, 2048)
		must(t, err)
		original := p.key
		p.key = other
		bad := p.startFlow(t, "", nil, nil)
		p.key = original
		p.finish(t, bad, nil, "/app/login?error=identity")
		if p.discoveries.Load() != 2 {
			t.Fatal("failed discovery not retried or success not cached")
		}
		p.signOn(t, map[string]any{"email": ""}, accountError)
		p.signOn(t, map[string]any{"realm": nil}, accountError)
		h := p.startFlow(t, "", nil, nil)
		wrong := h
		wrong.callback += "bad"
		p.finish(t, wrong, nil, stateError)
		copyCookie := *h.cookie
		copyCookie.Value += "bad"
		p.finish(t, handshake{h.callback, &copyCookie}, nil, stateError)
		f.clk.Advance(10 * time.Minute)
		p.finish(t, h, nil, stateError)
		count, err := f.store.CountUsers(f.ctx)
		must(t, err)
		if count != 0 || len(f.audit(t)) != 0 {
			t.Fatal("invalid identity persisted")
		}
		next := "/app/incidents/7?tab=timeline#entry"
		h = p.startFlow(t, "next="+url.QueryEscape(next), nil, nil)
		f.Service = New(f.deps)
		c := p.finish(t, h, nil, next)
		if c == nil || f.who(c) == nil {
			t.Fatal("no session after callback on another replica")
		}
		f.Service = New(f.deps)
		p.finish(t, h, nil, stateError+"&next="+url.QueryEscape(next))
		if len(f.audit(t, h.cookie.Value, c.Value)) != 2 {
			t.Fatal("replay changed account")
		}
		f.clk.Advance(10 * time.Minute)
		must(t, f.Prune(f.ctx))
		p.finish(t, h, nil, stateError+"&next="+url.QueryEscape(next))
	})
}

func TestOIDCProvisionAndRefresh(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		f.seed(t, "owner", domain.RoleAdmin, true)
		h := p.startFlow(t, "next="+url.QueryEscape("//bad.example.org"), nil, nil)
		c := p.finish(t, h, nil, "/app/")
		first := f.who(c)
		u, err := f.store.UserByOIDCSubject(f.ctx, p.url+"#subject")
		must(t, err)
		if first.User.ID != u.ID || u.Role != domain.RoleResponder || u.Email != "a@example.org" || u.HasPassword || !u.SSOLinked {
			t.Fatal("bad provision")
		}
		f.Service = New(f.deps)
		claims := map[string]any{"email": "other@example.org", "realm": map[string]any{"groups": []string{"firstline-viewer", "unknown", "firstline-admin"}}}
		c = p.signOn(t, claims, "/app/")
		if got := f.who(c).User; got.ID != u.ID || got.Email != u.Email || got.Role != domain.RoleAdmin {
			t.Fatal("subject match or role refresh failed")
		}
		claims["realm"] = nil
		p.signOn(t, claims, accountError)
		f.cfg.OIDC.DefaultRole = "viewer"
		c = p.signOn(t, claims, "/app/")
		if got := f.who(c).User; got.Role != domain.RoleViewer {
			t.Fatal("missing default role")
		}
		u.Disabled = true
		must(t, f.store.PutUser(f.ctx, &u))
		p.signOn(t, nil, accountError)
		if f.who(c) != nil {
			t.Fatal("disabled session accepted")
		}
		entries := f.audit(t, c.Value)
		if len(entries) != 6 || entries[1].Action != "user.oidc.role" || entries[1].Actor.Kind != domain.ActorProvider {
			t.Fatal(entries)
		}
	})
}

// Many providers never say an address is verified. The role claim is what lets
// someone in; verification only matters for taking over an existing account.
func TestOIDCCreatesAccountWithUnverifiedEmail(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u := f.who(p.signOn(t, map[string]any{"email_verified": false}, "/app/")).User
		if !u.SSOLinked || !u.RoleFromSSO || u.HasPassword {
			t.Fatalf("%+v", u)
		}
	})
}

func TestOIDCAutomaticLink(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u := f.seed(t, "a", domain.RoleViewer, false)
		p.signOn(t, map[string]any{"email_verified": false}, accountError)
		p.signOn(t, map[string]any{"email_verified": "true"}, accountError)
		u.Disabled = true
		must(t, f.store.PutUser(f.ctx, &u))
		p.signOn(t, nil, accountError)
		u.Disabled = false
		must(t, f.store.PutUser(f.ctx, &u))
		c := p.signOn(t, map[string]any{"email": "A@example.org"}, "/app/")
		got := f.who(c).User
		if got.ID != u.ID || !got.SSOLinked || got.Role != domain.RoleViewer {
			t.Fatal("wrong automatic link")
		}
		p.signOn(t, map[string]any{"sub": "second"}, accountError)
		f.Service = New(f.deps)
		c = p.signOn(t, map[string]any{"realm": nil, "email_verified": false}, "/app/")
		if f.who(c).User.Role != domain.RoleViewer {
			t.Fatal("claim replaced assigned role")
		}
		if len(f.audit(t)) != 3 {
			t.Fatal("unexpected account changes")
		}
	})
}

func TestOIDCExplicitLink(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u := f.seed(t, "a", domain.RoleViewer, true)
		admin := f.seed(t, "owner", domain.RoleAdmin, true)
		p.signOn(t, nil, accountError)
		if got := p.get("start?link=1").Header().Get("Location"); got != linkError {
			t.Fatal(got)
		}
		c := f.login(t, u)
		other := f.login(t, admin)
		for _, session := range []bool{false, true} {
			h := p.startFlow(t, "link=1", c, nil)
			if session {
				p.finish(t, h, other, linkError)
			} else {
				p.finish(t, h, nil, linkError)
			}
		}
		h := p.startFlow(t, "link=1", c, map[string]any{"email": admin.Email})
		p.finish(t, h, c, "/app/")
		if !f.who(c).User.SSOLinked || f.who(other).User.SSOLinked {
			t.Fatal("linked by email instead of session")
		}
		h = p.startFlow(t, "link=1", other, nil)
		p.finish(t, h, other, accountError)
		h = p.startFlow(t, "link=1", c, map[string]any{"sub": "replacement"})
		p.finish(t, h, c, accountError)
		sso := p.signOn(t, nil, "/app/")
		if got := f.who(sso).User; got.ID != u.ID || got.Role != domain.RoleViewer {
			t.Fatal("manual link changed permissions")
		}
		_, err := f.UnlinkSSO(f.ctx, domain.UserActor(u.ID), u.ID)
		wantError(t, err, domain.ErrForbidden)
		got, err := f.UnlinkSSO(f.ctx, domain.UserActor(admin.ID), u.ID)
		must(t, err)
		if got.SSOLinked || !got.HasPassword || f.who(sso) != nil {
			t.Fatal("link survived removal")
		}
		p.signOn(t, nil, accountError)
		f.login(t, u)
	})
}

func TestNextPath(t *testing.T) {
	for _, bad := range []string{"", "relative", "//bad.org", "https://bad.org", "/\\bad.org", "/%5cbad.org", "/%2fbad.org", "/%0dbad", strings.Repeat("/", 2000)} {
		if got := nextPath(bad); got != "/app/" {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestOIDCLinkProvenanceAndPassword(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		admin := f.seed(t, "owner", domain.RoleAdmin, true)
		c := p.signOn(t, nil, "/app/")
		who := f.who(c)
		wantError(t, f.SetPassword(f.ctx, who.User.ID, "", password), domain.ErrForbidden)
		must(t, f.SetPassword(WithPrincipal(f.ctx, who), who.User.ID, "", password))
		_, err := f.UnlinkSSO(f.ctx, domain.UserActor(admin.ID), who.User.ID)
		must(t, err)
		c = f.login(t, *who.User)
		p.finish(t, p.startFlow(t, "link=1", c, nil), c, "/app/")
		f.Service = New(f.deps)
		c = p.signOn(t, map[string]any{"realm": map[string]any{"groups": "firstline-admin"}}, "/app/")
		if got := f.who(c).User; got.ID != who.User.ID || got.Role != domain.RoleResponder || !got.HasPassword {
			t.Fatal("manual relink still inherited the role")
		}
	})
}

func TestOIDCLastAdmin(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		c := p.signOn(t, map[string]any{"realm": map[string]any{"groups": "firstline-admin"}}, "/app/")
		p.signOn(t, nil, accountError)
		if got := f.who(c).User; got.Role != domain.RoleAdmin {
			t.Fatal("claim demoted last admin")
		}
	})
}

// Linking is a GET, so another site can send someone to it. If their browser
// has been signed in to the attacker's provider account, that account would
// become a way in to theirs.
func TestOnlyTheConsoleStartsLinking(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		newIssuer(t, f)
		c := f.login(t, f.seed(t, "a", domain.RoleAdmin, true))
		for _, tc := range []struct {
			site, referer string
			ok            bool
		}{
			{"", "", false}, {"cross-site", "", false}, {"same-site", "", false}, {"none", "", false},
			{"cross-site", "https://localhost:8080/app/", false}, {"", "https://evil.example.org/", false},
			{"same-origin", "", true}, {"", "https://localhost:8080/app/profile", true},
		} {
			r := httptest.NewRequest("GET", oidcPath+"start?link=1", nil)
			r.AddCookie(c)
			if tc.site != "" {
				r.Header.Set("Sec-Fetch-Site", tc.site)
			}
			if tc.referer != "" {
				r.Header.Set("Referer", tc.referer)
			}
			w := httptest.NewRecorder()
			f.Middleware(f.OIDCHandler()).ServeHTTP(w, r)
			if got := w.Header().Get("Location"); (got != linkError) != tc.ok {
				t.Errorf("%+v went to %s", tc, got)
			}
		}
	})
}

func TestRoleClaimNames(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims map[string]any
	}{
		{"groups", map[string]any{"groups": []any{"admins"}}},
		{"realm_access.roles", map[string]any{"realm_access": map[string]any{"roles": []any{"admins"}}}},
		{"https://example.org/roles", map[string]any{"https://example.org/roles": []any{"admins"}}}, // Auth0 allows no other kind
	} {
		if got := claimRole(config.OIDC{RoleClaim: tc.name, AdminRole: "admins"}, tc.claims); got != domain.RoleAdmin {
			t.Errorf("%s gave %q", tc.name, got)
		}
	}
}

// Providers may leave email and groups out of the ID token when there's an
// access token to fetch them with (OpenID Connect Core 5.4).
func TestOIDCReadsUserInfo(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		thin := map[string]any{"email": nil, "email_verified": nil, "name": nil, "realm": nil}
		p.userinfo = map[string]any{"sub": "subject", "email": "a@example.org", "email_verified": true, "name": "Example",
			"realm": map[string]any{"groups": []string{"firstline-responder"}}}
		u := f.who(p.signOn(t, thin, "/app/")).User
		if u.Email != "a@example.org" || u.Name != "Example" || u.Role != domain.RoleResponder {
			t.Fatalf("%+v", u)
		}
		p.userinfo["sub"] = "someone else"
		p.signOn(t, thin, "/app/login?error=identity")

		// An address and whether it's verified come from the same place.
		f.seed(t, "victim", domain.RoleAdmin, false)
		p.userinfo["sub"] = "attacker"
		p.signOn(t, map[string]any{"sub": "attacker", "email": "victim@example.org", "email_verified": nil, "realm": nil}, accountError)
		p.userinfo["email"], p.userinfo["email_verified"] = "victim@example.org", false
		p.signOn(t, map[string]any{"sub": "attacker", "email": nil, "email_verified": true, "realm": nil}, accountError)

		// The token may hold part of the object the role is in.
		p.userinfo["sub"] = "subject"
		u = f.who(p.signOn(t, map[string]any{"realm": map[string]any{"id": 7}}, "/app/")).User
		if u.Role != domain.RoleResponder {
			t.Fatalf("%+v", u)
		}

		delete(p.userinfo, "sub")
		p.userinfo["error"] = "about a person"
		f.logs.Reset()
		p.signOn(t, thin, "/app/login?error=identity")
		if f.logs.Len() == 0 || strings.Contains(f.logs.String(), "about a person") {
			t.Fatal("the log quotes the provider's answer:", f.logs)
		}
	})
}

func TestTrustEmailLinksConfiguredUser(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u := f.seed(t, "a", domain.RoleResponder, false)
		u.Managed = true
		must(t, f.store.PutUser(f.ctx, &u))
		claims := map[string]any{"email_verified": nil, "realm": nil}
		p.signOn(t, claims, accountError)
		f.cfg.OIDC.TrustEmail = true
		got := f.who(p.signOn(t, claims, "/app/")).User
		if got.ID != u.ID || !got.Managed || !got.SSOLinked || got.Role != u.Role {
			t.Fatal(got)
		}
		claims["sub"] = "another"
		p.signOn(t, claims, accountError)
		f.seed(t, "b", domain.RoleViewer, true)
		claims["email"] = "b@example.org"
		p.signOn(t, claims, accountError)
	})
}

func TestManagedAccountCannotLinkManually(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		p := newIssuer(t, f)
		u := f.seed(t, "a", domain.RoleViewer, true)
		u.Managed = true
		must(t, f.store.PutUser(f.ctx, &u))
		c := f.login(t, u)
		h := p.startFlow(t, "link=1", c, nil)
		p.finish(t, h, c, accountError)
		if f.who(c).User.SSOLinked {
			t.Fatal("linked a managed account from its profile")
		}
	})
}
