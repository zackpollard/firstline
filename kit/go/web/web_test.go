package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	firstline "github.com/zackpollard/firstline/kit/go"
)

func TestTransport(t *testing.T) {
	var asked firstline.Request
	var to string
	firstline.Answer = func(url string, r firstline.Request) firstline.Response {
		to, asked = url, r
		return firstline.Response{Status: 201, Headers: map[string]string{"x-id": "7"}, Cookies: []string{"a=1", "b=2"}, Body: []byte("ok")}
	}
	r, err := http.NewRequestWithContext(Delivers(context.Background(), firstline.AnyOK, func(r *http.Request) bool { return r.Method == "PUT" }), "PUT", "https://a:b@example.com/x%2Fy?q=1#top", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append([]string{"X-Way", "Proxy-Connection", "accept-encoding"}, connection...) {
		r.Header[name] = []string{"up", "down"}
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	if string(body) != "ok" || res.Status != "201 Created" || res.Header.Get("X-Id") != "7" || len(res.Cookies()) != 2 || res.ContentLength != 2 {
		t.Errorf("%+v %q", res, body)
	}
	if got := fmt.Sprintf("%s %s %v %s", asked.Method, to, asked.Headers, asked.Body); got != "PUT https://example.com/x%2Fy?q=1 map[Authorization:Basic YTpi X-Way:up, down] body" || asked.Delivers != firstline.AnyOK {
		t.Error(got)
	}
	// A library signs in with the same context, and its session isn't the page.
	login, _ := http.NewRequestWithContext(r.Context(), "POST", "https://example.com/login", nil)
	other, _ := http.NewRequest("PUT", "https://example.com/", nil)
	for _, r := range []*http.Request{login, other} {
		res, err := http.DefaultClient.Do(r)
		if err != nil || asked.Delivers == firstline.AnyOK {
			t.Fatal("another request counts as the page", r.URL, err)
		}
		res.Body.Close()
	}
}

// What can't be sent as it is says so, and nothing goes out.
func TestWhatItCantDo(t *testing.T) {
	firstline.Answer = func(string, firstline.Request) firstline.Response {
		t.Error("something went out")
		return firstline.Response{}
	}
	over, cancel := context.WithCancel(context.Background())
	cancel()
	for want, change := range map[string]func(*http.Request) *http.Request{
		"stays open":       func(r *http.Request) *http.Request { r.Header.Set("Upgrade", "websocket"); return r },
		"another Host":     func(r *http.Request) *http.Request { r.Host = "example.org"; return r },
		"context canceled": func(r *http.Request) *http.Request { return r.WithContext(over) },
	} {
		r, _ := http.NewRequest("GET", "https://example.com", nil)
		if res, err := (Transport{}).RoundTrip(change(r)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %v", want, res, err)
		}
	}
	r, _ := http.NewRequest("GET", "https://example.com", nil)
	copied := &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
	if res, err := copied.Do(r); err == nil || !strings.Contains(err.Error(), "Give it web.Transport{}") {
		t.Error(res, err)
	}
	firstline.Answer = func(string, firstline.Request) firstline.Response {
		return firstline.Response{Err: &firstline.Problem{Kind: firstline.Timeout, Text: "it took too long"}}
	}
	_, err := http.Get("https://example.com") //nolint:bodyclose // there's none
	if p := (*firstline.Problem)(nil); !errors.As(err, &p) || p.Kind != firstline.Timeout {
		t.Error(err)
	}
}
