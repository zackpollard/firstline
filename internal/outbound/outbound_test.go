package outbound

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/outbound/outboundtest"
)

func TestPublic(t *testing.T) {
	for _, a := range []string{"1.1.1.1", "2606:4700::1111", "::ffff:8.8.8.8"} {
		if !Public(netip.MustParseAddr(a)) {
			t.Errorf("%s should be public", a)
		}
	}
	for _, a := range []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "172.16.0.1", "169.254.169.254", "100.100.1.1", "0.0.0.0", "224.0.0.1", "::1", "fe80::1", "fd00::1", "::ffff:127.0.0.1", "64:ff9b::7f00:1", "64:ff9b:1::7f00:1", "255.255.255.255"} {
		if Public(netip.MustParseAddr(a)) {
			t.Errorf("%s should not be public", a)
		}
	}
}

func get(t *testing.T, c *http.Client, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err == nil {
		resp.Body.Close()
	}
	return resp, err
}

func TestPublicOnlyChecksTheResolvedAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	named := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1) // a name, so only the dial can tell
	if _, err := get(t, Client(Options{PublicOnly: true}), named); !errors.Is(err, ErrPrivate) {
		t.Fatalf("got %v", err)
	}
	if _, err := get(t, Client(Options{PublicOnly: true, Allow: []string{"LOCALHOST"}}), named); err != nil {
		t.Fatal(err)
	}
	if _, err := get(t, Client(Options{}), named); err != nil {
		t.Fatal(err)
	}
}

func TestNamesOfLocalAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	_, port, _ := strings.Cut(srv.Listener.Addr().String(), ":")
	outboundtest.Names(t, map[string]string{
		"loop.example": "127.0.0.1", "link.example": "169.254.169.254", "zero.example": "0.0.0.0", "all.example": "224.0.0.1",
		"loop6.example": "::1", "mapped.example": "::ffff:127.0.0.1", "aws.example": "fd00:ec2::254", "azure.example": "168.63.129.16",
		"trap.localhost": "169.254.169.254",
	})
	c := Client(Options{NoLocalNames: true})
	for _, name := range []string{"loop.example", "LOOP.example.", "link.example", "zero.example", "all.example", "loop6.example", "mapped.example", "aws.example", "azure.example", "trap.localhost"} {
		if _, err := get(t, c, "http://"+name+":"+port); !errors.Is(err, ErrLocal) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, host := range []string{"127.0.0.1", "localhost", "LocalHost"} {
		if _, err := get(t, c, "http://"+host+":"+port); err != nil {
			t.Error(host, err)
		}
	}
	for _, address := range []string{"10.1.2.3", "192.168.1.1", "100.100.1.1", "fd12::1", "1.1.1.1"} {
		if local(netip.MustParseAddr(address)) {
			t.Error("refused", address)
		}
	}
}

func TestRedirects(t *testing.T) {
	var got http.Header
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() }))
	defer other.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/away", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	mux.HandleFunc("/here", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/end", http.StatusFound) })
	mux.HandleFunc("/end", func(_ http.ResponseWriter, r *http.Request) { got = r.Header.Clone() })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	headers := map[string]string{"X-Key": "secret"}

	if _, err := get(t, Client(Options{Headers: headers}), srv.URL+"/away"); err == nil {
		t.Fatal("followed a redirect to another host")
	}
	if _, err := get(t, Client(Options{Headers: headers}), srv.URL+"/here"); err != nil || got.Get("X-Key") != "secret" {
		t.Fatalf("same host: %v %v", err, got)
	}
	got = nil
	if _, err := get(t, Client(Options{Headers: headers, Redirects: true}), srv.URL+"/away"); err != nil || got == nil || got.Get("X-Key") != "" {
		t.Fatalf("other host: %v, headers %v", err, got)
	}
	if resp, err := get(t, Client(Options{NoRedirects: true}), srv.URL+"/away"); err != nil || resp.StatusCode != http.StatusFound {
		t.Fatalf("%v", err)
	}
}

func TestRedirectsFromHTTPSToHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer secure.Close()
	for o, followed := range map[*Options]bool{
		{Redirects: true}:                   false,
		{Redirects: true, Downgrades: true}: true,
		{Downgrades: true}:                  false, // it's another origin
	} {
		o.SkipTLSVerify = true
		if _, err := get(t, Client(*o), secure.URL); (err == nil) != followed {
			t.Errorf("%+v: %v", *o, err)
		}
	}
}

func TestOnlyHTTP(t *testing.T) {
	if _, err := get(t, Client(Options{}), "file:///etc/passwd"); err == nil {
		t.Fatal("opened a file URL")
	}
}

// Headers are kept while they're read, so whoever answers must not be able to send them without end.
func TestHeadersOfAnAnswer(t *testing.T) {
	for size, ok := range map[int]bool{60 << 10: true, 200 << 10: false} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for n := 0; n < size; n += 1000 {
				w.Header().Add("X-A", strings.Repeat("x", 990))
			}
		}))
		res, err := Client(Options{}).Get(s.URL)
		if err == nil {
			res.Body.Close()
		}
		if (err == nil) != ok {
			t.Errorf("%d KB of headers: %v", size>>10, err)
		}
		s.Close()
	}
}
