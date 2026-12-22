package monitor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct {
		field string
		kind  domain.MonitorKind
		cfg   domain.MonitorConfig
	}{
		{"config.heartbeatGraceSeconds", domain.MonitorHeartbeat, domain.MonitorConfig{HeartbeatGrace: -1}},
		{"config.url", domain.MonitorHTTP, domain.MonitorConfig{URL: "file:///etc/hosts"}},
		{"config.expectStatus", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", ExpectStatus: []string{"500-400"}}},
		{"config.expectStatus", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", ExpectStatus: []string{"abc"}}},
		{"config.certDaysLeft", domain.MonitorHTTP, domain.MonitorConfig{URL: "http://example.org", CertDaysLeft: 5}},
		{"config.headers", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", Headers: map[string]string{"key": "x\ny"}}},
		{"config.address", domain.MonitorTCP, domain.MonitorConfig{Address: "localhost"}},
		{"config.recordType", domain.MonitorDNS, domain.MonitorConfig{Hostname: "internal", RecordType: "NS"}},
		{"config.resolver", domain.MonitorDNS, domain.MonitorConfig{Hostname: "internal", Resolver: "localhost:bad"}},
		{"config.hostname", domain.MonitorDNS, domain.MonitorConfig{}},
		{"config.method", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", Method: "BAD METHOD"}},
		{"config.headers", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", Headers: map[string]string{"key": "{{secret.setup_token}}"}}},
	} {
		m := heartbeat()
		m.Kind, m.Config = tc.kind, tc.cfg
		err := Validate(&m)
		if invalid, ok := errors.AsType[*domain.InvalidError](err); !ok || invalid.Field != tc.field {
			t.Errorf("want %s, got %v", tc.field, err)
		}
	}
}

func TestMonitorSettingsThatDoNotFit(t *testing.T) {
	const day = 86400
	secure := "https://example.org"
	for _, tc := range []struct {
		field    string
		kind     domain.MonitorKind
		slug     string
		interval int64
		cfg      domain.MonitorConfig
	}{
		{"", domain.MonitorHeartbeat, "nightly_backup-2", 0, domain.MonitorConfig{Schedule: "@daily", Timezone: "Europe/London"}},
		{"slug", domain.MonitorHeartbeat, "Nightly", day, domain.MonitorConfig{}},
		{"slug", domain.MonitorHeartbeat, strings.Repeat("a", 101), day, domain.MonitorConfig{}},
		{"slug", domain.MonitorPing, "nas", day, domain.MonitorConfig{Hostname: "nas"}},
		{"intervalSeconds", domain.MonitorHeartbeat, "", day, domain.MonitorConfig{Schedule: "@daily"}},
		{"intervalSeconds", domain.MonitorHeartbeat, "", 0, domain.MonitorConfig{}},
		{"intervalSeconds", domain.MonitorPing, "", 0, domain.MonitorConfig{Hostname: "nas", Schedule: "@daily"}},
		{"config.schedule", domain.MonitorHeartbeat, "", 0, domain.MonitorConfig{Schedule: "0 3 * *"}},
		{"config.timezone", domain.MonitorHeartbeat, "", 0, domain.MonitorConfig{Schedule: "0 3 * * *", Timezone: "Europe/Atlantis"}},
		{"config.timezone", domain.MonitorHeartbeat, "", 0, domain.MonitorConfig{Schedule: "0 3 * * *", Timezone: "Local"}},
		{"config.timezone", domain.MonitorHeartbeat, "", day, domain.MonitorConfig{Timezone: "Europe/London"}},
		{"", domain.MonitorPing, "", 60, domain.MonitorConfig{Hostname: "nas"}},
		{"", domain.MonitorPing, "", 60, domain.MonitorConfig{Hostname: "2001:db8::1"}},
		{"config.hostname", domain.MonitorPing, "", 60, domain.MonitorConfig{}},
		{"config.hostname", domain.MonitorPing, "", 60, domain.MonitorConfig{Hostname: "nas:22"}},
		{"config.hostname", domain.MonitorPing, "", 60, domain.MonitorConfig{Hostname: "http://nas"}},
		{"", domain.MonitorHTTP, "", 60, domain.MonitorConfig{URL: secure, CertWarnDays: new(30)}},
		{"", domain.MonitorHTTP, "", 60, domain.MonitorConfig{URL: "http://example.org", CertWarnDays: new(0)}},
		{"config.certWarnDays", domain.MonitorHTTP, "", 60, domain.MonitorConfig{URL: secure, CertWarnDays: new(366)}},
		{"config.certWarnDays", domain.MonitorHTTP, "", 60, domain.MonitorConfig{URL: secure, CertWarnDays: new(7), CertDaysLeft: 7}},
		{"config.certWarnDays", domain.MonitorHTTP, "", 60, domain.MonitorConfig{URL: secure, CertWarnDays: new(7), SkipTLSVerify: true}},
		{"config.certWarnDays", domain.MonitorHTTP, "", 60, domain.MonitorConfig{URL: "http://example.org", CertWarnDays: new(7)}},
	} {
		m := domain.Monitor{Name: "x", Kind: tc.kind, Slug: tc.slug, IntervalSeconds: tc.interval, Config: tc.cfg}
		err := Validate(&m)
		invalid, ok := errors.AsType[*domain.InvalidError](err)
		if tc.field == "" && err != nil || tc.field != "" && (!ok || invalid.Field != tc.field) {
			t.Errorf("%+v: got %v", tc, err)
		}
	}
}

type secrets map[string]string

func (s secrets) Secret(_ context.Context, name string) (string, error) { return s[name], nil }
func (s secrets) Ensure(context.Context, string, func() (string, error)) (string, error) {
	return "", nil
}

func TestHeadersCanUseStoredSecrets(t *testing.T) {
	s := &Service{Deps: Deps{Secrets: secrets{"photos_token": "hunter2"}}}
	got, err := s.fillSecrets(t.Context(), map[string]string{"Authorization": "Bearer {{ secret.photos_token }}", "X-Plain": "{{other}}"})
	if err != nil || got["Authorization"] != "Bearer hunter2" || got["X-Plain"] != "{{other}}" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := s.fillSecrets(t.Context(), map[string]string{"A": "{{secret.missing}}"}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("a missing secret must be named: %v", err)
	}
}

// The runner signing key lets whoever holds it command every runner. The secrets API
// never gives it out, and a header mustn't either.
func TestHeadersCannotSendGeneratedSecrets(t *testing.T) {
	for _, name := range []string{core.SecretRunnerSigningKey, core.SecretVAPIDPrivateKey, core.SecretSetupToken} {
		s := &Service{Deps: Deps{Secrets: secrets{name: "hunter2"}}}
		headers := map[string]string{"X-Key": "{{secret." + name + "}}"}
		if got, err := s.fillSecrets(t.Context(), headers); err == nil {
			t.Errorf("sent %s: %v", name, got)
		}
		m := httpMonitor("https://example.org")
		m.Config.Headers = headers
		if err := validate(&m); err == nil {
			t.Error("accepted", name)
		}
	}
}

// Monitors from config files are stored as written, without passing through Create.
func TestProbeFillsInDefaults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" {
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	s := New(Deps{Clock: clock.NewFake(storetest.Start)})
	m := domain.Monitor{Kind: domain.MonitorHTTP, Config: domain.MonitorConfig{URL: server.URL, Method: "head"}}
	if result := s.probe(t.Context(), m); result.Problem != "" {
		t.Error(result.Problem)
	}
	for kind, want := range map[string]string{"": "A", "a": "A", "txt": "TXT"} {
		m := domain.Monitor{Kind: domain.MonitorDNS, Config: domain.MonitorConfig{RecordType: kind, Resolver: "192.0.2.53"}}
		if setDefaults(&m); m.Config.Resolver != "192.0.2.53:53" || m.Config.RecordType != want || m.TimeoutSeconds != 10 {
			t.Errorf("record type %q: %+v", kind, m)
		}
	}
}
