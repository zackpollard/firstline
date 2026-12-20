package tools

import (
	"cmp"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging"
)

func TestTickWithdrawsChangedApprovalAndOnlyItsPage(t *testing.T) {
	for _, kind := range []string{"revoked", "script", "server", "deleted", "shared", "offline"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				var out core.ToolOutcome
				switch kind {
				case "server", "deleted":
					m := e.connect("ops")
					e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: target("key")}}
					out = e.call(e.agent(), "ops__set", `{"key":"a","reason":"check"}`, domain.CallPendingApproval)
					if kind == "deleted" {
						must(t, e.s.DeleteMCPServer(bg, m.ID))
					} else {
						m.URL += "/changed"
						must(t, e.s.PutMCPServer(bg, m))
					}
				case "script":
					e.settings.mode = domain.ModeObserve
					out = e.call(e.agent(), "script_tidy", `{"runner":"web-2","reason":"check"}`, domain.CallPendingApproval)
					e.setClass("script_tidy", domain.ClassWrite)
				default:
					out = e.ask()
					if kind == "offline" {
						e.clk.Advance(2 * time.Minute)
					} else {
						must(t, e.s.RevokeRunner(bg, e.web1.ID))
					}
				}
				p := domain.Page{ID: "page", IncidentID: e.incident.ID, Status: domain.PageHeld, Urgency: domain.UrgencyNormal, CreatedAt: e.clk.Now(), UpdatedAt: e.clk.Now(), Reasons: []domain.PageReason{{Kind: domain.ReasonApproval, RefID: out.CallID}}}
				if kind == "shared" {
					p.Reasons = append(p.Reasons, domain.PageReason{Kind: domain.ReasonSeverity})
				}
				must(t, e.s.SavePage(bg, domain.Page{}, p))
				tick := func() error {
					fresh := e.fresh()
					fresh.Pager = paging.New(paging.Deps{Store: e.s, Clock: e.clk, Publisher: fresh.Publisher, Incidents: e.incidents})
					_, err := fresh.Tick(bg)
					return err
				}
				if kind == "revoked" {
					e.talk.fail = errors.New("message failed")
					if tick() == nil || e.row(out.CallID).Status != domain.CallPendingApproval {
						t.Fatal("cancellation committed without notice")
					}
					e.talk.fail = nil
				}
				must(t, tick())
				must(t, tick())
				saved, err := e.s.LatestPage(bg, p.IncidentID)
				must(t, err)
				if kind == "offline" {
					if e.row(out.CallID).Status != domain.CallPendingApproval || len(e.messages()) != 0 || saved.Status != domain.PageHeld {
						t.Fatal("a disconnected runner may return")
					}
					return
				}
				if c := e.row(out.CallID); c.Status != domain.CallCancelled || c.Ran != domain.RanNo || len(e.messages()) != 1 || !strings.Contains(e.messages()[0].Body, "withdrawn because") || e.messages()[0].RefID != out.CallID {
					t.Fatal(e.row(out.CallID), e.messages())
				}
				why := map[string]string{"server": "changed since", "deleted": "isn't connected", "script": "class changed"}
				if _, err := e.Decide(bg, e.user.ID, out.CallID, core.ApprovalDecision{Approve: true}); !isConflict(err, cmp.Or(why[kind], "runner was revoked")) {
					t.Errorf("someone who was about to approve hears %v", err)
				}
				if (saved.Status == domain.PageCancelled) != (kind != "shared") {
					t.Fatal(saved)
				}
			})
		})
	}
}

func TestStandingApprovalFollowsTheApprovedTool(t *testing.T) {
	for _, kind := range []string{"url", "headers", "class", "read tools", "deleted", "name", "script"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				m := e.connect("ops")
				e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: target("key")}}
				tool, args := "ops__set", `{"key":"a","reason":"change"}`
				if kind == "script" {
					e.settings.mode = domain.ModeObserve
					tool, args = "script_tidy", `{"runner":"web-2","reason":"change"}`
				}
				out := e.call(e.agent(), tool, args, domain.CallPendingApproval)
				e.decide(out.CallID, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
				e.tick()
				e.settled(out.CallID, domain.CallSucceeded)
				switch kind {
				case "script":
					e.setClass(tool, domain.ClassWrite)
				case "deleted":
					must(t, e.s.DeleteMCPServer(bg, m.ID))
				default:
					switch kind {
					case "url":
						m.URL += "/changed"
					case "headers":
						m.HeadersEnc = "new"
					case "class":
						m.Class = domain.ClassOperate
					case "read tools":
						m.ReadTools = []string{"list"}
					case "name":
						m.Name = "A new name"
					}
					must(t, e.s.PutMCPServer(bg, m))
				}
				if kind != "deleted" {
					want := domain.CallPendingApproval
					if kind == "name" {
						want = domain.CallSucceeded
					}
					e.call(e.agent(), tool, args, want)
				}
				for range 2 {
					_, err := e.fresh().Tick(bg)
					must(t, err)
				}
				grants, err := e.s.Grants(bg, e.incident.ID)
				must(t, err)
				entries, err := e.s.Timeline(bg, e.incident.ID, 0, 100)
				must(t, err)
				n := 0
				for _, v := range entries {
					if strings.Contains(v.Title, "Standing approval for "+tool+" ended") {
						n++
					}
				}
				if kind == "name" {
					if len(grants) != 1 || n != 0 {
						t.Fatal(grants, n)
					}
				} else if len(grants) != 0 || n != 1 {
					t.Fatal(grants, n)
				}
			})
		})
	}
}

func TestStandingApprovalOfResolvedIncidentEndsIfItReopens(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		m := e.connect("ops")
		e.external.specs = []domain.ToolSpec{{Name: "ops__set", Class: domain.ClassWrite, Schema: target("key")}}
		out := e.call(e.agent(), "ops__set", `{"key":"a","reason":"change"}`, domain.CallPendingApproval)
		e.decide(out.CallID, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)
		e.resolve()
		must(t, e.s.DeleteMCPServer(bg, m.ID))
		ended := func() int {
			_, err := e.fresh().Tick(bg)
			must(t, err)
			entries, err := e.s.Timeline(bg, e.incident.ID, 0, 100)
			must(t, err)
			n := 0
			for _, v := range entries {
				if strings.Contains(v.Title, "Standing approval for ops__set ended") {
					n++
				}
			}
			return n
		}
		if ended() != 0 {
			t.Error("an edit wrote to the timeline of an incident that's over")
		}
		e.reopen()
		if ended() != 1 {
			t.Error("the reopened incident doesn't say that the approval ended")
		}
	})
}
