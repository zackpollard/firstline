package app

import (
	"fmt"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/config"
)

func settings(t *testing.T, more map[string]string) *config.Config {
	t.Helper()
	env := map[string]string{"FIRSTLINE_DATA_DIR": t.TempDir(), "FIRSTLINE_SECRET_KEY": strings.Repeat("k", 40)}
	for k, v := range more {
		env[k] = v
	}
	cfg, err := config.Load(func(name string) (string, bool) { v, ok := env[name]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// Behind a proxy every request comes from the same address. One visitor mustn't use up
// everybody's sign-ups, or get more by changing addresses within their own network.
func TestSignupLimitCountsVisitors(t *testing.T) {
	a, err := New(t.Context(), settings(t, map[string]string{
		"FIRSTLINE_TRUSTED_PROXIES": "192.0.2.0/24", "FIRSTLINE_SMTP_HOST": "mail.invalid", "FIRSTLINE_SMTP_FROM": "status@example.com",
	}), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.store.PutSetting(t.Context(), "statusPage", map[string]bool{"subscriptions": true}, false); err != nil {
		t.Fatal(err)
	}
	signups := func(from, name string) int {
		t.Helper()
		for i := range 25 {
			r := httptest.NewRequest("POST", "/subscribe", strings.NewReader(url.Values{"email": {fmt.Sprintf("%s%d@example.com", name, i)}}.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("X-Forwarded-For", fmt.Sprintf(from, i+1))
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
		}
		subs, err := a.store.Subscriptions(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, s := range subs {
			if strings.HasPrefix(s.Target, name) {
				n++
			}
		}
		return n
	}
	if n := signups("2001:db8::%d", "one"); n != 20 {
		t.Errorf("one visitor signed up %d addresses, want 20", n)
	}
	if n := signups("198.51.100.%d", "many"); n != 25 {
		t.Errorf("%d of 25 visitors could sign up", n)
	}
}
