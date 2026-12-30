package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(values map[string]string) Lookup {
	return func(name string) (string, bool) { v, ok := values[name]; return v, ok }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabaseURL != "sqlite:///data/firstline.db" || c.Listen != ":8080" || c.Secure() || c.OIDC.Enabled() || c.OIDC.TrustEmail || c.SMTP.Enabled() {
		t.Fatalf("%+v", c)
	}
}

func TestFilesAndProxies(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte(strings.Repeat("k", 40)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(env(map[string]string{
		"FIRSTLINE_OIDC_TRUST_EMAIL": "true", "FIRSTLINE_SECRET_KEY_FILE": path, "FIRSTLINE_PUBLIC_URL": "https://fl.example.com/",
		"FIRSTLINE_TRUSTED_PROXIES": "10.0.0.0/8, 192.0.2.1", "FIRSTLINE_DATABASE_URL": "postgres://db/firstline",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !c.OIDC.TrustEmail || c.SecretKey != strings.Repeat("k", 40) || !c.Secure() || len(c.TrustedProxies) != 2 || c.TrustedProxies[1].Bits() != 32 {
		t.Fatalf("%+v", c)
	}
}

// It's in every feed, page and email, so nothing but the address may be in it.
func TestPublicURLIsOnlyAnAddress(t *testing.T) {
	for _, bad := range []string{"https://user:secret@fl.example.com", "https://fl.example.com?token=secret", "https://fl.example.com#secret", "https://fl.example.com/app", "https://:443"} {
		if _, err := Load(env(map[string]string{"FIRSTLINE_PUBLIC_URL": bad})); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("%s: %v", bad, err)
		}
	}
	for _, good := range []string{"https://fl.example.com", "http://127.0.0.1:8080/", "https://[2001:db8::1]:8443"} {
		if _, err := Load(env(map[string]string{"FIRSTLINE_PUBLIC_URL": good})); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
}

// Whoever compares it with what a browser says, such as passkeys, needs it the way browsers write it.
func TestPublicURLIsInPunycode(t *testing.T) {
	for address, ok := range map[string]bool{"https://bücher.example": false, "https://b%C3%BCcher.example": false, "https://xn--bcher-kva.example": true} {
		if _, err := Load(env(map[string]string{"FIRSTLINE_PUBLIC_URL": address})); (err == nil) != ok {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestEveryProblemIsReportedAtOnce(t *testing.T) {
	_, err := Load(env(map[string]string{
		"FIRSTLINE_PUBLIC_URL": "fl.example.com", "FIRSTLINE_DATABASE_URL": "postgres://db/x", "FIRSTLINE_OIDC_ISSUER": "https://sso",
		"FIRSTLINE_LOG_FORMAT": "xml", "FIRSTLINE_SMTP_HOST": "mail", "FIRSTLINE_SETUP_TOKEN_FILE": "/does/not/exist",
		"FIRSTLINE_STATUS_HOST": "https://status.example.com",
	}))
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"PUBLIC_URL", "SECRET_KEY", "OIDC_CLIENT_ID", "LOG_FORMAT", "SMTP_FROM", "SETUP_TOKEN_FILE", "STATUS_HOST"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%s isn't mentioned in %v", want, err)
		}
	}
}

func TestPublishedStatusURL(t *testing.T) {
	for _, raw := range []string{"relative", "/page", "https:///page", "mailto:x@example.org", "ftp://copy.org", "https://example.org:99999", "https://user@copy.org", "http://example.org#x", "http://example.org?a=1", "http://:8080", "http://bad host"} {
		if _, err := Load(env(map[string]string{"FIRSTLINE_STATUS_URL": raw})); err == nil || !strings.Contains(err.Error(), "FIRSTLINE_STATUS_URL") {
			t.Errorf("%q: %v", raw, err)
		}
	}
	for _, tc := range []struct{ host, copyURL, live, page string }{
		{"", "", "https://console.org", "https://console.org"},
		{"live.org", "", "https://live.org", "https://live.org"},
		{"live.org", "https://copy.org/site", "https://live.org", "https://copy.org/site/"},
		{"live.org", "https://live.org/site//", "https://live.org", "https://live.org/site/"},
		{"", "http://localhost:8081/status", "https://console.org", "http://localhost:8081/status/"},
	} {
		cfg, err := Load(env(map[string]string{"FIRSTLINE_PUBLIC_URL": "https://console.org", "FIRSTLINE_STATUS_HOST": tc.host, "FIRSTLINE_STATUS_URL": tc.copyURL}))
		if err != nil || cfg.LiveStatusURL().String() != tc.live || cfg.StatusPageURL().String() != tc.page {
			t.Fatal(tc, cfg, err)
		}
	}
}

// Confirmation and unsubscribe links go to the live page, and a copy can't answer them.
func TestPublishedCopyNeedsItsOwnAddress(t *testing.T) {
	for _, tc := range []struct{ host, copyURL string }{
		{"", "https://console.org"}, {"", "https://Console.org/"}, {"live.org", "https://live.org/"}, {"live.org", "http://live.org"},
	} {
		_, err := Load(env(map[string]string{"FIRSTLINE_PUBLIC_URL": "https://console.org", "FIRSTLINE_STATUS_HOST": tc.host, "FIRSTLINE_STATUS_URL": tc.copyURL}))
		if err == nil || !strings.Contains(err.Error(), "FIRSTLINE_STATUS_URL") {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}
