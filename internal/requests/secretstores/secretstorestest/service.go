package secretstorestest

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Service is a copy of what a store reads from, which has what it's asked for.
type Service struct {
	// New makes one. Each try gets its own, because some remember what they were asked.
	New func() http.Handler
	// Settings are ones that it takes, and Key is a secret that it has. Left out, they're the definition's
	// examples.
	Settings map[string]string
	Key      string
	Value    string
	// Only is check, list or fetch, for a copy that knows no more than one of them needs.
	Only string
}

// mostSteps is how many requests of one call are tried. A list can have a page for each hundred secrets, and
// they're all alike.
const mostSteps = 6

// shortest is how long a login has to be to say something when it turns up in a text.
const shortest = 8

// ServiceProblems says how a secret store breaks the contract once its service says yes. Nobody ever does in
// Problems, so a store that signs in first gets no further there than that.
func ServiceProblems(d secretstores.Definition, s Service) []string {
	return ServiceProblemsContext(context.Background(), d, s)
}

// ServiceProblemsContext runs ServiceProblems until ctx ends.
func ServiceProblemsContext(ctx context.Context, d secretstores.Definition, s Service) []string {
	var out integrationtest.Findings
	if s.Settings == nil {
		s.Settings = d.Example
	}
	if s.Key == "" {
		s.Key = d.ExampleKey
	}
	secrets := slices.DeleteFunc(append(d.Secrets(s.Settings), s.Value), func(v string) bool { return len(v) < shortest })
	for _, call := range calls(s.Key) {
		if ctx.Err() != nil {
			return out
		}
		if s.Only != "" && s.Only != call.fn {
			continue
		}
		open := func(ctx context.Context, server *integrationtest.Server, log *slog.Logger) (string, error) {
			store, err := d.Open(server.Runtime(log), s.Settings)
			if err != nil {
				return "", err
			}
			defer closing(store)
			return call.run(ctx, store)
		}
		try := func(server *integrationtest.Server) (got string, err error) {
			said := integrationtest.Logged(func(log *slog.Logger) { got, err = open(ctx, server, log) })
			if integrationtest.Holds(said, secrets...) {
				out.Add("%s logs a credential or an answer", call.name)
			}
			if err != nil && integrationtest.Holds(err.Error(), secrets...) {
				out.Add("%s has a credential or an answer in its error", call.name)
			}
			return got, err
		}
		good := &integrationtest.Server{Works: s.New(), Good: 1 << 20}
		got, err := try(good)
		sent := good.Sent()
		switch {
		case err != nil:
			out.Add("%s fails with a service that has everything: %v", call.name, err)
			continue
		case call.fn == "list" && integrationtest.Holds(got, secrets...):
			out.Add("listing shows a value")
		case call.fn == "list" && s.Only == "" && !begins(d, got, s.Key):
			out.Add("listing has neither the key that it can fetch nor how that begins")
		case call.fn == "fetch" && got != s.Value:
			out.Add("fetching returns something else than the value")
		}
		for n, step := range sent[:min(len(sent), mostSteps)] {
			if step.Method == http.MethodDelete {
				continue // it signs out, and has what it wanted by then
			}
			at := fmt.Sprintf("request %d of %d", n+1, len(sent))
			for _, status := range []int{0, 302, 403, 429, 503} {
				if ctx.Err() != nil {
					return out
				}
				if status == 403 && call.fn == "list" && n > 0 {
					continue // it may leave out a folder that the login can't see
				}
				if _, err := try(&integrationtest.Server{Works: s.New(), Good: n, Status: status}); err == nil {
					what := fmt.Sprintf("status %d", status)
					if status == 0 {
						what = "no answer"
					}
					out.Add("%s takes %s for success, at %s", call.name, what, at)
				}
			}
			if ctx.Err() != nil {
				return out
			}
			if _, err := try(&integrationtest.Server{Works: s.New(), Good: n, Breaks: true}); err == nil {
				out.Add("%s takes an answer that broke off for a whole one, at %s", call.name, at)
			}
			if ctx.Err() != nil {
				return out
			}
			large := &integrationtest.Server{Works: s.New(), Good: n, Status: 200, Large: true}
			if _, err := try(large); err == nil {
				out.Add("%s takes an answer without an end for success, at %s", call.name, at)
			}
			if large.ReadTooMuch() {
				out.Add("%s reads an answer without an end, so it could use up the server's memory, at %s", call.name, at)
			}
			if ctx.Err() != nil {
				return out
			}
			var err error
			if !integrationtest.NoticesLater(ctx, s.New(), n, func(ctx context.Context, server *integrationtest.Server) { _, err = open(ctx, server, nil) }) {
				out.Add("%s goes on after its time is up, at %s", call.name, at)
			} else if err == nil {
				out.Add("%s takes no answer for success, at %s", call.name, at)
			}
		}
	}
	return out
}

// begins says whether a list has a key, or something that it begins with.
func begins(d secretstores.Definition, listed, key string) bool {
	if d.Plain != nil {
		key = d.Plain(key)
	}
	return slices.ContainsFunc(strings.Split(listed, "\n"), func(k string) bool { return k != "" && strings.HasPrefix(key, k) })
}
