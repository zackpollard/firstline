package api

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestRuleVersions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		ctx := auth.WithPrincipal(t.Context(), &auth.Principal{User: &domain.User{ID: "ada", Role: domain.RoleAdmin}})
		for _, tc := range []struct{ path, body string }{
			{"/policy/rules", `[{"name":"Ask","effect":"ask"}]`},
			{"/check-rules", `[{"matchName":"Web*"}]`},
		} {
			call := func(method, tag, body string, want int) string {
				t.Helper()
				r := httptest.NewRequestWithContext(ctx, method, "/api/v1"+tc.path, strings.NewReader(body))
				if tag != "" {
					r.Header.Set("If-Match", tag)
				}
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				c.mux.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s %d: %s", tc.path, w.Code, w.Body)
				}
				return w.Header().Get("ETag")
			}
			original := call("GET", "", "", 200)
			saved := call("PUT", original, tc.body, 200)
			if original == "" || saved == "" || original == saved || saved != call("GET", "", "", 200) {
				t.Fatalf("%s versions %q %q", tc.path, original, saved)
			}
			for _, stale := range []string{original, "W/" + original, `"old"`} {
				call("PUT", stale, "[]", 409)
			}
			if saved != call("GET", "", "", 200) {
				t.Fatal("stale save changed rules")
			}
			// A proxy that compresses the list changes its tag: nginx makes it weak, Apache and Caddy add a suffix.
			for _, proxied := range []func(string) string{
				func(tag string) string { return "W/" + tag },
				func(tag string) string { return strings.TrimSuffix(tag, `"`) + `-gzip"` },
				func(string) string { return "*" },
			} {
				saved = call("PUT", proxied(saved), tc.body, 200)
			}
			status := make(chan int, 2)
			for range 2 {
				go func() {
					r := httptest.NewRequestWithContext(ctx, "PUT", "/api/v1"+tc.path, strings.NewReader("[]"))
					r.Header.Set("Content-Type", "application/json")
					r.Header.Set("If-Match", saved)
					w := httptest.NewRecorder()
					c.mux.ServeHTTP(w, r)
					status <- w.Code
				}()
			}
			a, b := <-status, <-status
			if min(a, b) != 200 || max(a, b) != 409 {
				t.Fatalf("%s concurrent saves returned %d, %d", tc.path, a, b)
			}
		}
	})
}
