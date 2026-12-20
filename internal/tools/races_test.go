package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/status"
)

// racing is each with the real incident service, on the database where transactions overlap.
func racing(t *testing.T, fn func(t *testing.T, e *env)) {
	t.Helper()
	each(t, func(t *testing.T, e *env) {
		if !e.s.Replicated() {
			t.Skip("SQLite transactions don't overlap")
		}
		e.Incidents = incident.New(incident.Deps{Store: e.s, Publisher: e.Publisher, Settings: e.settings, Clock: e.clk, Log: e.Log,
			Projector: status.New(status.Deps{Store: e.s, Publisher: e.Publisher, Settings: e.settings, Clock: e.clk})})
		e.change(func(i *domain.Incident) { i.Public = true })
		fn(t, e)
	})
}

// during starts a call while a transaction is open, and returns how it ended once that
// committed. The pause is for the call to get as far as the transaction lets it.
func (e *env) during(tool, args string, before, after func(ctx context.Context) error) core.ToolOutcome {
	e.t.Helper()
	type ended struct {
		core.ToolOutcome
		err error
	}
	result := make(chan ended, 1)
	must(e.t, e.s.Tx(bg, func(ctx context.Context) error {
		if err := before(ctx); err != nil {
			return err
		}
		go func() {
			out, err := e.Invoke(bg, e.agent(), tool, json.RawMessage(args))
			result <- ended{out, err}
		}()
		time.Sleep(200 * time.Millisecond)
		return after(ctx)
	}))
	r := <-result
	must(e.t, r.err)
	return r.ToolOutcome
}

// The correlator takes the checks and then the incident, and so does resolving. When a
// check joins in between, the order can still be lost. Then Postgres ends one of the two,
// and the call has to try again.
func TestResolvingWhileTheCorrelatorWorks(t *testing.T) {
	checks := func(e *env) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := e.s.IncidentChecksForChange(ctx, e.incident.ID, nil)
			return err
		}
	}
	incident := func(e *env) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := e.s.IncidentForChange(ctx, e.incident.ID)
			return err
		}
	}
	for name, locks := range map[string][2]func(*env) func(context.Context) error{
		"in order": {checks, incident}, "out of order": {incident, checks},
	} {
		t.Run(name, func(t *testing.T) {
			racing(t, func(t *testing.T, e *env) {
				src := &domain.Source{Kind: domain.SourceKuma, Name: "Kuma"}
				must(t, e.s.CreateSource(bg, src, "hash"))
				check := &domain.Check{SourceID: src.ID, ExternalKey: "1", Name: "Photos web", State: domain.CheckOK, StateSince: e.clk.Now(), LastSeenAt: e.clk.Now()}
				must(t, e.s.CreateCheck(bg, check))
				must(t, e.s.LinkCheck(bg, check.ID, e.incident.ID))
				must(t, e.s.JoinIncidentCheck(bg, e.incident.ID, check.ID))
				out := e.during("resolve_incident", `{"summary":"Replaced the disk.","public_update":"All good."}`, locks[0](e), locks[1](e))
				if i := e.current(); out.Status != domain.CallSucceeded || i.Status != domain.IncidentResolved || i.Summary != "Replaced the disk." {
					t.Fatalf("%+v", out)
				}
			})
		})
	}
}

// Whether the incident is open has to hold until the call commits, not only when it starts.
func TestNothingIsAddedOnceSomebodyResolvedIt(t *testing.T) {
	for tool, args := range map[string]string{
		"resolve_incident": `{"summary":"Second.","public_update":"All good, again."}`,
		"post_update":      `{"body":"Still looking."}`,
	} {
		t.Run(tool, func(t *testing.T) {
			racing(t, func(t *testing.T, e *env) {
				out := e.during(tool, args,
					func(ctx context.Context) error {
						_, err := e.Incidents.SetStatus(ctx, domain.UserActor(e.user.ID), e.incident.ID, core.StatusChange{To: domain.IncidentResolved, PublicBody: "All good."})
						return err
					},
					func(context.Context) error { return nil })
				if out.Status != domain.CallFailed || !strings.Contains(out.Output, "Incident 1 is resolved") {
					t.Errorf("%+v", out)
				}
				updates, err := e.s.IncidentUpdates(bg, e.incident.ID)
				must(t, err)
				if len(updates) != 1 || e.current().Summary != "" {
					t.Errorf("the public got %+v", updates)
				}
			})
		})
	}
}
