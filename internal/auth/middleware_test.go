package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// The acknowledge and unsubscribe pages send no referrer, so browsers post
// their buttons with "Origin: null". Their links work signed in or not.
func TestSignedLinksIgnoreTheSession(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		c := f.login(t, f.seed(t, "a", domain.RoleResponder, true))
		for _, path := range []string{"/ack/token", "/subscribe/token"} {
			r := httptest.NewRequest("POST", path, nil)
			r.AddCookie(c)
			r.Header.Set("Origin", "null")
			if _, w := f.request(r); w.Code != 204 {
				t.Errorf("%s got %d", path, w.Code)
			}
		}
	})
}

// Shared caches may keep public pages, so a session token must never be in one.
func TestPublicPagesNeverCarryTheSession(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		c := f.login(t, f.seed(t, "a", domain.RoleAdmin, true))
		f.clk.Advance(6 * time.Minute)
		for _, path := range []string{"/", "/status.json", "/feed.rss", "/app/"} {
			r := httptest.NewRequest("GET", path, nil)
			r.AddCookie(c)
			if _, w := f.request(r); w.Header().Get("Set-Cookie") != "" {
				t.Errorf("%s set the session cookie", path)
			}
		}
	})
}

// A failed lookup isn't a missing session: 401 sends every open console to the
// sign-in page.
func TestUnreadableSessionIsNotSignedOut(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		c := f.login(t, f.seed(t, "a", domain.RoleAdmin, true))
		get := func(ctx context.Context) *httptest.ResponseRecorder {
			r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/me", nil)
			r.AddCookie(c)
			_, w := f.request(r)
			return w
		}
		gone, cancel := context.WithCancel(f.ctx)
		cancel()
		get(gone)
		if f.logs.Len() != 0 {
			t.Error("a closed tab was logged as a fault:", f.logs)
		}
		must(t, f.store.Close())
		if w := get(f.ctx); w.Code != 503 {
			t.Errorf("got %d", w.Code)
		}
		if !strings.Contains(f.logs.String(), "database is closed") {
			t.Error("the log doesn't say why:", f.logs)
		}
	})
}

func TestProxyPasswordKeepsTheSession(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		u := f.seed(t, "a", domain.RoleAdmin, true)
		r := httptest.NewRequest("GET", "/api/v1/me", nil)
		r.AddCookie(f.login(t, u))
		r.SetBasicAuth("proxy", "password")
		if p, _ := f.request(r); p == nil || p.User.ID != u.ID {
			t.Fatal("a proxy's own password signed the person out")
		}
	})
}

func TestWrongOriginSaysWhatToDo(t *testing.T) {
	each(t, func(t *testing.T, f *fixture) {
		r := httptest.NewRequest("POST", "/api/v1/auth/login", nil)
		r.Header.Set("Origin", "https://other.example.org")
		_, w := f.request(r)
		if w.Code != http.StatusForbidden || w.Header().Get("Content-Type") != "application/problem+json" ||
			!strings.Contains(w.Body.String(), "FIRSTLINE_PUBLIC_URL") || !strings.Contains(w.Body.String(), f.cfg.PublicURL.String()) {
			t.Fatal(w.Code, w.Body)
		}
	})
}
