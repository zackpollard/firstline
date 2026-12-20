package statuspage

import (
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestMarkdownIsSafe(t *testing.T) {
	for name, tc := range map[string]struct {
		source   string
		want     []string
		unwanted []string
	}{
		"formatting": {"**bold** and `code`\nnext line\n\n- one", []string{"<strong>bold</strong>", "<code>code</code>", "<br", "<li>one</li>"}, nil},
		"links":      {"[our forum](https://example.com/a?b=c)", []string{`href="https://example.com/a?b=c"`, "nofollow", "noopener"}, []string{"target="}},
		"bare links": {"See https://example.com/x", []string{`href="https://example.com/x"`, "nofollow", "noopener"}, nil},
		"scripts":    {"<script>alert(1)</script><b onclick=alert(1)>hi</b>", nil, []string{"<script", "onclick", "<b"}},
		"bad links":  {"[a](javascript:alert(1)) [b](data:text/html,x) [c](/app/incidents/inc_1)", []string{"a", "b", "c"}, []string{"href", "javascript", "data:"}},
		"images":     {"![a cat](https://tracker.example.com/pixel.png) ![x](data:image/png;base64,AAAA)", nil, []string{"<img", "tracker", "data:"}},
		"linked image": {
			"[![a](https://tracker.example.com/p.png)](https://example.com)", nil, []string{"<img", "tracker"},
		},
		"headings":       {"# Top\n\n###### Deep", []string{"<h3>Top</h3>", "<h6>Deep</h6>"}, []string{"<h1", "<h2"}},
		"lower headings": {"## Top\n\n### Next", []string{"<h3>Top</h3>", "<h4>Next</h4>"}, nil},
		"tables":         {"| a |\n| :-: |\n| b |", []string{"<th", "<td"}, []string{"style", "align"}},
		"html only":      {"<iframe src=https://example.com></iframe>", nil, []string{"iframe"}},
	} {
		got := string(render(tc.source))
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s: no %q in %s", name, w, got)
			}
		}
		for _, w := range tc.unwanted {
			if strings.Contains(got, w) {
				t.Errorf("%s: %q in %s", name, w, got)
			}
		}
	}
}

func TestSettingsAreEscaped(t *testing.T) {
	each(t, func(f *fixture) {
		f.settings.StatusPage.Title = `<script>alert("title")</script>`
		f.settings.StatusPage.Description = `"><img src=x>`
		f.component(`<b>Photos</b>`, true, domain.StatusOutage)
		body := f.page("/")
		for _, bad := range []string{`<script>alert`, "<img src=x", "<b>Photos"} {
			if strings.Contains(body, bad) {
				f.t.Errorf("contains %s", bad)
			}
		}
	})
}

func TestLogoAndSupportAddresses(t *testing.T) {
	for raw, want := range map[string][2]string{
		"/logo.svg": {"/logo.svg", ""}, "https://cdn.example.net:8443/a b.svg": {"https://cdn.example.net:8443/a%20b.svg", "https://cdn.example.net:8443"},
		"http://cdn.example.net/a.svg": {}, "//cdn.example.net/a.svg": {}, "data:image/png;base64,AA": {}, "javascript:alert(1)": {}, "logo.svg": {}, "": {},
		"https://cdn.example.net;script-src%20*/a.svg": {}, "https://a.example.net'self'/x": {}, "https://user:pw@cdn.example.net/a.svg": {},
	} {
		logo, source := logoURL(raw)
		if logo != want[0] || source != want[1] {
			t.Errorf("logo %q: %q allowed from %q", raw, logo, source)
		}
	}
	for raw, want := range map[string]string{
		"https://example.com/help": "https://example.com/help", "mailto:help@example.com": "mailto:help@example.com", "http://example.com": "http://example.com",
		"javascript:alert(1)": "", "/help": "", "": "", "help@example.com": "",
	} {
		if got := supportURL(raw); got != want {
			t.Errorf("support %q: %q", raw, got)
		}
	}
}

func TestTimesUseThePagesZone(t *testing.T) {
	load := func(name string) *time.Location {
		zone, err := time.LoadLocation(name)
		must(t, err)
		return zone
	}
	at := time.Date(2026, 7, 1, 23, 30, 0, 0, time.UTC)
	for _, tc := range []struct {
		zone string
		now  time.Time
		want string
	}{
		{"UTC", at, "1 Jul, 23:30 UTC"},
		{"Europe/London", at, "2 Jul, 00:30 BST"},
		{"Asia/Dubai", at, "2 Jul, 03:30 UTC+04"},
		{"UTC", at.AddDate(1, 0, 0), "1 Jul 2026, 23:30 UTC"},
	} {
		got := base{zone: load(tc.zone), now: tc.now}.moment(at)
		if got.Text != tc.want || got.ISO != "2026-07-01T23:30:00Z" {
			t.Errorf("%s: %+v, want %s", tc.zone, got, tc.want)
		}
	}
	b := base{zone: load("Europe/London"), now: at}
	if got := b.window(at, at.Add(time.Hour)); got != "Thursday 2 July, 00:30 to 01:30 BST" {
		t.Error(got)
	}
	if got := b.window(at.Add(-time.Hour), at); got != "Wednesday 1 July, 23:30 to Thursday 2 July, 00:30 BST" {
		t.Error(got)
	}
	// The clocks go back during this one.
	night := time.Date(2026, 10, 25, 0, 45, 0, 0, time.UTC)
	if got := b.window(night, night.Add(30*time.Minute)); got != "Sunday 25 October, 01:45 BST to 01:15 GMT" {
		t.Error(got)
	}
	b.zone, night = load("America/Santiago"), time.Date(2026, 4, 5, 2, 45, 0, 0, time.UTC)
	if got := b.window(night, night.Add(30*time.Minute)); got != "Saturday 4 April, 23:45 UTC-03 to 23:15 UTC-04" {
		t.Error(got)
	}
}
