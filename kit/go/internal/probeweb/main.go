// The adapter for libraries, for the test of the kit's modules in internal/plugin/kits.
package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	fl "github.com/zackpollard/firstline/kit/go"
	"github.com/zackpollard/firstline/kit/go/web"
)

func get(client *http.Client, address string, change func(*http.Request)) (any, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	change(req)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	text, err := io.ReadAll(res.Body)
	return string(text), err
}

type ring struct{}

// Send is what a library does that signs in by itself.
func (ring) Send(c *fl.Call, p fl.Page) (fl.Sent, error) {
	ctx := web.Delivers(context.Background(), fl.AnyOK, func(r *http.Request) bool { return r.URL.Path == "/ring" })
	for _, path := range []string{"/login", "/ring"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Text("server")+path, strings.NewReader(p.Text))
		if err != nil {
			return fl.Sent{}, err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return fl.Sent{}, err
		}
		_ = res.Body.Close()
	}
	return fl.Sent{}, nil
}

func main() {}

func init() {
	same := func(*http.Request) {}
	fl.ProvideChannel("ring", ring{})
	tool := func(do func(c *fl.Call, server string) (any, error)) fl.Tool {
		return func(c *fl.Call, _ json.RawMessage) (any, error) { return do(c, c.Text("server")) }
	}
	fl.ProvideTools("doors", func(*fl.Call) error { return nil }, map[string]fl.Tool{
		"get": tool(func(_ *fl.Call, server string) (any, error) { return get(http.DefaultClient, server+"/me", same) }),
		"timeout": tool(func(_ *fl.Call, server string) (any, error) {
			return get(&http.Client{Timeout: time.Minute}, server+"/me", same)
		}),
		"away": tool(func(_ *fl.Call, server string) (any, error) { return get(http.DefaultClient, server+"/away", same) }),
		"copy": tool(func(_ *fl.Call, server string) (any, error) { return get(copied(), server+"/me", same) }),
		"own": tool(func(_ *fl.Call, server string) (any, error) {
			return get(&http.Client{Transport: &http.Transport{}}, server+"/me", same)
		}),
		"given": tool(func(_ *fl.Call, server string) (any, error) {
			return get(&http.Client{Transport: web.Transport{}}, server+"/me", same)
		}),
		"redirect": tool(func(_ *fl.Call, server string) (any, error) { return get(http.DefaultClient, server+"/moved", same) }),
		"cookies": tool(func(_ *fl.Call, server string) (any, error) {
			res, err := http.Get(server + "/cookies") //nolint:noctx // libraries do this too
			if err != nil {
				return nil, err
			}
			defer res.Body.Close()
			var names []string
			for _, c := range res.Cookies() {
				names = append(names, c.Name+"="+c.Value)
			}
			return names, nil
		}),
		// What a library sets for the connection, a login and a # in the address: Go doesn't send these as they are.
		"habits": tool(func(_ *fl.Call, server string) (any, error) {
			return get(http.DefaultClient, server+"/headers#top", func(r *http.Request) {
				r.URL.User = url.UserPassword("a", "b")
				r.Header.Set("Accept-Encoding", "identity")
				r.Header.Set("Connection", "close")
				r.Header["content-length"] = []string{"0"}
				r.Header.Add("X-Way", "up")
				r.Header.Add("X-Way", "down")
			})
		}),
	})
}
