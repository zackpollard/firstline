package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"net/url"
	"strings"
	"testing"
	"time"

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
		p.finish(t, h, nil, stateError)
		if len(f.audit(t, h.cookie.Value, c.Value)) != 2 {
			t.Fatal("replay changed account")
		}
		f.clk.Advance(10 * time.Minute)
		must(t, f.Prune(f.ctx))
		p.finish(t, h, nil, stateError)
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
