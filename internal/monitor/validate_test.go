package monitor

import (
	"fmt"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

// appReport is a valid app report; the tables below break one thing in it at a time.
func appReport() domain.Monitor {
	return domain.Monitor{
		Name: "Library sign-ins", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 86400,
		Config: domain.MonitorConfig{
			Request: "library-test-connections",
			Read: &domain.AppRead{
				Only: map[string][]string{"isValid": {"false"}},
				ID:   []string{"id"},
				Text: []string{"validationFailures.errorMessage"},
				Link: "wikiUrl",
			},
			Help: "Sign in at the provider.",
		},
	}
}

func TestAppReportSettingsAreFilledIn(t *testing.T) {
	m := appReport()
	m.Config.Help = "  Sign in at the provider.\n"
	if err := validate(&m); err != nil {
		t.Fatal(err)
	}
	if m.TimeoutSeconds != 10 || m.FailuresToFire != 2 || m.Config.Help != "Sign in at the provider." {
		t.Errorf("%+v", m)
	}
}

func TestAppReportMistakes(t *testing.T) {
	fields := func(n int, prefix string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s%d", prefix, i)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		change func(*domain.Monitor)
		want   string
	}{
		{"no request", func(m *domain.Monitor) { m.Config.Request = "" }, "config.request: is required"},
		{"request with a capital", func(m *domain.Monitor) { m.Config.Request = "Library" }, "config.request"},
		{"request with a leading dash", func(m *domain.Monitor) { m.Config.Request = "-library" }, "config.request"},
		{"request with a trailing dash", func(m *domain.Monitor) { m.Config.Request = "library-" }, "config.request"},
		{"request with two dashes", func(m *domain.Monitor) { m.Config.Request = "library--test" }, "config.request"},
		{"request with an underscore", func(m *domain.Monitor) { m.Config.Request = "library_test" }, "config.request"},
		{"request too long", func(m *domain.Monitor) { m.Config.Request = strings.Repeat("a", 101) }, "config.request"},
		{"no read", func(m *domain.Monitor) { m.Config.Read = nil }, "config.read.text: is required"},
		{"read without text", func(m *domain.Monitor) { m.Config.Read.Text = nil }, "config.read.text: is required"},
		{"read with an empty name", func(m *domain.Monitor) { m.Config.Read.Text = []string{"a..b"} }, "config.read.text: the path"},
		{"too many only fields", func(m *domain.Monitor) {
			m.Config.Read.Only = map[string][]string{}
			for _, f := range fields(21, "f") {
				m.Config.Read.Only[f] = []string{"x"}
			}
		}, "config.read.only: at most 20 fields in only"},
		{"too many except fields", func(m *domain.Monitor) {
			m.Config.Read.Except = map[string][]string{}
			for _, f := range fields(21, "f") {
				m.Config.Read.Except[f] = []string{"x"}
			}
		}, "config.read.except: at most 20 fields in except"},
		{"too many except values", func(m *domain.Monitor) {
			m.Config.Read.Except = map[string][]string{"isValid": fields(51, "v")}
		}, "config.read.except: at most 50 values for one except field"},
		{"except name too long", func(m *domain.Monitor) {
			m.Config.Read.Except = map[string][]string{strings.Repeat("a", 201): {"x"}}
		}, "config.read.except: a path is at most 200 characters"},
		{"except value too long", func(m *domain.Monitor) {
			m.Config.Read.Except = map[string][]string{"isValid": {strings.Repeat("a", 201)}}
		}, "config.read.except: a value is at most 200 characters"},
		{"except without values", func(m *domain.Monitor) {
			m.Config.Read.Except = map[string][]string{"isValid": {}}
		}, "config.read.except: the except field"},
		{"too many id fields", func(m *domain.Monitor) { m.Config.Read.ID = fields(21, "id") }, "config.read.id: at most 20 fields in id"},
		{"too many text fields", func(m *domain.Monitor) { m.Config.Read.Text = fields(21, "t") }, "config.read.text: at most 20 fields in text"},
		{"too many only values", func(m *domain.Monitor) {
			m.Config.Read.Only = map[string][]string{"isValid": fields(51, "v")}
		}, "config.read.only: at most 50 values for one only field"},
		{"path too long", func(m *domain.Monitor) { m.Config.Read.Text = []string{strings.Repeat("a", 201)} }, "config.read.text: a path is at most 200 characters"},
		{"only name too long", func(m *domain.Monitor) {
			m.Config.Read.Only = map[string][]string{strings.Repeat("a", 201): {"x"}}
		}, "config.read.only: a path is at most 200 characters"},
		{"value too long", func(m *domain.Monitor) {
			m.Config.Read.Only = map[string][]string{"isValid": {strings.Repeat("a", 201)}}
		}, "config.read.only: a value is at most 200 characters"},
		{"help too long", func(m *domain.Monitor) { m.Config.Help = strings.Repeat("a", 2001) }, "config.help: at most 2000 characters"},
		{"help too long in characters", func(m *domain.Monitor) { m.Config.Help = strings.Repeat("é", 2001) }, "config.help"},
		{"interval too short", func(m *domain.Monitor) { m.IntervalSeconds = 299 }, "intervalSeconds: must be between 300 and 2678400"},
		{"interval too long", func(m *domain.Monitor) { m.IntervalSeconds = 2678401 }, "intervalSeconds: must be between 300 and 2678400"},
		{"a runner", func(m *domain.Monitor) { m.RunnerID = new("run_1") }, "runnerId: the named request says where it runs"},
		{"a slug", func(m *domain.Monitor) { m.Slug = "sign-ins" }, "slug"},
	} {
		m := appReport()
		tc.change(&m)
		err := validate(&m)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want a mistake containing %q", tc.name, err, tc.want)
		}
	}
}

// Every limit holds on its exact side, and characters are counted, not bytes.
func TestAppReportLimitsHoldOnBothSides(t *testing.T) {
	fields := func(n int, prefix string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = fmt.Sprintf("%s%d", prefix, i)
		}
		return out
	}
	for _, tc := range []struct {
		name   string
		change func(*domain.Monitor)
	}{
		{"request of 100 characters", func(m *domain.Monitor) { m.Config.Request = strings.Repeat("a", 100) }},
		{"request with single dashes", func(m *domain.Monitor) { m.Config.Request = "a-b-c" }},
		{"20 only fields", func(m *domain.Monitor) {
			m.Config.Read.Only = map[string][]string{}
			for _, f := range fields(20, "f") {
				m.Config.Read.Only[f] = []string{"x"}
			}
		}},
		{"20 id fields", func(m *domain.Monitor) { m.Config.Read.ID = fields(20, "id") }},
		{"20 text fields", func(m *domain.Monitor) { m.Config.Read.Text = fields(20, "t") }},
		{"50 only values", func(m *domain.Monitor) { m.Config.Read.Only = map[string][]string{"isValid": fields(50, "v")} }},
		{"path of 200 characters", func(m *domain.Monitor) { m.Config.Read.Text = []string{strings.Repeat("a", 200)} }},
		{"path of 200 characters, not bytes", func(m *domain.Monitor) { m.Config.Read.Text = []string{strings.Repeat("é", 200)} }},
		{"value of 200 characters", func(m *domain.Monitor) {
			m.Config.Read.Only = map[string][]string{"isValid": {strings.Repeat("a", 200)}}
		}},
		{"help of 2000 characters", func(m *domain.Monitor) { m.Config.Help = strings.Repeat("a", 2000) }},
		{"help of 2000 characters, not bytes", func(m *domain.Monitor) { m.Config.Help = strings.Repeat("é", 2000) }},
		{"interval of 300", func(m *domain.Monitor) { m.IntervalSeconds = 300 }},
		{"interval of 2678400", func(m *domain.Monitor) { m.IntervalSeconds = 2678400 }},
	} {
		m := appReport()
		tc.change(&m)
		if err := validate(&m); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestAppSettingsAreRefusedForOtherKinds(t *testing.T) {
	web := func() domain.Monitor {
		return domain.Monitor{Name: "Site", Kind: domain.MonitorHTTP, Enabled: true, IntervalSeconds: 60, Config: domain.MonitorConfig{URL: "https://example.org/"}}
	}
	m := web()
	if err := validate(&m); err != nil {
		t.Fatal("a plain http monitor:", err)
	}
	for _, tc := range []struct {
		name string
		set  func(*domain.MonitorConfig)
		want string
	}{
		{"request", func(c *domain.MonitorConfig) { c.Request = "library-test-connections" }, "config.request: only an app report has one"},
		{"read", func(c *domain.MonitorConfig) { c.Read = &domain.AppRead{Text: []string{"message"}} }, "config.read: only an app report has one"},
		{"help", func(c *domain.MonitorConfig) { c.Help = "Sign in." }, "config.help: only an app report has one"},
	} {
		for _, kind := range []domain.MonitorKind{domain.MonitorHTTP, domain.MonitorHeartbeat} {
			m := web()
			m.Kind = kind
			if kind == domain.MonitorHeartbeat {
				m.Config = domain.MonitorConfig{}
			}
			tc.set(&m.Config)
			if err := validate(&m); err == nil || err.Error() != tc.want {
				t.Errorf("%s on %s: got %v, want %q", tc.name, kind, err, tc.want)
			}
		}
	}
	// The interval of other kinds is unchanged, and the kind message names them all.
	m = web()
	m.IntervalSeconds = 9
	if err := validate(&m); err == nil || err.Error() != "intervalSeconds: must be between 10 and 2678400" {
		t.Errorf("http interval: %v", err)
	}
	m = web()
	m.Kind = "smoke"
	if err := validate(&m); err == nil || err.Error() != "kind: expected heartbeat, http, tcp, dns, ping or app" {
		t.Errorf("unknown kind: %v", err)
	}
}
