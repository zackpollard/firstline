package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// The only repository can be left out, and a rule about it still has to apply.
func TestTheOnlyRepositoryIsNamedBeforePolicy(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.repository(domain.Repository{Name: "ops"})
		const want = `{"path":"app.yaml","repository":"ops"}`
		e.call(e.agent(), "repo_read", `{"path":"app.yaml"}`, domain.CallSucceeded)
		if got := e.repos.seen(); !slices.Equal(got, []string{"repo_read " + want}) {
			t.Fatal(got)
		}
		for effect, status := range map[domain.Effect]domain.ToolCallStatus{domain.EffectDeny: domain.CallDenied, domain.EffectAsk: domain.CallPendingApproval} {
			e.rules(domain.PolicyRule{Tools: []string{"repo_*"}, Args: map[string]string{"repository": "ops"}, Effect: effect})
			for _, caller := range []core.ToolCaller{e.agent(), {Actor: e.token().Actor, IncidentID: e.incident.ID}} {
				for _, args := range []string{`{"path":"app.yaml"}`, want} {
					out := e.call(caller, "repo_read", args, status)
					if got := string(e.row(out.CallID).Args); got != want {
						t.Errorf("%s is recorded as %s", args, got)
					}
					if d, err := e.Preview(bg, caller, "repo_read", json.RawMessage(args)); err != nil || d.Effect != effect {
						t.Errorf("preview of %s: %+v %v", args, d, err)
					}
				}
			}
		}
		if n := len(e.calls()); n != 6 { // the four that ask are one request
			t.Errorf("%d calls", n)
		}
		e.repository(domain.Repository{Name: "web"})
		e.refused(e.agent(), "repo_read", `{"path":"app.yaml"}`, "repository")
	})
}

var repositoryEdits = map[string]struct {
	edit func(e *env, v domain.Repository)
	why  string // empty when what can be read stays the same
}{
	"url":        {func(e *env, v domain.Repository) { v.URL += "-other"; e.repository(v) }, "changed since"},
	"branch":     {func(e *env, v domain.Repository) { v.Branch = "next"; e.repository(v) }, "changed since"},
	"credential": {func(e *env, v domain.Repository) { v.CredentialEnc = "other"; e.repository(v) }, "changed since"},
	"hidden":     {func(e *env, v domain.Repository) { v.Hidden = []string{"private"}; e.repository(v) }, "changed since"},
	"replaced": {func(e *env, v domain.Repository) {
		must(e.t, e.s.DeleteRepository(bg, v.ID))
		v.ID = "repo_new"
		e.repository(v)
	}, "changed since"},
	"swapped": {func(e *env, v domain.Repository) {
		name := v.Name
		v.Name = "old"
		e.repository(v)
		e.repository(domain.Repository{Name: name})
	}, "changed since"},
	"removed":     {func(e *env, v domain.Repository) { must(e.t, e.s.DeleteRepository(bg, v.ID)) }, "isn't connected any more"},
	"description": {func(e *env, v domain.Repository) { v.Description, v.Managed = "Read this first", true; e.repository(v) }, ""},
	"another one": {func(e *env, _ domain.Repository) { e.repository(domain.Repository{Name: "web"}) }, ""},
}

func TestApprovalIsForTheRepositoryTheApproverSaw(t *testing.T) {
	for name, tc := range repositoryEdits {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.repository(domain.Repository{Name: "docs"})
				ops := e.repository(domain.Repository{Name: "ops"})
				e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
				ask := func(path string) string {
					return e.call(e.agent(), "repo_read", `{"path":"`+path+`","repository":"ops"}`, domain.CallPendingApproval).CallID
				}
				approved, late, again, forgotten := ask("a"), ask("b"), ask("c"), ask("d")
				e.decide(approved, core.ApprovalDecision{Approve: true})
				tc.edit(e, ops)
				_, err := e.Decide(bg, e.user.ID, late, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
				if tc.why == "" {
					must(t, err)
					e.tick()
					e.settled(approved, domain.CallSucceeded)
					e.settled(late, domain.CallSucceeded)
					if e.row(forgotten).Status != domain.CallPendingApproval || ask("c") != again {
						t.Error("a request was dropped, and nothing about it changed")
					}
					return
				}
				if !isConflict(err, tc.why) {
					t.Errorf("got %v, want %q", err, tc.why)
				}
				if grants, _ := e.s.Grants(bg, e.incident.ID); len(grants) != 0 {
					t.Error("a refused approval left a grant")
				}
				if name != "removed" && ask("c") == again {
					t.Error("it waits for an approval nobody can give")
				}
				e.tick()
				if c := e.settled(approved, domain.CallCancelled); !strings.Contains(c.Output, tc.why) || len(e.repos.seen()) != 0 {
					t.Errorf("%+v", c)
				}
				if c := e.row(forgotten); c.Status != domain.CallCancelled || c.Ran != domain.RanNo {
					t.Errorf("%+v", c)
				}
			})
		})
	}
}

func TestStandingApprovalFollowsTheRepository(t *testing.T) {
	for name, tc := range repositoryEdits {
		for _, pattern := range []string{"", "ops|docs", ".*"} {
			t.Run(name+" "+pattern, func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					e.repository(domain.Repository{Name: "docs"})
					ops := e.repository(domain.Repository{Name: "ops"})
					e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
					grant, first, args := map[string]string{}, `{"repository":"ops"}`, `{"repository":"ops"}`
					if pattern != "" { // approved for one repository, and wide enough for the one that changes
						grant["repository"], first = pattern, `{"repository":"docs"}`
					}
					out := e.call(e.agent(), "repo_log", first, domain.CallPendingApproval)
					e.decide(out.CallID, core.ApprovalDecision{Approve: true, Grant: &grant})
					e.tick()
					e.settled(out.CallID, domain.CallSucceeded)
					e.call(e.agent(), "repo_log", args, domain.CallSucceeded)
					tc.edit(e, ops)
					ended := tc.why != "" || name == "another one" && pattern == ".*"
					if name != "removed" {
						want := domain.CallSucceeded
						if ended {
							want = domain.CallPendingApproval
						}
						e.call(e.agent(), "repo_log", args, want)
					}
					e.tick()
					e.tick()
					grants, err := e.s.Grants(bg, e.incident.ID)
					must(t, err)
					entries, err := e.s.Timeline(bg, e.incident.ID, 0, 100)
					must(t, err)
					n := 0
					for _, v := range entries {
						if strings.Contains(v.Title, "Standing approval for repo_log ended because") {
							n++
						}
					}
					if ended != (n == 1) || ended != (len(grants) == 0) {
						t.Error(grants, n)
					}
				})
			})
		}
	}
}

// An edit can land after the last check of an approval and before its grant is saved.
func TestAGrantIsOnlyBoundToWhatWasApproved(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ops := e.repository(domain.Repository{Name: "ops"})
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		call := e.row(e.call(e.agent(), "repo_log", "{}", domain.CallPendingApproval).CallID)
		grant := domain.Grant{IncidentID: e.incident.ID, Tool: call.Tool, Args: map[string]string{"repository": ".*"}, CreatedBy: e.user.ID}
		must(t, e.s.InsertGrant(bg, &grant))
		must(t, e.s.BindGrant(bg, grant, call))
		ops.Branch = "next"
		e.repository(ops)
		if err := e.s.BindGrant(bg, grant, call); !errors.Is(err, domain.ErrConflict) {
			t.Error(err)
		}
	})
}

// Policy looks at the grant first, and an edit can land before the call is tied to its settings.
func TestAStandingApprovalOnlyLetsThroughWhatItCovers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		ops := e.repository(domain.Repository{Name: "ops"})
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		first := e.call(e.agent(), "repo_log", "{}", domain.CallPendingApproval).CallID
		e.decide(first, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
		e.tick()
		e.settled(first, domain.CallSucceeded)
		call := e.row(e.call(e.agent(), "repo_log", "{}", domain.CallSucceeded).CallID)
		must(t, e.s.BindRepository(bg, call))
		ops.Branch = "next"
		e.repository(ops)
		var invalid *domain.InvalidError
		if err := e.s.BindRepository(bg, call); !errors.As(err, &invalid) || invalid.Field != "repository" {
			t.Error(err)
		}
	})
}

// The checks are over by then, but the read looks the repository up by its name again.
func TestAnEditRightBeforeTheRead(t *testing.T) {
	for name, tc := range repositoryEdits {
		if tc.why == "" {
			continue
		}
		for _, standing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, standing %t", name, standing), func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					ops := e.repository(domain.Repository{Name: "ops"})
					e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
					callID := e.call(e.agent(), "repo_log", "{}", domain.CallPendingApproval).CallID
					if standing {
						e.decide(callID, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
						e.tick()
						e.settled(callID, domain.CallSucceeded)
					}
					e.repos.edit = func() { tc.edit(e, ops) }
					if standing {
						callID = e.call(e.agent(), "repo_log", "{}", domain.CallFailed).CallID
					} else {
						e.decide(callID, core.ApprovalDecision{Approve: true})
						e.tick()
					}
					if c := e.settled(callID, domain.CallFailed); c.Ran != domain.RanNo || !strings.Contains(c.Output, tc.why) {
						t.Errorf("ran: %s, %s", c.Ran, c.Output)
					}
				})
			})
		}
	}
}
