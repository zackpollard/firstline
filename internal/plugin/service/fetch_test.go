package service

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/file"
)

func TestFetch(t *testing.T) {
	inside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("it went into the private network") }))
	defer inside.Close()
	beside := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("it went to another port of the same host") }))
	defer beside.Close()
	big := strings.Repeat("x", file.MaxSize)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization")+r.Header.Get("Cookie") != "" {
			t.Error("it sent a login")
		}
		if r.Referer() != "" {
			t.Error("it said where it came from, with the token:", r.Referer())
		}
		switch r.URL.Path {
		case "/acme.json":
			w.Write([]byte("the file"))
		case "/moved":
			http.Redirect(w, r, "/acme.json", http.StatusFound)
		case "/inside", "/named":
			// Another name for this computer, so only the address can tell.
			http.Redirect(w, r, strings.Replace(strings.Replace(inside.URL, "http://", "https://", 1), "127.0.0.1", map[string]string{"/inside": "127.0.0.2", "/named": "localhost"}[r.URL.Path], 1), http.StatusFound)
		case "/beside":
			http.Redirect(w, r, beside.URL+"/restart", http.StatusFound)
		case "/big":
			w.Write([]byte(big + "x"))
		case "/full":
			w.Write([]byte(big))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	cert := filepath.Join(t.TempDir(), "root.crt")
	must(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0600))
	t.Setenv("SSL_CERT_FILE", cert)

	raw, origin, err := Fetch(t.Context(), srv.URL+"/moved?token=private")
	if err != nil || string(raw) != "the file" || origin != srv.URL+"/moved" {
		t.Fatalf("%q %q %v", raw, origin, err)
	}
	if raw, _, err = Fetch(t.Context(), srv.URL+"/full"); err != nil || len(raw) != file.MaxSize {
		t.Fatal(len(raw), err)
	}
	for address, want := range map[string]string{
		srv.URL + "/none?token=private":             "answered with status 404",
		srv.URL + "/big":                            "more than 2 MB",
		srv.URL + "/inside":                         "redirects into a private network",
		srv.URL + "/named":                          "redirects into a private network",
		srv.URL + "/beside":                         "redirects into a private network",
		inside.URL:                                  "must start with https://",
		"https://ada:private@example.com/acme.json": "must start with https://",
		"file:///etc/passwd":                        "must start with https://",
		"":                                          "must start with https://",
		"https://example.com/\u202eacme.json":       "must start with https://",
		"https://nothing.invalid/acme.json?key=private": "didn't answer",
	} {
		_, _, err := Fetch(t.Context(), address)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "private@") || strings.Contains(err.Error(), "=private") {
			t.Errorf("%s: %v", address, err)
		}
	}
}
