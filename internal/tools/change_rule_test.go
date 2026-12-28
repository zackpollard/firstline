package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/repository/repotest"
	"github.com/zackpollard/firstline/internal/store"
)

const both = `{"title":"Both","reason":"x","checks":"x","edits":[{"path":"app.yaml","find":"/bad","replace":"/ready"},{"path":"web.yaml","find":"80","replace":"8080"}]}`

// edits is a rule that lets propose_change edit the files that match a pattern.
func edits(files string) domain.PolicyRule {
	return domain.PolicyRule{Tools: []string{propose}, Args: map[string]string{"repository": "deploy", "files": files}, Effect: domain.EffectAllow}
}

// merges answers like a workflow that merges the change, and returns a tick that talks to it.
func (e *env) merges(id *string) (tick func(), posts *atomic.Int32) {
	posts = &atomic.Int32{}
	archive := archiveResult(e.t, `{"state":"merged","commit":"0123456789012345678901234567890123456789","pull":17,"reason":"ok"}`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST":
			posts.Add(1)
			w.WriteHeader(204)
		case strings.HasSuffix(r.URL.Path, "/workflows/apply.yml/runs"):
			fmt.Fprintf(w, `{"workflow_runs":[{"id":12,"event":"workflow_dispatch","display_title":"Firstline change %s"}]}`, *id)
		case strings.HasSuffix(r.URL.Path, "/runs/12"):
			fmt.Fprint(w, `{"status":"completed"}`)
		case strings.HasSuffix(r.URL.Path, "/12/artifacts"):
			fmt.Fprint(w, `{"artifacts":[{"id":22,"name":"result"}]}`)
		default:
			_, _ = w.Write(archive)
		}
	}))
	e.t.Cleanup(server.Close)
	target, err := url.Parse(server.URL)
	must(e.t, err)
	return func() {
		svc := New(e.Deps)
		svc.actions.Transport = actionsTransport{target}
		_, err := svc.Tick(bg)
		must(e.t, err)
	}, posts
}

func (e *env) twoFiles() *repotest.Server {
	remote := setupChange(e.t, e)
	remote.Push("add", map[string]string{"web.yaml": "port: 80\n"})
	return remote
}

func TestARuleMergesAChange(t *testing.T) {
	for name, caller := range map[string]func(*env) core.ToolCaller{"responder": (*env).agent, "token": (*env).token, "person": (*env).person} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				setupChange(t, e)
				e.addToken()
				var id string
				tick, posts := e.merges(&id)
				e.rules(edits(`app\.yaml`))
				raw := proposal
				if name != "responder" {
					raw = strings.Replace(raw, "{", fmt.Sprintf(`{"incident":%d,`, e.incident.Number), 1)
				}
				out := e.call(caller(e), propose, raw, domain.CallApproved)
				id = out.CallID
				if !strings.HasPrefix(out.Output, "The rule “test” allows propose_change of deploy without asking. It starts now as call "+id) || out.IsError {
					t.Error(out.Output)
				}
				rules, err := e.s.PolicyRules(bg)
				must(t, err)
				if c := e.row(id); c.Decision != domain.EffectAllow || c.RuleID != rules[0].ID || c.DecidedBy != "" || c.DecidedAt != nil {
					t.Errorf("%+v", c)
				}
				if c, err := e.s.Change(bg, id); err != nil || c.State != "waiting" || c.ApprovedBy != "" || !strings.HasPrefix(c.Sentence, "The rule “test” allows") {
					t.Error(c.State, c.Sentence, err)
				}
				if len(e.pager.requests) != 0 {
					t.Error("somebody was paged")
				}
				if got := e.timeline(id); len(got) != 1 || !strings.Contains(got[0], "Restore probe — allowed by a rule") {
					t.Error(got)
				}

				tick()
				waitChange(t, e, id, func(c store.Change) bool { return c.State == "starting" && posts.Load() == 1 })
				for _, state := range []string{"running", "merged"} {
					e.clk.Advance(time.Minute)
					tick()
					waitChange(t, e, id, func(c store.Change) bool { return c.State == state })
				}
				e.settled(id, domain.CallSucceeded)
				if posts.Load() != 1 {
					t.Error("sent", posts.Load())
				}
				if got := fmt.Sprint(e.messages()); !strings.Contains(got, "(call "+id+") was allowed by a rule and finished.") || !strings.Contains(got, "docker_list") {
					t.Error(got)
				}
			})
		})
	}
}

// A rule that allows has to mean every file. One that asks or denies needs a single one.
func TestARuleForSomeOfTheFiles(t *testing.T) {
	deny, ask := edits(`web\.yaml`), edits(`web\.yaml`)
	deny.Effect, ask.Effect = domain.EffectDeny, domain.EffectAsk
	for name, tc := range map[string]struct {
		rules []domain.PolicyRule
		want  domain.ToolCallStatus
	}{
		"all of them":          {[]domain.PolicyRule{edits(`(app|web)\.yaml`)}, domain.CallApproved},
		"only the first":       {[]domain.PolicyRule{edits(`app\.yaml`)}, domain.CallPendingApproval},
		"only the last":        {[]domain.PolicyRule{edits(`web\.yaml`)}, domain.CallPendingApproval},
		"each in its own rule": {[]domain.PolicyRule{edits(`app\.yaml`), edits(`web\.yaml`)}, domain.CallPendingApproval},
		"any file":             {[]domain.PolicyRule{edits(`.*`)}, domain.CallPendingApproval},
		"one is denied":        {[]domain.PolicyRule{deny, edits(`(app|web)\.yaml`)}, domain.CallDenied},
		"one needs a person":   {[]domain.PolicyRule{ask, edits(`(app|web)\.yaml`)}, domain.CallPendingApproval},
		"nothing about files":  {[]domain.PolicyRule{{Tools: []string{propose}, Args: map[string]string{"repository": "deploy"}, Effect: domain.EffectAllow}}, domain.CallPendingApproval},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				remote := e.twoFiles()
				e.rules(tc.rules...)
				id := e.call(e.agent(), propose, both, tc.want).CallID
				if tc.want == domain.CallPendingApproval && !strings.HasPrefix(e.row(id).DecisionWhy, "A signed-in admin must approve this exact change.") {
					t.Error(e.row(id).DecisionWhy)
				}

				// An undo touches what the change did, whoever let that through.
				if tc.want == domain.CallDenied {
					e.rules()
					id = e.call(e.agent(), propose, both, domain.CallPendingApproval).CallID
				}
				c, patch, err := e.openChange(bg, e.row(id))
				must(t, err)
				c.State = "merged"
				must(t, e.s.MoveChange(bg, c, time.Time{}))
				e.exec(`UPDATE tool_calls SET status = 'succeeded' WHERE id = ?`, id)
				remote.Push("merge", map[string]string{"app.yaml": patch.Files["app.yaml"].After, "web.yaml": "port: 8080\n"})
				e.rules(tc.rules...)
				undo := e.call(e.agent(), propose, fmt.Sprintf(`{"title":"Revert","reason":"x","checks":"x","undo":%q}`, id), tc.want)
				var a struct{ Files []string }
				if json.Unmarshal(e.row(undo.CallID).Args, &a) != nil || strings.Join(a.Files, " ") != "app.yaml web.yaml" {
					t.Error("the undo names", a.Files)
				}
			})
		})
	}
}

// Whatever else keeps a change from merging still does.
func TestWhatARuleForChangesDoesNotGetPast(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		setupChange(t, e)
		rule := edits(`app\.yaml`)
		one := 1
		rule.MaxPerIncident = &one
		e.rules(rule)
		e.refused(e.agent(), propose, `{"title":"Revert","reason":"x","checks":"x","undo":"tcl_missing"}`, "merged change in this repository")

		over := func(id string) {
			t.Helper()
			e.exec(`UPDATE tool_calls SET status = 'cancelled' WHERE id = ?`, id)
			e.tick()
		}
		asks := func(caller core.ToolCaller, why string) {
			t.Helper()
			id := e.call(caller, propose, proposal, domain.CallPendingApproval).CallID
			if got := e.row(id).DecisionWhy; !strings.Contains(got, why) {
				t.Error(got)
			}
			over(id)
		}
		e.settings.mode = domain.ModeObserve
		asks(e.agent(), "observe mode")
		e.settings.mode = domain.ModeAssist
		id := e.call(e.agent(), propose, proposal, domain.CallApproved).CallID
		if _, err := e.Invoke(bg, e.agent(), propose, json.RawMessage(proposal)); !isConflict(err, "Restore probe") {
			t.Error("two at once:", err)
		}
		over(id)
		e.exec(`UPDATE tool_calls SET status = 'succeeded' WHERE id = ?`, id)
		asks(e.agent(), "has already been used once in this incident")
		e.resolve()
		e.call(e.person(), propose, proposal, domain.CallDenied)
	})
}

// The rule is judged again right before the workflow starts.
func TestAChangeWhoseRuleIsGone(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(e *env)
		why    string
	}{
		"deleted":          {func(e *env) { e.rules() }, "a person has to approve it now"},
		"narrower":         {func(e *env) { e.rules(edits(`web\.yaml`)) }, "a person has to approve it now"},
		"another allows":   {func(e *env) { e.rules(edits(`app.*`)) }, "the rule that allowed it doesn't any more"},
		"denied":           {func(e *env) { e.rules(domain.PolicyRule{Tools: []string{propose}, Effect: domain.EffectDeny}) }, "policy doesn't allow it any more"},
		"observing":        {func(e *env) { e.settings.mode = domain.ModeObserve }, "a person has to approve it now"},
		"the run stopped":  {func(e *env) { e.endRun(domain.RunStopped) }, "a person stopped the responder"},
		"resolved already": {func(e *env) { e.resolve() }, "the incident is resolved"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				setupChange(t, e)
				var id string
				tick, posts := e.merges(&id)
				e.rules(edits(`app\.yaml`))
				id = e.call(e.agent(), propose, proposal, domain.CallApproved).CallID
				tc.change(e)
				tick()
				e.settled(id, domain.CallCancelled)
				if c, err := e.s.Change(bg, id); err != nil || c.State != "withdrawn" || !strings.Contains(c.Sentence, tc.why) || posts.Load() != 0 {
					t.Error(c.State, c.Sentence, posts.Load(), err)
				}
			})
		})
	}
}

// A person who proposes a change hasn't approved it by that, whatever they may do elsewhere.
func TestAPersonsChangeNeedsItsRuleToo(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		setupChange(t, e)
		var id string
		tick, posts := e.merges(&id)
		raw := strings.Replace(proposal, "{", fmt.Sprintf(`{"incident":%d,`, e.incident.Number), 1)
		e.rules(edits(`app\.yaml`))
		id = e.call(e.person(), propose, raw, domain.CallApproved).CallID
		e.rules(edits(`app.*`))
		tick()
		e.settled(id, domain.CallCancelled)
		if posts.Load() != 0 {
			t.Error("it was sent")
		}
	})
}
