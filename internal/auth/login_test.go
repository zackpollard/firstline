package auth

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func TestPasswordFormatAndBound(t *testing.T) {
	for _, n := range []int{11, 12, 256, 257} {
		pw := strings.Repeat("é", n)
		hash, err := hashPassword(t.Context(), pw)
		if n < 12 || n > 256 {
			invalid(t, err, "password")
			continue
		}
		must(t, err)
		if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$") {
			t.Fatal("unexpected password parameters")
		}
		ok, err := checkPassword(t.Context(), hash, pw)
		must(t, err)
		if !ok {
			t.Fatal("password did not round trip")
		}
	}
	if cap(hashSlots) > 4 {
		t.Fatal("too many simultaneous hashes")
	}
	for range cap(hashSlots) {
		hashSlots <- struct{}{}
	}
	defer func() {
		for range cap(hashSlots) {
			<-hashSlots
		}
	}()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, hash := range []string{"", "malformed"} {
		_, err := checkPassword(ctx, hash, password)
		wantError(t, err, context.Canceled)
	}
}

func TestLoginLimits(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		v := f.seed(t, "b", domain.RoleViewer, true)
		reject := func(email, pw, addr string, throttled bool) {
			t.Helper()
			user, c, err := f.Login(f.ctx, email, pw, "", addr)
			invalid(t, err, "password")
			if (err.Error() == badLogin().Error()) == throttled || user != nil || c != nil {
				t.Fatalf("throttled %t, got %v", throttled, err)
			}
		}
		reject("unknown@example.org", password, "192.0.2.2", false)
		reject(u.Email, "wrong", "192.0.2.1:3", false)
		reject(strings.ToUpper(u.Email), password, "192.0.2.1", true)
		reject(v.Email, password, "192.0.2.1:7", true)
		f.clk.Advance(250 * time.Millisecond)
		reject(u.Email, "wrong", "192.0.2.1", false)
		f.clk.Advance(250 * time.Millisecond)
		reject(u.Email, password, "192.0.2.1", true)
		f.clk.Advance(250 * time.Millisecond)
		f.login(t, u)
		f.login(t, u)
		u.Disabled = true
		must(t, f.store.PutUser(f.ctx, &u))
		reject(u.Email, password, "192.0.2.1", false)
		if len(f.audit(t)) != 2 {
			t.Fatal("failed login opened a session")
		}
	})
}

func TestSessionLifetime(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		f.cfg.PublicURL.Scheme = "https"
		u := f.seed(t, "a", domain.RoleAdmin, true)
		c := f.login(t, u)
		raw, err := base64.RawURLEncoding.DecodeString(c.Value)
		must(t, err)
		if len(raw) != 32 || c.Name != "__Host-firstline_session" || !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteLaxMode || c.MaxAge != 30*86400 {
			t.Fatal("bad session cookie")
		}
		f.Service = New(f.deps)
		start := f.clk.Now()
		for _, tc := range []struct {
			at, seen, expires time.Duration
			renew             bool
		}{
			{4 * time.Minute, 0, 30 * 24 * time.Hour, false},
			{5 * time.Minute, 5 * time.Minute, 30*24*time.Hour + 5*time.Minute, true},
			{29 * 24 * time.Hour, 29 * 24 * time.Hour, 59 * 24 * time.Hour, true},
			{58 * 24 * time.Hour, 58 * 24 * time.Hour, 88 * 24 * time.Hour, true},
			{87 * 24 * time.Hour, 87 * 24 * time.Hour, 90 * 24 * time.Hour, true},
		} {
			f.clk.Set(start.Add(tc.at))
			r := httptest.NewRequest("GET", "/api/v1/me", nil)
			r.AddCookie(c)
			p, w := f.request(r)
			if p == nil || p.User.ID != u.ID || p.Actor() != domain.UserActor(u.ID) || p.SessionID == "" || p.Token != nil {
				t.Fatal("missing session", tc)
			}
			cookies := w.Result().Cookies()
			if tc.renew != (len(cookies) == 1) || tc.renew && (!cookies[0].Expires.Equal(start.Add(tc.expires)) || cookies[0].Value != c.Value) {
				t.Fatal("bad refresh", tc)
			}
			v, err := f.store.SessionByHash(f.ctx, id.Hash(c.Value))
			must(t, err)
			if v.ID != p.SessionID || v.UserAgent != "Browser" || !v.LastSeenAt.Equal(start.Add(tc.seen)) || !v.ExpiresAt.Equal(start.Add(tc.expires)) {
				t.Fatal("wrong stored session", tc)
			}
		}
		f.clk.Set(start.Add(90 * 24 * time.Hour))
		if f.who(c) != nil {
			t.Fatal("hard end ignored")
		}
		f.audit(t, c.Value, id.Hash(c.Value))
	})
}

func TestPruneAndLogout(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		old := f.login(t, u)
		if old.Secure || old.Name != "firstline_session" || !old.HttpOnly || old.SameSite != http.SameSiteLaxMode {
			t.Fatal("bad HTTP cookie")
		}
		f.clk.Advance(24 * time.Hour)
		active := f.login(t, u)
		f.clk.Advance(29 * 24 * time.Hour)
		if f.who(old) != nil {
			t.Fatal("expired session accepted")
		}
		for range 2 {
			must(t, New(f.deps).Prune(f.ctx))
		}
		_, err := f.store.SessionByHash(f.ctx, id.Hash(old.Value))
		wantError(t, err, domain.ErrNotFound)
		p := f.who(active)
		if p == nil {
			t.Fatal("pruned a live session")
		}
		wantError(t, f.EndSession(f.ctx, "another", p.SessionID), domain.ErrNotFound)
		if f.who(active) == nil {
			t.Fatal("ended another user's session")
		}
		clear, err := f.Logout(WithPrincipal(f.ctx, p), p.SessionID)
		must(t, err)
		if clear.Name != active.Name || clear.MaxAge >= 0 || clear.Value != "" || f.who(active) != nil {
			t.Fatal("logout failed")
		}
		other := f.login(t, u)
		must(t, f.EndSession(f.ctx, u.ID, f.who(other).SessionID))
		if f.who(other) != nil {
			t.Fatal("session still active")
		}
	})
}

func TestChangePasswordAndDisable(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		admin := f.seed(t, "admin", domain.RoleAdmin, true)
		by := domain.UserActor(admin.ID)
		u := f.seed(t, "a", domain.RoleViewer, true)
		c, other := f.login(t, u), f.login(t, u)
		ctx := WithPrincipal(f.ctx, f.who(c))
		next := "new long test password"
		invalid(t, f.SetPassword(ctx, u.ID, "wrong", next), "current")
		// Even the right one isn't checked so soon after a wrong one, and the wait gets longer.
		for range 6 {
			if err := f.SetPassword(ctx, u.ID, password, next); err == nil || !strings.Contains(err.Error(), "too many attempts") {
				t.Fatalf("a guess was checked at once: %v", err)
			}
			f.clk.Advance(8 * time.Second)
			invalid(t, f.SetPassword(ctx, u.ID, "wrong", next), "current")
		}
		f.clk.Advance(7 * time.Second)
		if err := f.SetPassword(ctx, u.ID, password, next); err == nil || !strings.Contains(err.Error(), "too many attempts") {
			t.Fatalf("the wait doesn't grow: %v", err)
		}
		f.clk.Advance(time.Second)
		// Nobody else has to wait, and neither does this person in another browser.
		if err := f.SetPassword(WithPrincipal(f.ctx, f.who(other)), u.ID, "wrong", next); err == nil || strings.Contains(err.Error(), "too many attempts") {
			t.Fatalf("somebody else's guesses keep them out: %v", err)
		}
		must(t, f.SetPassword(WithPrincipal(f.ctx, f.who(f.login(t, admin))), admin.ID, password, password))
		if f.who(other) == nil {
			t.Fatal("failed password change revoked sessions")
		}
		must(t, f.SetPassword(ctx, u.ID, password, next))
		f.Service = New(f.deps)
		sessions, err := f.Sessions(ctx, u.ID)
		must(t, err)
		if len(sessions) != 1 || sessions[0].TokenHash != "" || f.who(c) == nil || f.who(other) != nil {
			t.Fatal("password change kept wrong sessions")
		}
		_, _, err = f.Login(f.ctx, u.Email, password, "", "192.0.2.1")
		invalid(t, err, "password")
		f.clk.Advance(time.Second)
		_, newCookie, err := f.Login(f.ctx, u.Email, next, "", "192.0.2.1")
		must(t, err)
		must(t, f.ResetPassword(f.ctx, by, u.ID, password))
		if f.who(c) != nil || f.who(newCookie) != nil {
			t.Fatal("admin reset kept sessions")
		}
		c = f.login(t, u)
		u, err = f.store.User(f.ctx, u.ID)
		must(t, err)
		u.Disabled = true
		disabled, err := f.UpdateUser(f.ctx, by, u)
		must(t, err)
		if f.who(c) != nil {
			t.Fatal("disabled user authenticated")
		}
		disabled.Disabled = false
		_, err = f.UpdateUser(f.ctx, by, *disabled)
		must(t, err)
		if f.who(c) != nil {
			t.Fatal("session revived on enable")
		}
		f.audit(t, next, c.Value)
	})
}

func TestOrigins(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		c := f.login(t, f.seed(t, "a", domain.RoleAdmin, true))
		const me = "/api/v1/me"
		for _, tc := range []struct {
			method, path, origin string
			cookie               bool
			want                 int
		}{
			{"GET", me, "", true, 204}, {"HEAD", me, "", true, 204}, {"OPTIONS", me, "", true, 204},
			{"POST", me, "", true, 403}, {"PATCH", me, "null", true, 403}, {"PUT", me, "http://other.org", true, 403},
			{"DELETE", me, "http://localhost:8080.evil.org", true, 403}, {"DELETE", me, "https://localhost:8080", true, 403},
			{"PATCH", me, "http://localhost:8080", true, 204}, {"PATCH", me, "http://example.com", true, 204},
			{"POST", "/api/v1/auth/login", "", false, 403}, {"POST", "/api/v1/auth/setup", "http://other.org", false, 403},
			{"POST", "/api/v1/auth/login", "http://example.com", false, 204}, {"POST", "/api/v1/auth/setup", "http://localhost:8080", false, 204},
			{"POST", "/ingest/abc", "", false, 204},
		} {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.cookie {
				r.AddCookie(c)
			}
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			_, w := f.request(r)
			if w.Code != tc.want {
				t.Errorf("%+v got %d", tc, w.Code)
			}
		}
	})
}

func TestRejectedWriteDoesNotRenew(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		c := f.login(t, f.seed(t, "user", domain.RoleViewer, true))
		created := f.clk.Now()
		f.clk.Advance(6 * time.Minute)
		r := httptest.NewRequest("PATCH", "/api/v1/me", nil)
		r.AddCookie(c)
		r.Header.Set("Origin", "http://elsewhere.example.org")
		_, w := f.request(r)
		v, err := f.store.SessionByHash(f.ctx, id.Hash(c.Value))
		must(t, err)
		if w.Code != 403 || len(w.Result().Cookies()) != 0 || !v.LastSeenAt.Equal(created) || !v.ExpiresAt.Equal(created.Add(30*24*time.Hour)) {
			t.Fatal("rejected write extended the session")
		}
	})
}

func TestTrustedProxyLoginLimit(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "user", domain.RoleViewer, true)
		f.cfg.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
		login := func(ip, email string) error {
			r := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
			r.RemoteAddr = "10.0.0.3:3000"
			r.Header.Set("X-Forwarded-For", ip+", 10.0.0.2")
			r.Header.Set("Origin", f.cfg.PublicURL.String())
			var err error
			f.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _, err = f.Login(r.Context(), email, password, "", r.RemoteAddr)
			})).ServeHTTP(httptest.NewRecorder(), r)
			return err
		}
		invalid(t, login("192.0.2.1", "unknown@example.org"), "password")
		invalid(t, login("192.0.2.1", u.Email), "password")
		must(t, login("192.0.2.2", u.Email))
	})
}

// Hanging up mid-attempt proves nothing, so it can't wipe the delay earned by
// earlier guesses.
func TestAbortedLoginKeepsTheDelay(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		guess := func(ctx context.Context, pw string) error {
			_, _, err := f.Login(ctx, u.Email, pw, "", "192.0.2.1")
			return err
		}
		for range 3 { // 250 ms, 500 ms, 1 s
			invalid(t, guess(f.ctx, "wrong"), "password")
			f.clk.Advance(time.Second)
		}
		gone, cancel := context.WithCancel(f.ctx)
		cancel()
		wantError(t, guess(gone, "wrong"), context.Canceled)
		invalid(t, guess(f.ctx, "wrong"), "password")
		f.clk.Advance(time.Second)
		if guess(f.ctx, password) == nil {
			t.Fatal("the delay started again from nothing")
		}
	})
}

// One host usually has a whole /64 to pick addresses from.
func TestLoginLimitCoversAnIPv6Network(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		login := func(email, addr string) error {
			_, _, err := f.Login(f.ctx, email, password, "", addr)
			return err
		}
		invalid(t, login("unknown@example.org", "[2001:db8:1:2::1]:50"), "password")
		invalid(t, login(u.Email, "[2001:db8:1:2:ffff::9]:50"), "password")
		must(t, login(u.Email, "[2001:db8:1:3::1]:50"))
	})
}

func TestPeopleAtOneAddressSignInTogether(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		people := []domain.User{f.seed(t, "a", domain.RoleViewer, true), f.seed(t, "b", domain.RoleViewer, true)}
		results := make(chan error)
		for i := range 4 { // each of them double-clicks
			go func() {
				_, _, err := f.Login(f.ctx, people[i%2].Email, password, "", "192.0.2.1")
				results <- err
			}()
		}
		for range 4 {
			if err := <-results; err != nil {
				t.Error("a right password was refused:", err)
			}
		}
	})
}

// Being told a right password is wrong sends people off to reset it.
func TestThrottledLoginSaysToWait(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		for _, email := range []string{u.Email, "unknown@example.org"} {
			_, _, err := f.Login(f.ctx, email, "wrong", "", "192.0.2.1")
			invalid(t, err, "password")
			_, _, err = f.Login(f.ctx, email, password, "", "192.0.2.1")
			invalid(t, err, "password")
			if !strings.Contains(err.Error(), "wait") {
				t.Errorf("%s was told %q", email, err)
			}
			f.clk.Advance(time.Minute)
		}
	})
}

// Postgres refuses bytes that SQLite stores.
func TestLoginTakesAnyText(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		_, _, err := f.Login(f.ctx, "a\x00b@example.org", password, "", "192.0.2.1")
		invalid(t, err, "password")
		f.clk.Advance(time.Second)
		_, c, err := f.Login(f.ctx, u.Email, password, "Caf\xe9/1.0 "+strings.Repeat("x", 100_000), "192.0.2.1")
		must(t, err)
		sessions, err := f.Sessions(f.ctx, u.ID)
		must(t, err)
		if f.who(c) == nil || len(sessions) != 1 || len(sessions[0].UserAgent) > 600 {
			t.Fatal("bad session")
		}
	})
}

func TestLoginFromAnotherAddressStillWorks(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleViewer, true)
		for n := range 5 {
			_, _, err := f.Login(f.ctx, u.Email, "wrong", "", "192.0.2.1")
			if err == nil || err.Error() != badLogin().Error() {
				t.Fatal(err)
			}
			if n < 4 {
				f.clk.Advance(2 * time.Second)
			}
		}
		if delay := f.limit.delay("email:"+id.Hash(u.Email), f.clk.Now()); delay != time.Second {
			t.Fatal(delay)
		}
		_, _, err := f.Login(f.ctx, u.Email, password, "", "192.0.2.2")
		must(t, err)
		_, _, err = f.Login(f.ctx, u.Email, password, "", "192.0.2.1")
		invalid(t, err, "password")
	})
}
