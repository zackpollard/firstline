package web

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
	"github.com/zackpollard/firstline/internal/version"
)

func local(t *testing.T, fn http.HandlerFunc) *http.Client {
	t.Helper()
	server := httptest.NewServer(fn)
	t.Cleanup(server.Close)
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}}
}

const guide = "http://docs.example.com/guide"

func TestRedirects(t *testing.T) {
	client := local(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.UserAgent() != "Firstline/"+version.Version+" (+https://github.com/zackpollard/firstline)" || r.Referer() != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("request: %s %v", r.Method, r.Header)
		}
		switch r.URL.Path {
		case "/guide":
			w.Header().Set("Set-Cookie", "visit=1")
			http.Redirect(w, r, "http://Example.NET.:80/a/%2e%2e/%72estart", http.StatusFound)
		case "/restart":
			if r.Host != "example.net" || r.RequestURI != "/restart" {
				t.Errorf("got %s %s", r.Host, r.RequestURI)
			}
			fmt.Fprint(w, "<title>Guide</title><p>Restart <a href='/more'>details</a>")
		case "/private":
			http.Redirect(w, r, "http://10.0.0.8/", http.StatusFound)
		case "/login":
			http.Redirect(w, r, "http://name:pass@example.com/", http.StatusFound)
		case "/secret":
			http.Redirect(w, r, "http://example.net/?password=guess", http.StatusFound)
		default:
			t.Error("unexpected request")
		}
	})
	reader := New(Options{Client: client})
	p, err := reader.Read(t.Context(), Request{URL: guide})
	if err != nil || p.Address != "http://example.net/restart" || p.Status != 200 || p.Title != "Guide" || p.Text != "Restart [details](http://example.net/more)" {
		t.Fatalf("%+v %v", p, err)
	}
	for path, why := range map[string]string{"private": "http_check", "login": "before the @", "secret": "password or key"} {
		_, err := reader.Read(t.Context(), Request{URL: "http://example.com/" + path})
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestPublicAtDial(t *testing.T) {
	const host = "guide.example.com"
	names := map[string]string{host: "8.8.8.8"}
	outboundtest.Names(t, names)
	if got, err := net.LookupHost(host); err != nil || got[0] != names[host] {
		t.Fatal(got, err)
	}
	names[host] = "127.0.0.1"
	_, err := New(Options{}).Read(t.Context(), Request{URL: "http://" + host + "/"})
	if err == nil || !strings.Contains(err.Error(), "private address") {
		t.Fatal(err)
	}
}

func TestNoDowngrade(t *testing.T) {
	srv := httptest.NewTLSServer(http.RedirectHandler(guide, http.StatusFound))
	defer srv.Close()
	client := srv.Client()
	tr := client.Transport.(*http.Transport)
	tr.TLSClientConfig.ServerName = "example.com"
	tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	_, err := New(Options{Client: client}).Read(t.Context(), Request{URL: "https://example.com/"})
	if err == nil || !strings.Contains(err.Error(), "https to http") {
		t.Fatal(err)
	}
}

func TestTypesAndErrors(t *testing.T) {
	for _, tc := range []struct {
		kind, body, want string
		status           int
	}{
		{"text/html; charset=windows-1252", "<p>caf\xe9", "café", 200},
		{"text/plain", "  a\n  b\t\n", "  a\n  b\t\n", 200},
		{"application/json", `{"x": 1}`, `{"x": 1}`, 200},
		{"application/xml", "<x/>", "<x/>", 200},
		{"application/yaml", "a:\n  b", "a:\n  b", 200},
		{"text/markdown", "# Heading\n\nText", "# Heading\n\nText", 200},
		{"text/html", "<script>order()</script>Loading", "Scripts", 200},
		{"image/png", "x", "image", 200}, {"application/pdf", "%PDF", "PDF", 200},
		{"text/plain", "Missing", "Missing", 404}, {"text/html", "<h1>Down</h1>" + long(9000), "Down", 503},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			reader := New(Options{Client: local(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", tc.kind)
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			})})
			p, err := reader.Read(t.Context(), Request{URL: guide})
			if tc.kind == "application/pdf" || tc.kind == "image/png" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Error(err)
				}
			} else if err != nil || p.Status != tc.status || !strings.Contains(p.String(), tc.want) || tc.status >= 400 && len(p.Text) > maxError {
				t.Errorf("%.100s %v", p.String(), err)
			}
		})
	}
}

func TestLimitsAndPassages(t *testing.T) {
	body := "# Linux\n## Service\n" + strings.Repeat("ø", 50001) + "a.b" + long(3000) + "A.B" + long(maxPage)
	client := local(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		fmt.Fprint(w, body)
	})
	reader := New(Options{Client: client})
	read := func(q Request) Page {
		q.URL = guide
		p, err := reader.Read(t.Context(), q)
		if err != nil || !utf8.ValidString(p.Text) || len(p.String()) > 48<<10 || p.Length != maxPage || !strings.Contains(p.Note, "5 MB") {
			t.Fatalf("%v %d %d %s", err, p.Length, len(p.Text), p.Note)
		}
		return p
	}
	a := read(Request{})
	b := read(Request{Offset: a.Next})
	if a.Next == 0 || b.Next == 0 || a.Text+b.Text != body[:b.Next] {
		t.Error("the pieces don't join")
	}
	p := read(Request{Find: "A.b"})
	if p.Matches != 2 || strings.Count(p.Text, "Linux > Service") != 2 || len(p.Text) > 3000 {
		t.Error(p.String())
	}
}

func TestEveryMatchIsWhole(t *testing.T) {
	line := strings.Repeat("restart"+long(993), 47) + long(94) + "restart" + long(12000)
	reader := New(Options{Client: local(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, line)
	})})
	last := strings.LastIndex(line, "restart")
	for offset, turns := 0, 0; turns < 5; turns++ {
		p, err := reader.Read(t.Context(), Request{URL: guide, Find: "restart", Offset: offset})
		if err != nil || len(p.Text) > MaxText {
			t.Fatal(len(p.Text), err)
		}
		if strings.Contains(p.Text, line[last-50:last+50]) {
			return
		}
		if offset = p.Next; offset == 0 {
			break
		}
	}
	t.Error("the last match never came whole")
}

func TestCutInsideALetter(t *testing.T) {
	start := long(2000) + "Größe"
	body := start + long(maxPage-1-len(start)) + "é" + long(10)
	for _, kind := range []string{"application/json", "text/plain", "text/html"} {
		reader := New(Options{Client: local(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			fmt.Fprint(w, body)
		})})
		p, err := reader.Read(t.Context(), Request{URL: guide})
		if err != nil || !strings.Contains(p.Text, "Größe") {
			t.Errorf("%s: %v %.20q", kind, err, p.Text[min(1995, len(p.Text)):])
		}
	}
}

func TestEscapedSlash(t *testing.T) {
	reader := New(Options{Client: local(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/go":
			http.Redirect(w, r, "/projects/harbour%2Fshop", http.StatusFound)
		case "/projects/harbour%2Fshop":
			fmt.Fprint(w, "The shop")
		default:
			http.NotFound(w, r)
		}
	})})
	at := strings.TrimSuffix(guide, "/"+strings.SplitN(guide, "/", 4)[3])
	for _, path := range []string{"/projects/harbour%2fshop", "/go"} {
		if p, err := reader.Read(t.Context(), Request{URL: at + path}); err != nil || p.Text != "The shop" {
			t.Errorf("%s: %+v %v", path, p, err)
		}
	}
}

func TestSlow(t *testing.T) {
	reader := New(Options{Timeout: 100 * time.Millisecond, Client: local(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })})
	_, err := reader.Read(t.Context(), Request{URL: guide})
	if err == nil || !strings.Contains(err.Error(), "in time") {
		t.Fatal(err)
	}
}
