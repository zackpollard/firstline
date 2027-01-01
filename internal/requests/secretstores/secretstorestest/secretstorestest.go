// Package secretstorestest is the contract that every kind of secret store has to keep.
package secretstorestest

import (
	"context"
	"io"
	"log/slog"
	"strings"

	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Problems says how a secret store breaks the contract. It's empty for a good one.
func Problems(d secretstores.Definition) []string {
	return ProblemsContext(context.Background(), d)
}

// ProblemsContext runs Problems until ctx ends.
func ProblemsContext(ctx context.Context, d secretstores.Definition) []string {
	if ctx.Err() != nil {
		return nil
	}
	var out integrationtest.Findings
	idle := &integrationtest.Server{Status: 200}
	opened, err := d.Open(idle.Runtime(nil), d.Example)
	if err != nil {
		out.Add("it refuses its own example: %v", err)
		return out
	}
	closing(opened)
	if len(idle.Sent()) > 0 {
		out.Add("opening it asks somebody, and that happens whenever the settings are saved")
		return out
	}
	for _, f := range d.Fields {
		if f.Type == "secret" && !f.Secret {
			out.Add("%s isn't marked as a secret, so everybody who can see the store could read it", f.Name)
		}
		if f.Secret && f.Type != "secret" {
			out.Add("%s is marked as a secret, so its type has to be secret for the console to hide it too", f.Name)
		}
		if f.Secret && !strings.Contains(d.Example[f.Name], integrationtest.Secret) && d.Example[f.Name] != "" {
			out.Add("the example has no %s in %s", integrationtest.Secret, f.Name)
		}
	}
	if err := d.CheckKey(d.ExampleKey); err != nil {
		out.Add("it refuses its own key: %v", err)
	}
	if d.Plain != nil && d.CheckKey(d.Plain(d.ExampleKey)) != nil {
		out.Add("the plain spelling of its key isn't one")
	}
	for _, bad := range append([]string{"", "two\nlines"}, d.NotKeys...) {
		if d.CheckKey(bad) == nil {
			out.Add("it takes %q as a key", bad)
		}
	}

	for _, call := range calls(d.ExampleKey) {
		name := call.name
		remote := false
		for _, status := range []int{0, 403, 429, 503} {
			if ctx.Err() != nil {
				return out
			}
			s := &integrationtest.Server{Status: status}
			var got string
			var err error
			said := integrationtest.Logged(func(log *slog.Logger) {
				store, openErr := d.Open(s.Runtime(log), d.Example)
				if openErr != nil {
					err = openErr
					return
				}
				defer closing(store)
				got, err = call.run(ctx, store)
			})
			if integrationtest.Holds(said) {
				out.Add("%s logs a credential or an answer", name)
			}
			if err != nil && integrationtest.Holds(err.Error()) {
				out.Add("%s has a credential or an answer in its error", name)
			}
			if name == "listing" && integrationtest.Holds(got) {
				out.Add("listing shows a value")
			}
			if len(s.Sent()) == 0 {
				break // it works on this machine
			}
			if remote = true; err == nil {
				out.Add("%s takes status %d for success", name, status)
			}
			for _, sent := range s.Sent() {
				for _, f := range d.Fields {
					if f.Type != "url" && strings.Contains(d.Example[f.Name], sent.Host) {
						out.Add("%s says where the login goes, so its type has to be url", f.Name)
					}
				}
			}
		}
		if ctx.Err() != nil {
			return out
		}
		var err error
		if !integrationtest.NoticesContext(ctx, func(ctx context.Context, s *integrationtest.Server) {
			store, openErr := d.Open(s.Runtime(nil), d.Example)
			if openErr != nil {
				err = openErr
				return
			}
			defer closing(store)
			_, err = call.run(ctx, store)
		}) {
			out.Add("%s goes on after its time is up", name)
		} else if remote && err == nil {
			out.Add("%s takes no answer for success", name)
		}
		if ctx.Err() != nil {
			return out
		}
		large := &integrationtest.Server{Status: 200, Large: true}
		if store, openErr := d.Open(large.Runtime(nil), d.Example); openErr == nil {
			defer closing(store)
			if _, err := call.run(ctx, store); err == nil && remote {
				out.Add("%s takes an answer without an end for success", name)
			}
		}
		if large.ReadTooMuch() {
			out.Add("%s reads an answer without an end, so it could use up the server's memory", name)
		}
	}
	return out
}

// call is one of the three things that a store does. What it gave comes back as a text.
type call struct {
	fn, name string
	run      func(context.Context, secretstores.Store) (string, error)
}

func calls(key string) []call {
	return []call{
		{"check", "checking", func(ctx context.Context, s secretstores.Store) (string, error) { return "", s.Check(ctx) }},
		{"list", "listing", func(ctx context.Context, s secretstores.Store) (string, error) {
			found, err := s.List(ctx)
			var said []string
			for _, f := range found {
				said = append(said, f.Key, f.Name)
			}
			return strings.Join(said, "\n"), err
		}},
		{"fetch", "fetching", func(ctx context.Context, s secretstores.Store) (string, error) { return s.Fetch(ctx, key) }},
	}
}

// closing lets go of what some stores hold on to, as whoever uses one does.
func closing(s secretstores.Store) {
	if c, ok := s.(io.Closer); ok {
		_ = c.Close()
	}
}
