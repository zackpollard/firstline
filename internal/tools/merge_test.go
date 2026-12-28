package tools

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/store"
)

func (e *env) merging() {
	svc := incident.New(incident.Deps{Store: e.s, Publisher: e.Publisher, Clock: e.clk, Settings: e.settings})
	svc.OnMerge = func(ctx context.Context, a, b domain.Incident, _ string) (func(context.Context) error, error) {
		return nil, e.WithdrawMerged(ctx, a, b)
	}
	e.Incidents = svc
}

func TestMergeTool(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.merging()
		other := e.addIncident("Uploads")
		const args = `{"other":2,"reason":"same disk"}`
		_, err := e.Incidents.SetOwner(bg, e.person().Actor, other.ID, domain.OwnerUser, e.user.ID)
		must(t, err)
		if out := e.call(e.agent(), "merge_incidents", args, domain.CallFailed); !strings.Contains(out.Output, "Ada leads #2. Ask them.") {
			t.Fatal(out)
		}
		_, err = e.Incidents.SetOwner(bg, e.person().Actor, other.ID, domain.OwnerNone, "")
		must(t, err)
		must(t, e.s.TouchReplica(bg, "other", "old"))
		if out := e.call(e.agent(), "merge_incidents", args, domain.CallFailed); !strings.Contains(out.Output, "Try merging again later.") {
			t.Fatal(out)
		}
		e.later(time.Minute)
		if out := e.call(e.agent(), "merge_incidents", args, domain.CallSucceeded); !strings.Contains(out.Output, "into #1") {
			t.Fatal(out)
		}
		if i := e.current(); !i.Status.Open() || len(i.MergedFrom) != 1 || i.MergedFrom[0].ID != other.ID {
			t.Fatal(i)
		}
		e.rules(domain.PolicyRule{Tools: []string{"merge_incidents"}, Effect: domain.EffectDeny})
		e.addIncident("Other")
		e.call(e.agent(), "merge_incidents", `{"other":3,"reason":"same disk"}`, domain.CallDenied)
	})
}

func TestMergeFromNewerRun(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.merging()
		k := e.incident
		e.incident = e.addIncident("Uploads")
		e.startRun()
		denied := e.ask()
		read := domain.ToolCall{IncidentID: &e.incident.ID, Class: domain.ClassRead, Tool: "inspect", Args: []byte("{}"), StartedAt: new(e.clk.Now()), Status: domain.CallRunning}
		must(t, e.s.InsertToolCall(bg, &read))
		c := domain.ToolCall{IncidentID: &e.incident.ID, Class: domain.ClassOperate, Tool: "restart", Args: []byte("{}"), StartedAt: new(e.clk.Now()), FinishedAt: new(e.clk.Now()), Status: domain.CallSucceeded}
		must(t, e.s.InsertToolCall(bg, &c))
		e.later(time.Second)
		must(t, e.s.InsertToolCall(bg, &domain.ToolCall{IncidentID: &e.incident.ID, Class: domain.ClassPlatform, Tool: "add_note", Args: []byte(`{"action_failed":true}`), Status: domain.CallSucceeded}))
		must(t, e.s.InsertGrant(bg, &domain.Grant{IncidentID: e.incident.ID, Tool: "restart", CreatedBy: e.user.ID}))
		out := e.call(e.agent(), "merge_incidents", `{"other":1,"reason":"same disk"}`, domain.CallSucceeded)
		if !strings.Contains(out.Output, "into #1") || !strings.Contains(out.Output, "End your turn") {
			t.Fatal(out)
		}
		if e.row(denied.CallID).Status != domain.CallCancelled {
			t.Fatal("approval is still open")
		}
		current, err := e.s.Incident(bg, k.ID)
		must(t, err)
		failed, err := e.s.JustFailed(bg, current, c)
		must(t, err)
		if !failed {
			t.Fatal("forgot previous attempt")
		}
		grants, err := e.s.Grants(bg, k.ID)
		must(t, err)
		if len(grants) != 0 {
			t.Fatal(grants)
		}
		if _, err = e.Invoke(bg, e.agent(), "set_summary", json.RawMessage(`{"summary":"again"}`)); !errors.Is(err, domain.ErrConflict) {
			t.Fatal(err)
		}
		_, _, err = e.finish(bg, read, succeeded("Done", true))
		must(t, err)
		if row := e.row(read.ID); row.Status != domain.CallSucceeded || *row.IncidentID != e.incident.ID {
			t.Fatal(row)
		}
		tail, err := e.s.TimelineTail(bg, k.ID, 1)
		must(t, err)
		if len(tail) != 1 || !strings.Contains(string(tail[0].Data), read.ID) {
			t.Fatal("the keeper didn't hear about the late result")
		}
	})
}

func TestMergeAgainstToolCall(t *testing.T) {
	racing(t, func(t *testing.T, e *env) {
		k := e.addIncident("Disk")
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		must(t, e.s.Tx(ctx, func(ctx context.Context) error {
			if err := e.s.LockToolCalls(ctx, e.incident.ID); err != nil {
				return err
			}
			go func() {
				_, err := e.Invoke(t.Context(), e.agent(), "set_summary", json.RawMessage(`{"summary":"too late"}`))
				done <- err
			}()
			time.Sleep(50 * time.Millisecond)
			_, err := e.Incidents.Merge(ctx, e.person().Actor, e.incident.ID, k.ID, "same cause")
			return err
		}))
		if err := <-done; !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "merged into #2") {
			t.Fatal(err)
		}
		if e.current().Summary != "" {
			t.Fatal("edited after merge")
		}
	})
}

func (e *env) restartFor(id, container string) domain.ToolCall {
	e.t.Helper()
	now := e.clk.Now()
	c := domain.ToolCall{IncidentID: &id, Tool: "docker_restart", Class: domain.ClassOperate, Status: domain.CallSucceeded,
		Args: []byte(`{"container":"` + container + `"}`), StartedAt: &now, FinishedAt: &now}
	must(e.t, e.s.InsertToolCall(bg, &c))
	return c
}

func TestMergeFailureReport(t *testing.T) {
	for _, mode := range []string{"before", "after"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.merging()
				a := e.addIncident("Uploads")
				var photos domain.ToolCall
				if mode == "after" {
					photos = e.restartFor(e.incident.ID, "photos")
					e.later(time.Minute)
				}
				uploads := e.restartFor(a.ID, "uploads")
				if mode == "before" {
					e.later(time.Minute)
					photos = e.restartFor(e.incident.ID, "photos")
					e.later(time.Minute)
					must(t, e.s.InsertToolCall(bg, &domain.ToolCall{IncidentID: &a.ID, Class: domain.ClassPlatform, Tool: "add_note", Args: []byte(`{"action_failed":true}`), Status: domain.CallSucceeded}))
				}
				by := e.person().Actor
				k, err := e.Incidents.Merge(bg, by, a.ID, e.incident.ID, "same")
				must(t, err)
				if mode == "after" {
					e.stillDown()
				}
				check := func(i domain.Incident, call domain.ToolCall, wantFailed bool) {
					t.Helper()
					attempts, err := e.s.Attempts(bg, i)
					must(t, err)
					if !slices.ContainsFunc(attempts, func(v store.Attempt) bool {
						return v.CallID == call.ID && (v.Outcome == "didn't help") == wantFailed
					}) {
						t.Fatal(call.ID, attempts)
					}
					failed, err := e.s.JustFailed(bg, i, call)
					must(t, err)
					wantApproval := wantFailed && (mode == "after" || len(attempts) == 1)
					if failed != wantApproval {
						t.Fatalf("JustFailed for %s = %v, want %v", call.ID, failed, wantApproval)
					}
				}
				check(*k, uploads, true)
				check(*k, photos, false)
				separated, err := e.Incidents.Separate(bg, by, a.ID, "different")
				must(t, err)
				check(*separated, uploads, true)
				check(e.current(), photos, false)
				e.later(time.Minute)
				k, err = e.Incidents.Merge(bg, by, a.ID, k.ID, "same after all")
				must(t, err)
				check(*k, uploads, true)
				check(*k, photos, false)
			})
		})
	}
}

// A report that waited for approval is still about what had run when it was made.
func TestMergeLateFailureReport(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.merging()
		e.rules(domain.PolicyRule{Tools: []string{"add_note"}, Effect: domain.EffectAsk})
		a := e.addIncident("Uploads")
		e.restartFor(a.ID, "mail")
		e.later(time.Minute)
		photos := e.restartFor(e.incident.ID, "photos")
		e.later(domain.SettleTime)
		out := e.call(e.agent(), "add_note", `{"title":"Still down","action_failed":true}`, domain.CallPendingApproval)
		e.later(time.Minute)
		e.restartFor(a.ID, "uploads")
		k, err := e.Incidents.Merge(bg, e.person().Actor, a.ID, e.incident.ID, "same")
		must(t, err)
		e.later(domain.SettleTime)
		e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"photos"}`, domain.CallSucceeded)
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)
		attempts, err := e.s.Attempts(bg, *k)
		must(t, err)
		if len(attempts) != 3 {
			t.Fatal(attempts)
		}
		for _, v := range attempts {
			if (v.Outcome == "didn't help") != (v.CallID == photos.ID) {
				t.Errorf("%s: %s", v.Action, v.Outcome)
			}
		}
	})
}

func TestMergeReviewOfSourceAction(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.merging()
		a := e.addIncident("Uploads")
		e.restartFor(a.ID, "uploads")
		by := e.agent().Actor
		k, err := e.Incidents.Merge(bg, by, a.ID, e.incident.ID, "same")
		must(t, err)
		_, err = e.Incidents.SetPostmortem(bg, by, k.ID, "Disk replaced.", false)
		must(t, err)
		_, err = e.Incidents.SetStatus(bg, by, k.ID, core.StatusChange{To: domain.IncidentResolved})
		must(t, err)
		list, err := e.s.Unreviewed(bg)
		must(t, err)
		if len(list) != 1 || list[0] != k.ID {
			t.Fatal(list)
		}
	})
}

func TestMergePracticeAttempt(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.merging()
		a := e.addIncident("Uploads")
		by := e.person().Actor
		_, err := e.Incidents.Note(bg, by, a.ID, core.TimelineNote{Kind: domain.TimelineNote, Data: map[string]any{"practice": true}})
		must(t, err)
		e.restartFor(a.ID, "uploads")
		_, err = e.Incidents.SetStatus(bg, by, a.ID, core.StatusChange{To: domain.IncidentResolved})
		must(t, err)
		e.later(time.Minute)
		_, err = e.Incidents.Reopen(bg, by, a.ID, "real failure")
		must(t, err)
		k, err := e.Incidents.Merge(bg, by, a.ID, e.incident.ID, "same")
		must(t, err)
		got, err := e.s.Attempts(bg, *k)
		must(t, err)
		if len(got) != 1 || !got[0].Practice {
			t.Fatal(got)
		}
	})
}

func TestMergeApprovalAfterSeparation(t *testing.T) {
	for _, mode := range []string{"approved before", "approved after"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				e.merging()
				e.rules(domain.PolicyRule{Tools: []string{"merge_incidents"}, Effect: domain.EffectAsk})
				other := e.addIncident("Uploads")
				e.later(time.Second)
				out := e.call(e.agent(), "merge_incidents", `{"other":2,"reason":"same disk"}`, domain.CallPendingApproval)
				if mode == "approved before" {
					e.decide(out.CallID, core.ApprovalDecision{Approve: true})
				}
				e.later(time.Second)
				by := e.person().Actor
				_, err := e.Incidents.Merge(bg, by, other.ID, e.incident.ID, "same")
				must(t, err)
				e.later(time.Second)
				_, err = e.Incidents.Separate(bg, by, other.ID, "no, different")
				must(t, err)
				e.later(time.Second)
				if mode == "approved after" {
					e.decide(out.CallID, core.ApprovalDecision{Approve: true})
				}
				e.tick()
				row := e.settled(out.CallID, domain.CallFailed)
				wants(t, row.Output, "#2 was reopened after this request.")
				i, err := e.s.Incident(bg, other.ID)
				must(t, err)
				if i.MergedInto != nil {
					t.Fatal("approval undid the separation")
				}
			})
		})
	}
}

func TestMergeDoesNotConfirmFailure(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.merging()
		e.failing("Photos")
		k := e.incident
		e.incident = e.addIncident("Uploads")
		a := e.incident
		e.failing("Uploads")
		e.incident = k
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		e.later(time.Minute)
		e.call(e.agent(), "docker_restart", restart, domain.CallSucceeded)
		e.later(domain.SettleTime)
		_, err := e.Incidents.Merge(bg, e.agent().Actor, a.ID, k.ID, "same")
		must(t, err)
		out := e.call(e.agent(), "add_note", `{"title":"Still down","action_failed":true}`, domain.CallFailed)
		wants(t, out.Output, "No check that this was about has reported")
		e.stillDown()
	})
}
