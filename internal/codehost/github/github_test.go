package github

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
)

func TestWorkflowCredentialNeverFollowsRedirects(t *testing.T) {
	var hits atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer sink.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer workflow-only" {
			t.Error("missing token")
		}
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	rt := integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true}), clock.System, nil)
	at := func(raw string) *github {
		web, err := webAddress(raw)
		if err != nil {
			t.Fatal(err)
		}
		host, err := open(rt, web, "apply.yml", codehost.Access{Token: "workflow-only"})
		if err != nil {
			t.Fatal(err)
		}
		return host.(*github)
	}
	g := at("https://github.com/team/app.git")
	if g.root != "https://api.github.com/repos/team/app/actions" {
		t.Fatal(g.root)
	}
	g = at("ssh://git@git.invalid/team/app.git")
	if g.root != "https://git.invalid/api/v3/repos/team/app/actions" {
		t.Fatal(g.root)
	}
	g.root = source.URL
	_, status := g.request(t.Context(), "/dispatches", []byte("{}"))
	if status != 307 || hits.Load() != 0 {
		t.Fatal("followed a redirect")
	}
}

type answer func(*http.Request) (*http.Response, error)

func (a answer) Do(r *http.Request) (*http.Response, error) { return a(r) }

// A result is on a signed address elsewhere. Asking there with the token would give it away.
func TestResultsAreDownloadedWithoutTheToken(t *testing.T) {
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	f, err := z.Create("result.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(f, "{}")
	_ = z.Close()
	reply := func(status int, location, body string) *http.Response {
		return &http.Response{StatusCode: status, Header: http.Header{"Location": {location}}, Body: io.NopCloser(strings.NewReader(body))}
	}
	const signed = "https://files.invalid/result?signature=1"
	for location, want := range map[string]string{signed: "{}", "http://files.invalid/result": "", "https://user@files.invalid/result": ""} {
		client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: rounds(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/zip"):
				return reply(http.StatusFound, location, ""), nil
			case strings.HasSuffix(r.URL.Path, "/artifacts"):
				return reply(200, "", `{"artifacts":[{"id":2,"name":"result"}]}`), nil
			}
			return reply(200, "", `{"status":"completed","run_attempt":1}`), nil
		})}
		downloads := 0
		host, err := open(integration.NewRuntime(client, clock.System, nil), "https://github.com/team/app", "apply.yml", codehost.Access{Token: "workflow-only", Download: answer(func(r *http.Request) (*http.Response, error) {
			downloads++
			if r.URL.String() != signed || len(r.Header) > 0 {
				t.Errorf("asked %s with %v", r.URL, r.Header)
			}
			return reply(200, "", archive.String()), nil
		})})
		if err != nil {
			t.Fatal(err)
		}
		got, problem := host.Follow(t.Context(), host.RunURL(1))
		if string(got) != want || problem != "" || downloads != len(want)/2 {
			t.Errorf("%s: %q, %q after %d downloads", location, got, problem, downloads)
		}
	}
}

type rounds func(*http.Request) (*http.Response, error)

func (f rounds) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResultFile(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		ok         bool
	}{
		{"result.json", "{}", true}, {"result.json", strings.Repeat("x", 16385), false}, {"other.json", "{}", false},
	} {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		f, err := z.Create(tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, tc.body); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		raw, ok := resultFile(b.Bytes())
		if ok != tc.ok || ok && string(raw) != tc.body {
			t.Fatal(tc.name, ok)
		}
	}
}
