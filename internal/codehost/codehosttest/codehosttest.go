// Package codehosttest is the contract that every kind of code host has to keep.
package codehosttest

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
)

const answer = "it has a credential or an answer in what it says"

// Problems says how a code host breaks the contract. It's empty for a good one.
func Problems(d codehost.Definition) []string {
	var out integrationtest.Findings
	web, err := d.Address(d.Example.Address)
	if err != nil {
		out.Add("it refuses its own example: %v", err)
		return out
	}
	if !strings.HasPrefix(web, "https://") || strings.HasSuffix(web, "/") {
		out.Add("the address for people is %s, and links are made by adding to it", web)
	}
	if again, err := d.Address(web); err != nil || again != web {
		out.Add("it doesn't take the address that it made")
	}
	for _, bad := range append([]string{"", "%", "https://"}, d.Example.NotAddresses...) {
		if _, err := d.Address(bad); err == nil {
			out.Add("it takes %q as an address", bad)
		} else if err.Error() == "" {
			out.Add("it doesn't say what kind of address to use")
		}
	}
	if err := d.Workflow(d.Example.Workflow); err != nil {
		out.Add("it refuses its own workflow: %v", err)
	}
	for _, bad := range append([]string{""}, d.Example.NotWorkflows...) {
		if d.Workflow(bad) == nil {
			out.Add("it takes %q as a workflow", bad)
		}
	}

	access := func(s *integrationtest.Server) codehost.Access {
		a := codehost.Access{Download: s}
		if d.Has("token") || d.Has("app") {
			a.Token = integrationtest.Secret
		}
		return a
	}
	change := codehost.Change{ID: "chg_1", Title: "Raise the limit", Reason: "It's too low.", Base: strings.Repeat("a", 40), Link: "https://firstline.invalid/app/incidents/9", Branch: "main", Diff: "+hello"}
	safe := func(texts ...string) {
		if integrationtest.Holds(strings.Join(texts, "\n")) {
			out.Add("%s", answer)
		}
	}
	for _, status := range []int{0, 403, 429, 503} {
		s := &integrationtest.Server{Status: status}
		said := integrationtest.Logged(func(log *slog.Logger) {
			host, err := d.Open(s.Runtime(log), web, d.Example.Workflow, access(s))
			if err != nil {
				out.Add("it doesn't open: %v", err)
				return
			}
			if !strings.HasPrefix(host.RunURL(1), web+"/") || !strings.HasPrefix(host.PullURL(2), web+"/") || host.RunURL(1) == host.RunURL(2) {
				out.Add("its links aren't below %s, or are all the same", web)
			}
			if host.Started() == "" {
				out.Add("it doesn't say that a run started")
			}
			body, err := host.Prepare(change)
			if err != nil {
				out.Add("it can't prepare a small change: %v", err)
				return
			}
			safe(string(body))
			run, refusal := host.Start(context.Background(), body)
			safe(refusal)
			if len(s.Sent()) == 0 {
				return // it works on this machine
			}
			if run != 0 {
				out.Add("it takes status %d for a run", status)
			}
			if refused := status == 403 || status == 429; refused && refusal == "" {
				out.Add("status %d doesn't count as refused, so Firstline looks for a run that never was", status)
			} else if !refused && refusal != "" {
				out.Add("status %d counts as refused, though the run may have started", status)
			}
			if status == 429 && host.RetryAt().IsZero() {
				out.Add("it loses when to try again after a rate limit")
			}
			runs, problem := host.Find(context.Background(), "main", change.ID, time.Now())
			result, failed := host.Follow(context.Background(), host.RunURL(1))
			safe(problem, failed, string(result))
			if len(runs) > 0 || result != nil {
				out.Add("it takes status %d for an outcome", status)
			}
			if status != 403 && problem+failed != "" {
				out.Add("status %d counts as the end, though asking again can help", status)
			}
		})
		if integrationtest.Holds(said) {
			out.Add("it logs a credential or an answer")
		}
	}
	for name, ask := range map[string]func(context.Context, codehost.Host) (bool, string){
		"starting": func(ctx context.Context, h codehost.Host) (bool, string) {
			body, _ := h.Prepare(change)
			run, refusal := h.Start(ctx, body)
			return run != 0, refusal
		},
		"finding": func(ctx context.Context, h codehost.Host) (bool, string) {
			runs, problem := h.Find(ctx, "main", change.ID, time.Now())
			return len(runs) > 0, problem
		},
		"following": func(ctx context.Context, h codehost.Host) (bool, string) {
			result, problem := h.Follow(ctx, h.RunURL(1))
			return result != nil, problem
		},
	} {
		var got bool
		var problem string
		remote := false
		if !integrationtest.Notices(func(ctx context.Context, s *integrationtest.Server) {
			if host, err := d.Open(s.Runtime(nil), web, d.Example.Workflow, access(s)); err == nil {
				got, problem = ask(ctx, host)
				remote = len(s.Sent()) > 0
			}
		}) {
			out.Add("%s goes on after its time is up", name)
		} else if remote && (got || problem != "") {
			out.Add("%s takes no answer for an outcome", name)
		}
	}
	return out
}
