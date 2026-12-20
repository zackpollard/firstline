package auth

import (
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func TestAPITokens(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleAdmin, true)
		by := domain.UserActor(u.ID)
		cookie := f.login(t, u)
		now := f.clk.Now()
		expires := now.Add(2 * time.Minute)
		_, _, err := f.CreateToken(f.ctx, by, "test", "bad", nil)
		invalid(t, err, "scope")
		_, _, err = f.CreateToken(f.ctx, by, "test", domain.ScopeAdmin, &now)
		invalid(t, err, "expiresAt")
		token, secret, err := f.CreateToken(f.ctx, by, "test", domain.ScopeAdmin, &expires)
		must(t, err)
		if !strings.HasPrefix(secret, "flt_") || token.TokenHash != "" || token.Hint != id.Hint(secret) || *token.CreatedBy != u.ID {
			t.Fatal("bad token metadata")
		}
		send := func(secret string) *Principal {
			t.Helper()
			r := httptest.NewRequest("POST", "/api/v1/users", nil)
			r.AddCookie(cookie)
			r.Header.Set("Authorization", "Bearer "+secret)
			p, w := f.request(r)
			if w.Code != 204 {
				t.Fatalf("middleware rejected bearer %d", w.Code)
			}
			return p
		}
		if send("wrong") != nil || send("flt_wrong") != nil {
			t.Fatal("invalid bearer fell back to cookie")
		}
		p := send(secret)
		if p == nil || p.User != nil || p.SessionID != "" || p.Actor().Kind != domain.ActorToken || p.Actor().ID != token.ID || !p.Can(domain.RoleAdmin) {
			t.Fatal("token became a person")
		}
		ctx := WithPrincipal(f.ctx, p)
		_, err = f.CreateUser(ctx, p.Actor(), u, password)
		wantError(t, err, domain.ErrForbidden)
		_, err = f.UpdateUser(ctx, by, u)
		wantError(t, err, domain.ErrForbidden)
		wantError(t, f.DeleteUser(ctx, p.Actor(), u.ID), domain.ErrForbidden)
		wantError(t, f.SetPassword(ctx, u.ID, password, password), domain.ErrForbidden)
		wantError(t, f.ResetPassword(ctx, p.Actor(), u.ID, password), domain.ErrForbidden)
		_, err = f.Sessions(ctx, u.ID)
		wantError(t, err, domain.ErrForbidden)
		wantError(t, f.EndSession(ctx, u.ID, f.who(cookie).SessionID), domain.ErrForbidden)
		_, err = f.Logout(ctx, "")
		wantError(t, err, domain.ErrForbidden)
		_, err = f.Tokens(ctx)
		wantError(t, err, domain.ErrForbidden)
		_, _, err = f.CreateToken(ctx, p.Actor(), "test", domain.ScopeAdmin, nil)
		wantError(t, err, domain.ErrForbidden)
		wantError(t, f.RevokeToken(ctx, p.Actor(), token.ID), domain.ErrForbidden)
		for _, seconds := range []int{0, 59, 60, 119, 120} {
			f.clk.Set(now.Add(time.Duration(seconds) * time.Second))
			if (send(secret) != nil) != (seconds < 120) {
				t.Fatal("expiry", seconds)
			}
			tokens, err := f.Tokens(f.ctx)
			must(t, err)
			want := now
			if seconds >= 60 {
				want = now.Add(time.Minute)
			}
			if len(tokens) != 1 || tokens[0].TokenHash != "" || !tokens[0].LastUsedAt.Equal(want) {
				t.Fatal("usage time", seconds)
			}
		}
		stored, err := f.store.APITokenByHash(f.ctx, id.Hash(secret))
		must(t, err)
		if stored.ID != token.ID {
			t.Fatal("hash lookup")
		}
		must(t, f.RevokeToken(f.ctx, by, token.ID))
		for _, scope := range []domain.TokenScope{domain.ScopeRead, domain.ScopeAgent, domain.ScopeChanges} {
			token, raw, err := f.CreateToken(f.ctx, by, "other", scope, nil)
			must(t, err)
			got := send(raw)
			if got == nil || got.User != nil || got.Can(domain.RoleResponder) || got.Can(domain.RoleViewer) != (scope == domain.ScopeRead) {
				t.Fatal("bad token scope", scope)
			}
			must(t, f.RevokeToken(f.ctx, by, token.ID))
			if send(raw) != nil {
				t.Fatal("revoked token accepted")
			}
		}
		if entries := f.audit(t, secret, id.Hash(secret), cookie.Value); len(entries) != 9 || entries[0].Actor != by {
			t.Fatal(entries)
		}
	})
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	for _, tc := range []struct{ remote, chain, want string }{
		{"192.0.2.4:1234", "192.0.2.1", "192.0.2.4"},
		{"10.0.0.1:1234", "192.0.2.1, 192.0.2.4, 10.0.0.2", "192.0.2.4"},
		{"10.0.0.1", "192.0.2.1, bad", "10.0.0.1"},
		{"[::ffff:10.0.0.1]:4321", "2001:db8::a", "2001:db8::a"},
		{"[2001:db8::b]:4321", "", "2001:db8::b"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.remote
		r.Header.Set("X-Forwarded-For", tc.chain)
		if got := ClientIP(r, trusted); got.String() != tc.want {
			t.Error(tc, got)
		}
	}
}

func TestTokensFollowTheirCreator(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		maker := f.seed(t, "Ada", domain.RoleAdmin, true)
		other := f.seed(t, "Grace", domain.RoleAdmin, true)
		_, secret, err := f.CreateToken(f.ctx, domain.UserActor(maker.ID), "automation", domain.ScopeAgent, nil)
		must(t, err)
		cookie := f.login(t, other)
		for _, tc := range []struct {
			disabled bool
			role     domain.Role
			problem  string
		}{
			{true, domain.RoleAdmin, "disabled"},
			{false, domain.RoleAdmin, ""},
			{false, domain.RoleResponder, "no longer an admin"},
			{false, domain.RoleViewer, "no longer an admin"},
			{false, domain.RoleAdmin, ""},
			{false, "", "deleted"},
		} {
			if tc.role == "" {
				must(t, f.store.DeleteUser(f.ctx, maker.ID))
			} else {
				maker.Disabled, maker.Role = tc.disabled, tc.role
				must(t, f.store.PutUser(f.ctx, &maker))
			}
			f.Service = New(f.deps)
			tokens, err := f.Tokens(f.ctx)
			must(t, err)
			if len(tokens) != 1 || !strings.Contains(tokens[0].Blocked, tc.problem) || (tokens[0].Blocked == "") != (tc.problem == "") {
				t.Fatal(tc, tokens)
			}
			for _, path := range []string{"/mcp", "/api/v1/overview"} {
				r := httptest.NewRequest("GET", path, nil)
				r.AddCookie(cookie)
				r.Header.Set("Authorization", "Bearer "+secret)
				p, w := f.request(r)
				if tc.problem == "" {
					if w.Code != 204 || p == nil || p.Token == nil {
						t.Fatal(tc, w.Code, p)
					}
				} else if w.Code != 401 || p != nil || !strings.Contains(w.Body.String(), tokens[0].Blocked) || strings.Contains(w.Body.String(), secret) {
					t.Fatal(tc, w.Code, w.Body)
				}
			}
			if tc.disabled {
				tokens, err = f.Tokens(f.ctx)
				must(t, err)
				if tokens[0].LastUsedAt != nil {
					t.Fatal("blocked token counted as used")
				}
			}
			f.clk.Advance(time.Minute)
		}
	})
}

// An alert source may send a token it doesn't need. Its alerts matter more than who made it.
func TestABlockedTokenOnlyMattersWhereTokensCount(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		maker := f.seed(t, "Ada", domain.RoleAdmin, true)
		_, secret, err := f.CreateToken(f.ctx, domain.UserActor(maker.ID), "automation", domain.ScopeAdmin, nil)
		must(t, err)
		must(t, f.store.DeleteUser(f.ctx, maker.ID))
		for path, want := range map[string]int{
			"/ingest/source": 204, "/hb/heartbeat": 204, "/ack/page": 204, "/status.json": 204,
			"/api/v1/stream": 401, "/api/v1/changes": 401, "/mcp": 401,
		} {
			r := httptest.NewRequest("POST", path, nil)
			r.Header.Set("Authorization", "Bearer "+secret)
			if p, w := f.request(r); w.Code != want || p != nil {
				t.Errorf("%s: %d, %v", path, w.Code, p)
			}
		}
	})
}
