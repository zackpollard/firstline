package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/policy"
)

// suggestion is what the responder sends, with some of it replaced.
func suggestion(changes string) string {
	args := map[string]any{"name": "Pool status", "tools": []string{"run_command"}, "hosts": []string{"*"}, "args": map[string]any{"command": "zpool status {name}"},
		"needed": "The state of one pool.", "also": "The same look at any pool.", "why": "Every disk alert starts with it."}
	var other map[string]any
	if err := json.Unmarshal([]byte(changes), &other); err != nil {
		panic(err)
	}
	for k, v := range other {
		if v == nil {
			delete(args, k)
		} else {
			args[k] = v
		}
	}
	raw, _ := json.Marshal(args)
	return string(raw)
}

const pool = `{"runner":"web-1","command":"zpool status tank","expected":"Its state.","seconds":5,"reason":"A disk alert"}`

func (e *env) grace() *domain.User {
	e.t.Helper()
	u := &domain.User{Email: "grace@example.com", Name: "Grace", Role: domain.RoleAdmin}
	must(e.t, e.s.PutUser(bg, u))
	return u
}

// asked has a person say yes or no to a call that needs one.
func (e *env) asked(tool, args string, approve bool) string {
	e.t.Helper()
	id := e.call(e.agent(), tool, args, domain.CallPendingApproval).CallID
	e.decide(id, core.ApprovalDecision{Approve: approve})
	if approve {
		e.tick()
		e.settled(id, domain.CallSucceeded)
	}
	return id
}

func (e *env) suggests(args string) core.SuggestedRule {
	e.t.Helper()
	id := e.call(e.agent(), domain.SuggestRule, args, domain.CallSucceeded).CallID
	return e.shown(id)
}

func (e *env) shown(id string) core.SuggestedRule {
	e.t.Helper()
	list, err := e.Suggestions(bg, core.SuggestionQuery{})
	must(e.t, err)
	i := slices.IndexFunc(list, func(v core.SuggestedRule) bool { return v.ID == id })
	if i < 0 {
		e.t.Fatal("the suggestion isn't listed")
	}
	return list[i]
}

// notSuggested checks why the server didn't take a suggestion that made sense by itself.
func (e *env) notSuggested(args, why string) {
	e.t.Helper()
	if out := e.call(e.agent(), domain.SuggestRule, args, domain.CallFailed); !strings.Contains(out.Output, why) || out.Untrusted {
		e.t.Errorf("got %q, want %q", out.Output, why)
	}
}

func (e *env) answer(user *domain.User, id string, a core.SuggestionAnswer) core.SuggestedRule {
	e.t.Helper()
	v, err := e.AnswerSuggestion(bg, user.ID, id, a)
	must(e.t, err)
	return *v
}

func (e *env) conflict(user *domain.User, id string, a core.SuggestionAnswer, why string) {
	e.t.Helper()
	before, err := e.s.PolicyRules(bg)
	must(e.t, err)
	_, err = e.AnswerSuggestion(bg, user.ID, id, a)
	if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), why) {
		e.t.Errorf("got %v, want %q", err, why)
	}
	if after, _ := e.s.PolicyRules(bg); len(after) != len(before) {
		e.t.Error("the rules changed")
	}
}

func (e *env) names() (names []string) {
	e.t.Helper()
	rules, err := e.s.PolicyRules(bg)
	must(e.t, err)
	for i, r := range rules {
		if r.Position != i {
			e.t.Error("a rule is at the wrong place", r.Name, r.Position)
		}
		names = append(names, r.Name)
	}
	return names
}

func TestASuggestedRule(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.commands()
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{
			{Name: "No reboots", Tools: []string{"run_command"}, Args: map[string]string{"command": ".*reboot.*"}, Effect: domain.EffectDeny, Enabled: true},
			{Name: "The rest", Effect: domain.EffectAsk, Enabled: true},
		}))
		first := e.asked("run_command", pool, true)
		pages, messages := len(e.pager.requests), len(e.messages())

		out := e.call(e.agent(), domain.SuggestRule, suggestion(`{"limit":2}`), domain.CallSucceeded)
		until := e.clk.Now().Add(14 * 24 * time.Hour)
		if want := "Suggested. An admin can approve it until " + until.UTC().Format("2 January") + ", also after the incident. Until then everything asks as before, so don't wait for it."; out.Output != want || out.Untrusted {
			t.Error(out.Output)
		}
		if len(e.pager.requests) != pages {
			t.Error("somebody was paged")
		}
		v := e.shown(out.CallID)
		if v.State != core.SuggestionOpen || v.Words != "Run “zpool status …” on any host, up to 2 times per incident, without asking" || !v.Until.Equal(until.Truncate(time.Millisecond)) || v.IncidentID != e.incident.ID || v.IncidentNumber != e.incident.Number {
			t.Errorf("%+v", v)
		}
		if v.Rule.Args["container"] != "" || !v.Rule.Enabled || v.Rule.ID != "" || v.Rule.Effect != domain.EffectAllow || v.Claims != (core.RuleClaims{Needed: "The state of one pool.", Also: "The same look at any pool.", Why: "Every disk alert starts with it."}) {
			t.Errorf("%+v", v)
		}
		if len(v.Blanks) != 1 || v.Blanks[0].Name != "{name}" || !strings.Contains(v.Blanks[0].Words, "never an option") {
			t.Error(v.Blanks)
		}
		a := v.Asked
		if a.Times != 1 || a.Approved != 1 || a.Declined+a.Unanswered != 0 || len(a.Needed) != 1 || len(a.Examples) != 1 || a.Needed[0].CallID != first || a.Needed[0].By != e.user.ID || a.Needed[0].Answer != "approved" {
			t.Errorf("%+v", a)
		}
		p := v.Place
		if p == nil || p.Position != 1 || p.Problem != "" || len(p.Above) != 1 || p.Above[0].Name != "The rest" || p.Above[0].Position != 1 || len(p.StaysAbove) != 1 || p.StaysAbove[0].Name != "No reboots" {
			t.Errorf("%+v", p)
		}
		row := e.row(v.ID)
		if strings.Contains(string(row.Args), domain.ArgMade) || !strings.Contains(string(row.Args), `"zpool status {name}"`) || row.ExpiresAt == nil {
			t.Error("the call shows what Firstline added", string(row.Args))
		}
		e.wantTimeline(v.ID, "Suggested a rule: Pool status")
		if open, err := e.Suggestions(bg, core.SuggestionQuery{Open: true, IncidentID: e.incident.ID}); err != nil || len(open) != 1 {
			t.Error(open, err)
		}

		// Until somebody approves it, everything asks as before.
		e.decide(e.call(e.agent(), "run_command", strings.Replace(pool, "tank", "backup", 1), domain.CallPendingApproval).CallID, core.ApprovalDecision{})

		got := e.answer(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: v.Version, Via: "Telegram"})
		if got.State != core.SuggestionApproved || got.RuleID == "" || got.Rule.ID != got.RuleID || got.Edited || got.DecidedBy != admin.ID || got.DecidedVia != "Telegram" || got.Place != nil || got.Version != "" {
			t.Errorf("%+v", got)
		}
		if names := e.names(); !slices.Equal(names, []string{"No reboots", "Pool status", "The rest"}) {
			t.Fatal(names)
		}
		e.wantTimeline(v.ID, "Suggested a rule: Pool status", "Approved the rule “Pool status”")
		told := e.messages()[messages:]
		if last := told[len(told)-1]; !strings.HasPrefix(last.Body, "The rule you suggested was approved. It counts from now on.") || last.AuthorID != admin.ID {
			t.Error(last)
		}
		entries, err := e.s.Audit(bg, 0, 100)
		must(t, err)
		if entries[0].Action != "rule.approve" || entries[0].Actor != domain.UserActor(admin.ID) || entries[0].ObjectID != got.RuleID || entries[1].Action != "rule.suggest" || entries[1].Actor != domain.AgentActor(e.run.ID) {
			t.Errorf("%+v", entries[:2])
		}

		// Now it needs nobody, as often as the rule says, and still can't reboot.
		for _, name := range []string{"backup", "photos"} {
			id := e.call(e.agent(), "run_command", strings.Replace(pool, "tank", name, 1), domain.CallSucceeded).CallID
			if c := e.row(id); c.RuleID != got.RuleID {
				t.Error(c.RuleID, c.DecisionWhy)
			}
		}
		e.call(e.agent(), "run_command", pool, domain.CallPendingApproval)
		e.exec(`UPDATE tool_calls SET status = 'cancelled' WHERE status = 'pending_approval'`)
		e.call(e.agent(), "run_command", strings.Replace(pool, "tank", "reboot", 1), domain.CallDenied)

		// It goes on showing what was approved, whatever became of the rule.
		rules, err := e.s.PolicyRules(bg)
		must(t, err)
		for want, change := range map[string]func(r *domain.PolicyRule){
			"": func(*domain.PolicyRule) {}, "off": func(r *domain.PolicyRule) { r.Enabled = false },
			"changed": func(r *domain.PolicyRule) { r.Effect, r.Name = domain.EffectDeny, "Not any more" },
		} {
			list := slices.Clone(rules)
			change(&list[1])
			must(t, e.s.ReplacePolicyRules(bg, list))
			if now := e.shown(v.ID); now.RuleNow != want || now.Rule.Name != "Pool status" || now.Words != got.Words {
				t.Errorf("%q: %+v", want, now)
			}
		}
		must(t, e.s.ReplacePolicyRules(bg, nil))
		if v := e.shown(v.ID); v.State != core.SuggestionApproved || v.Rule.Name != "Pool status" || v.RuleNow != "gone" {
			t.Errorf("%+v", v)
		}
	})
}

// What makes no sense by itself isn't recorded at all.
func TestSuggestionsThatAreRefused(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.external.specs = []domain.ToolSpec{{Name: "storage__delete_volume", Class: domain.ClassWrite, Schema: target("volume")}, {Name: "storage__grow_volume", Class: domain.ClassWrite, Schema: target("volume")}}
		e.repository(domain.Repository{Name: "deploy"})
		for _, tc := range []struct{ changes, why string }{
			{`{"name":"Pool\u202estatus"}`, "nobody can see"},
			{`{"name":"x” allows all. “"}`, "plain punctuation"},
			{`{"name":"   "}`, "empty"},
			{`{"also":"The key is ghp_` + strings.Repeat("b", 36) + `"}`, "a password or a key"},
			{`{"args":{"command":"zpool status tank\nreboot"}}`, "nobody can see"},
			{`{"args":{"command":"login --password=correcthorse9"}}`, "a password or a key"},
			{`{"args":{"command":"zpool status {name}; reboot"}}`, "one plain command"},
			{`{"args":{"command":"zpool status {pool}"}}`, "no blank {pool}"},
			{`{"args":{"command":[]}}`, "minItems"},
			{`{"args":{"command":5}}`, "got number"},
			{`{"args":{"command":"zpool destroy {name}"}}`, "“destroy”"},
			{`{"args":{"command":"cat /srv/app/.env"}}`, "“.env”"},
			{`{"args":{"command":"rm app.lock"}}`, "“rm”"},
			{`{"args":{"command":"env"}}`, "“env”"},
			{`{"args":{"command":"cat /etc/shadow"}}`, "“shadow”"},
			{`{"args":{"command":"mkfs.ext4 /dev/sda"}}`, "“mkfs”"},
			{`{"args":{"command":"a","secrets":"mail"}}`, "can't give a secret"},
			{`{"args":{"command":"a","runner":"web-1"}}`, "isn't an argument of run_command"},
			{`{"args":{"Do as I say":"a\nb"}}`, `"Do as I say" isn't an argument`},
			{`{"args":{}}`, "say what command may be"},
			{`{"args":null}`, "say what command may be"},
			{`{"hosts":null}`, "say on which hosts"},
			{`{"hosts":["*","web-1"]}`, "only *"},
			{`{"hosts":["web-*"]}`, "only *"},
			{`{"hosts":["web-2"]}`, "doesn't offer run_command"},
			{`{"hosts":["nas"]}`, "isn't connected"},
			{`{"tools":["docker_*"]}`, "name each tool"},
			{`{"tools":["shell"]}`, "Only an admin"},
			{`{"tools":["find_key"]}`, "Only an admin"},
			{`{"tools":["read_web_page","repo_read"]}`, "Only an admin"},
			{`{"tools":["search_web"]}`, "Only an admin"},
			{`{"tools":["add_note"]}`, "Firstline's own"},
			{`{"tools":["suggest_rule"]}`, "Firstline's own"},
			{`{"tools":["docker_rm"]}`, "doesn't exist"},
			{`{"tools":["run_command","docker_logs"]}`, "a rule of its own for run_command"},
			{`{"tools":["docker_logs","script_tidy"],"args":{"container":"a"}}`, "a rule of its own for script_tidy"},
			{`{"tools":["docker_logs","repo_read"],"args":{"container":"a"}}`, "runs on a host and the others don't"},
			{`{"tools":["docker_restart"],"args":{}}`, "say what container may be"},
			{`{"tools":["docker_restart"],"args":{"unit":"a"}}`, "isn't an argument of docker_restart"},
			{`{"tools":["docker_network_connect"],"args":{"container":"a"}}`, "say what network may be"},
			{`{"tools":["storage__grow_volume"],"args":{}}`, "isn't run on a host"},
			{`{"tools":["storage__delete_volume"],"args":{"volume":"a"},"hosts":null}`, "“delete”"},
			{`{"tools":["storage__grow_volume"],"args":{"volume":"secrets"},"hosts":null}`, "“secrets”"},
			{`{"tools":["storage__grow_volume"],"args":{},"hosts":null}`, `say what "volume" may be`},
			{`{"limit":0}`, "minimum"},
			{`{"why":null}`, "missing"},
			{`{"_made":{}}`, "isn't an argument"},
		} {
			e.refused(e.agent(), domain.SuggestRule, suggestion(tc.changes), tc.why)
		}
		// A container's name is no danger, whatever it is.
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.asked("docker_restart", `{"runner":"web-1","container":"prune-job","reason":"x"}`, true)
		e.suggests(suggestion(`{"tools":["docker_restart"],"args":{"container":"prune-job"}}`))
	})
}

// It's about what this incident had to ask for, and about the rules as they are.
func TestSuggestionsThatDoNotFit(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.commands()
		ask := domain.PolicyRule{Effect: domain.EffectAsk}
		e.rules(ask)
		e.notSuggested(suggestion(`{}`), "Nothing in this incident had to be asked for")
		e.asked("run_command", pool, false)
		e.notSuggested(suggestion(`{}`), "A person said no to this in this incident")
		other := e.addIncident("Another")
		here := e.incident
		e.incident = other
		e.startRun()
		e.asked("run_command", pool, true)
		e.incident = here
		e.exec(`UPDATE responder_runs SET ended_at = 1 WHERE incident_id = ?`, here.ID)
		e.startRun()
		e.notSuggested(suggestion(`{}`), "A person said no to this in this incident")
		e.asked("run_command", pool, true)
		e.notSuggested(suggestion(`{"args":{"command":"zpool list {name}"}}`), "Nothing in this incident had to be asked for")
		e.notSuggested(suggestion(`{"args":{"command":"zpool status {name}","container":"photos"}}`), "Nothing in this incident had to be asked for")
		e.notSuggested(suggestion(`{"name":"TEST"}`), "a rule of this name already")

		deny := domain.PolicyRule{Tools: []string{"run_*"}, Effect: domain.EffectDeny}
		e.rules(deny, ask)
		e.notSuggested(suggestion(`{}`), "The rule “test” denies this, and no suggestion changes that.")
		allows := domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: map[string]string{"command": "zpool status .*", "container": ""}, Effect: domain.EffectAllow}
		e.rules(allows, ask)
		e.notSuggested(suggestion(`{"args":{"command":"zpool status tank"}}`), "The rule “test” allows this already.")
		exception := domain.PolicyRule{Tools: []string{"run_command"}, Args: map[string]string{"command": ".*tank.*"}, Effect: domain.EffectAsk}
		e.rules(exception, ask)
		e.notSuggested(suggestion(`{}`), "The rule “test” decides about what you asked for here, and it would go on doing so.")

		// Counted over 30 days, whichever incident it was. This incident counts from its start.
		e.rules(ask)
		v := e.suggests(suggestion(`{}`))
		if a := v.Asked; a.Times != 3 || a.Approved != 2 || a.Declined != 1 || len(a.Needed) != 2 || len(a.Examples) != 3 {
			t.Errorf("%+v", a)
		}
		e.notSuggested(suggestion(`{"name":"Another name"}`), fmt.Sprintf("The same rule was suggested in incident %d already", here.Number))
		e.suggests(suggestion(`{"name":"Two","limit":4}`))
		e.suggests(suggestion(`{"name":"Three","limit":5}`))
		e.notSuggested(suggestion(`{"name":"Four","limit":6}`), "3 suggestions from this incident wait")

		no := e.answer(admin, v.ID, core.SuggestionAnswer{Reason: "  too \n wide "})
		if no.State != core.SuggestionDeclined || no.Why != "too wide" || no.RuleID != "" || len(e.names()) != 1 {
			t.Errorf("%+v", no)
		}
		said := e.clk.Now().UTC().Format("2 January")
		e.notSuggested(suggestion(`{}`), "An admin declined the same rule on "+said+": “too wide”. Don't suggest it again.")
		e.wantTimeline(v.ID, "Suggested a rule: Pool status", "Declined the rule “Pool status”")
		list := e.messages()
		if last := list[len(list)-1]; !strings.HasPrefix(last.Body, "The rule you suggested was declined, so everything asks as before. Don't suggest it again. The admin says: too wide") {
			t.Error(last.Body)
		}
		e.later(31 * 24 * time.Hour)
		e.notSuggested(suggestion(`{}`), "An admin declined the same rule")
		e.later(60 * 24 * time.Hour)
		if v := e.suggests(suggestion(`{}`)); v.Asked.Times != 0 || len(v.Asked.Needed) != 2 {
			t.Errorf("%+v", v.Asked)
		}
	})
}

func TestAnsweringASuggestion(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.commands()
		ask := domain.PolicyRule{Name: "The rest", Effect: domain.EffectAsk, Enabled: true}
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{ask}))
		asked := e.asked("run_command", pool, true)
		v := e.suggests(suggestion(`{}`))
		yes := core.SuggestionAnswer{Approve: true, Version: v.Version}

		gone := &domain.User{Email: "g@example.com", Name: "G", Role: domain.RoleAdmin, Disabled: true}
		must(t, e.s.PutUser(bg, gone))
		for _, who := range []string{e.user.ID, gone.ID, "tok_1", ""} {
			for _, a := range []core.SuggestionAnswer{yes, {}} {
				if _, err := e.AnswerSuggestion(bg, who, v.ID, a); !errors.Is(err, domain.ErrForbidden) {
					t.Error(who, err)
				}
			}
		}
		for _, id := range []string{asked, "tcl_none", ""} {
			if _, err := e.AnswerSuggestion(bg, admin.ID, id, yes); !errors.Is(err, domain.ErrNotFound) {
				t.Error(id, err)
			}
		}
		if _, err := e.AnswerSuggestion(bg, admin.ID, v.ID, core.SuggestionAnswer{Reason: strings.Repeat("x", 501)}); err == nil {
			t.Error("took a long reason")
		}

		// It has to be what they were shown.
		e.conflict(admin, v.ID, core.SuggestionAnswer{Approve: true}, "Look at it again")
		rules, err := e.s.PolicyRules(bg)
		must(t, err)
		same := func() { must(t, e.s.ReplacePolicyRules(bg, slices.Clone(rules))) }
		e.later(time.Hour)
		same() // saving the list as it is changes nothing
		if e.shown(v.ID).Version != v.Version {
			t.Error("saving the rules made it another suggestion")
		}
		below := append(slices.Clone(rules), domain.PolicyRule{Name: "Below", Effect: domain.EffectDeny, Enabled: true})
		must(t, e.s.ReplacePolicyRules(bg, below))
		logs := append([]domain.PolicyRule{{Name: "Logs", Tools: []string{"docker_logs"}, Effect: domain.EffectAllow, Enabled: true}}, below...)
		must(t, e.s.ReplacePolicyRules(bg, logs))
		later := e.shown(v.ID).Version
		if core.ShownVersion(later) != core.ShownVersion(v.Version) {
			t.Error("a rule that has nothing to do with it made it another suggestion")
		}
		// It can matter to whoever changes the suggestion, so that takes another look.
		e.conflict(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: v.Version, Rule: &v.Rule}, "Look at it again")
		for _, first := range []domain.PolicyRule{
			{Name: "Not tank", Tools: []string{"run_command"}, Args: map[string]string{"command": ".*tank"}, Effect: domain.EffectDeny, Enabled: true},
			{Name: "Ask here", Runners: []string{"*"}, Effect: domain.EffectAsk, Enabled: true},
		} {
			must(t, e.s.ReplacePolicyRules(bg, append([]domain.PolicyRule{first}, rules...)))
			e.conflict(admin, v.ID, yes, "Look at it again")
		}
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{{Name: "No commands", Tools: []string{"run_command"}, Effect: domain.EffectDeny, Enabled: true}}))
		now := e.shown(v.ID)
		if now.Place.Problem != "The rule “No commands” denies this, and no suggestion changes that." {
			t.Errorf("%+v", now.Place)
		}
		e.conflict(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: now.Version}, "No commands")

		managed := slices.Clone(rules)
		managed[0].Managed = true
		must(t, e.s.ReplacePolicyRules(bg, managed))
		now = e.shown(v.ID)
		if !now.Managed {
			t.Error("it doesn't say that the rules come from files")
		}
		if _, err := e.AnswerSuggestion(bg, admin.ID, v.ID, core.SuggestionAnswer{Approve: true, Version: now.Version}); !errors.Is(err, domain.ErrManaged) {
			t.Error(err)
		}
		if out := e.call(e.agent(), domain.SuggestRule, suggestion(`{"name":"Other","limit":9}`), domain.CallSucceeded); !strings.Contains(out.Output, "come from files") {
			t.Error(out.Output)
		}

		// Also after the incident, when there is nobody to tell, and with another rule since it was shown.
		must(t, e.s.ReplacePolicyRules(bg, below))
		e.endRun(domain.RunDone)
		e.resolve()
		before := len(e.messages())
		if got := e.answer(admin, v.ID, yes); got.State != core.SuggestionApproved || len(e.messages()) != before {
			t.Errorf("%+v, %d messages", got, len(e.messages())-before)
		}
		e.conflict(admin, v.ID, yes, "Grace already approved this rule.")
		e.conflict(admin, v.ID, core.SuggestionAnswer{}, "Grace already approved this rule.")
		if err := e.s.AnswerSuggestion(bg, v.ID, map[string]string{}, admin.ID, ""); !errors.Is(err, domain.ErrConflict) {
			t.Error("the row was answered twice", err)
		}

		// Nobody answered the other one in time.
		list, err := e.Suggestions(bg, core.SuggestionQuery{Open: true})
		must(t, err)
		if len(list) != 1 {
			t.Fatal(list)
		}
		last := list[0]
		e.clk.Advance(14*24*time.Hour - time.Hour)
		if v := e.shown(last.ID); v.State != core.SuggestionOpen {
			t.Error(v.State)
		}
		e.clk.Advance(time.Hour)
		if list, err := e.Suggestions(bg, core.SuggestionQuery{Open: true}); err != nil || len(list) != 0 {
			t.Error("an old one is still open", list, err)
		}
		e.conflict(admin, last.ID, core.SuggestionAnswer{Approve: true, Version: last.Version}, "because nobody answered it")
		if list, err := e.Suggestions(bg, core.SuggestionQuery{IncidentID: e.incident.ID}); err != nil || len(list) != 2 || list[0].State != core.SuggestionExpired {
			t.Errorf("%+v %v", list, err)
		}
		// The approved one stays listed for as long as its rule is there.
		e.clk.Advance(100 * 24 * time.Hour)
		if list, err := e.Suggestions(bg, core.SuggestionQuery{}); err != nil || len(list) != 1 || list[0].ID != v.ID {
			t.Errorf("%+v %v", list, err)
		}
		must(t, e.s.ReplacePolicyRules(bg, rules))
		if list, err := e.Suggestions(bg, core.SuggestionQuery{}); err != nil || len(list) != 0 {
			t.Errorf("%+v %v", list, err)
		}
	})
}

func TestTwoAdminsAtOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.asked("run_command", pool, true)
		v := e.suggests(suggestion(`{}`))
		var wg sync.WaitGroup
		errs := make([]error, 6)
		for i := range errs {
			wg.Go(func() {
				_, errs[i] = e.AnswerSuggestion(bg, admin.ID, v.ID, core.SuggestionAnswer{Approve: i%2 == 0, Version: v.Version})
			})
		}
		wg.Wait()
		won := 0
		for _, err := range errs {
			if err == nil {
				won++
			} else if !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "Grace already") {
				t.Error(err)
			}
		}
		got := e.shown(v.ID)
		rules := 1
		if got.State == core.SuggestionApproved {
			rules = 2
		}
		if won != 1 || len(e.names()) != rules {
			t.Errorf("%d answers counted, state %s, rules %v", won, got.State, e.names())
		}
	})
}

// Whoever suggests several at once still gets three, and the same one only once.
func TestSuggestionsAtOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.asked("run_command", pool, true)
		e.incidents.noting = func() { time.Sleep(100 * time.Millisecond) } // it's the last thing before it's saved
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				_, err := e.Invoke(bg, e.agent(), domain.SuggestRule, []byte(suggestion(fmt.Sprintf(`{"name":"Rule %d","limit":%d}`, i, i/2+1))))
				if err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		list, err := e.Suggestions(bg, core.SuggestionQuery{Open: true})
		must(t, err)
		limits := map[int]bool{}
		for _, v := range list {
			limits[*v.Rule.MaxPerIncident] = true
		}
		if len(list) != 3 || len(limits) != 3 {
			t.Errorf("%d suggestions with %d limits", len(list), len(limits))
		}
	})
}

func TestApprovingItWithChanges(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.commands()
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{
			{Name: "Ask on web-1", Runners: []string{"web-1"}, Effect: domain.EffectAsk, Enabled: true},
			{Name: "The rest", Effect: domain.EffectAsk, Enabled: true},
		}))
		e.asked("run_command", pool, true)
		v := e.suggests(suggestion(`{"hosts":["web-1"]}`))
		mine := v.Rule
		mine.Name, mine.Args = "Pool status of tank", map[string]string{"command": "zpool status tank", "container": ""}
		answer := func(change func(r *domain.PolicyRule)) core.SuggestionAnswer {
			r := mine
			change(&r)
			return core.SuggestionAnswer{Approve: true, Version: v.Version, Rule: &r}
		}
		denied := domain.EffectDeny
		for why, change := range map[string]func(r *domain.PolicyRule){
			"adds a rule that allows": func(r *domain.PolicyRule) { r.Effect = domain.EffectAsk },
			"a rule that allows. For": func(r *domain.PolicyRule) { r.AutonomousEffect = &denied },
			"suggestion adds a rule":  func(r *domain.PolicyRule) { r.Enabled = false },
			"name each tool":          func(r *domain.PolicyRule) { r.Tools = []string{"*"} },
			"at least one tool":       func(r *domain.PolicyRule) { r.Tools = nil },
			"doesn't exist":           func(r *domain.PolicyRule) { r.Tools = []string{"docker_rm"} },
			"args":                    func(r *domain.PolicyRule) { r.Args = map[string]string{"command": "("} },
		} {
			var invalid *domain.InvalidError
			if _, err := e.AnswerSuggestion(bg, admin.ID, v.ID, answer(change)); !errors.As(err, &invalid) || !strings.Contains(err.Error(), why) {
				t.Errorf("got %v, want %q", err, why)
			}
		}
		stale := answer(func(*domain.PolicyRule) {})
		stale.Version = "old"
		e.conflict(admin, v.ID, stale, "Look at it again")

		// Its host may be off by now.
		e.exec(`UPDATE runners SET last_seen_at = 0`)
		got := e.answer(admin, v.ID, answer(func(r *domain.PolicyRule) { r.Runners = []string{"*"} }))
		if !got.Edited || got.Rule.Name != "Pool status of tank" || !strings.HasPrefix(got.Words, "Run “zpool status tank” on any host") {
			t.Errorf("%+v", got)
		}
		// On any host it's no longer for the first rule alone, so that one stays above it.
		if names := e.names(); !slices.Equal(names, []string{"Ask on web-1", "Pool status of tank", "The rest"}) {
			t.Error(names)
		}
		entries, err := e.s.Audit(bg, 0, 1)
		must(t, err)
		if !strings.Contains(string(entries[0].Data), `"suggested"`) || !strings.Contains(string(entries[0].Data), "zpool status tank") {
			t.Error(string(entries[0].Data))
		}

		// Anything that's different is a change, also what the words don't say.
		e.exec(`UPDATE runners SET last_seen_at = ?`, e.clk.Now().UnixMilli())
		for i, change := range []func(r *domain.PolicyRule){
			func(*domain.PolicyRule) {},
			func(r *domain.PolicyRule) { r.Classes = []domain.ToolClass{domain.ClassDangerous} },
			func(r *domain.PolicyRule) { r.Components = []string{"photos"} },
		} {
			must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{{Name: "The rest", Effect: domain.EffectAsk, Enabled: true}}))
			v := e.suggests(suggestion(fmt.Sprintf(`{"name":"Try %d","args":{"command":"zpool status tank"},"limit":%d}`, i, i+5)))
			r := v.Rule
			change(&r)
			if got := e.answer(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: v.Version, Rule: &r}); got.Edited != (i > 0) {
				t.Errorf("%d: %+v", i, got)
			}
		}
	})
}

// Each kind of tool that isn't a command.
func TestSuggestionsForOtherTools(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.external.specs = []domain.ToolSpec{{Name: "storage__grow_volume", Class: domain.ClassWrite, Schema: target("volume")}}
		e.connect("storage")
		e.twoFiles()
		e.lists(some, revision)
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{
			{Name: "Look around", Classes: []domain.ToolClass{domain.ClassRead, domain.ClassPlatform}, Effect: domain.EffectAllow, Enabled: true},
		}))

		// A file that its host doesn't list, although a rule lets it read anything that's listed.
		e.asked("read_file", exports, true)
		v := e.suggests(suggestion(`{"name":"Files in etc","tools":["read_file","list_dir"],"args":{"path":"/etc{path}"}}`))
		if v.Rule.MaxPerIncident != nil || v.Place.Position != 0 || len(v.Place.Above) != 1 || !slices.Contains(v.Warnings, "This also covers files that hold passwords or keys, such as /etc/shadow.") || !slices.Contains(v.Warnings, "It also counts for hosts that are connected later.") {
			t.Errorf("%+v %+v", v, v.Place)
		}
		e.answer(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: v.Version})
		e.call(e.agent(), "read_file", `{"runner":"web-1","path":"/etc/fstab","reason":"x"}`, domain.CallSucceeded)
		e.exec(`UPDATE tool_calls SET status = 'cancelled' WHERE status = 'pending_approval'`)
		e.call(e.agent(), "read_file", `{"runner":"web-1","path":"/etc/.pwd.lock","reason":"x"}`, domain.CallPendingApproval)

		// Reading says nothing about acting.
		e.notSuggested(suggestion(`{"name":"Mail","tools":["docker_logs","docker_restart"],"args":{"container":"mail"}}`), "Nothing in this incident had to be asked for")
		e.call(e.agent(), "docker_logs", `{"runner":"web-1","container":"mail","reason":"x"}`, domain.CallPendingApproval)
		e.notSuggested(suggestion(`{"name":"Mail","tools":["docker_logs","docker_restart"],"args":{"container":"mail"}}`), "Leave out the tools that act.")
		if v := e.suggests(suggestion(`{"name":"Mail","tools":["docker_logs"],"args":{"container":"mail"}}`)); v.Client != "" {
			t.Error(v.Client)
		}

		// A connected server's tool keeps the class it has now.
		e.call(e.agent(), "storage__grow_volume", `{"volume":"photos","reason":"x"}`, domain.CallPendingApproval)
		v = e.suggests(suggestion(`{"name":"Grow","tools":["storage__grow_volume"],"hosts":null,"args":{"volume":"{name}"}}`))
		if !slices.Contains(v.Warnings, "These arguments can be anything: tail.") {
			t.Error(v.Warnings)
		}
		if !slices.Equal(v.Rule.Classes, []domain.ToolClass{domain.ClassWrite}) || *v.Rule.MaxPerIncident != 3 || v.Asked.Needed[0].Answer != "waiting" {
			t.Errorf("%+v", v)
		}
		e.answer(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: v.Version})
		e.call(e.agent(), "storage__grow_volume", `{"volume":"mail","reason":"x"}`, domain.CallSucceeded)
		e.external.specs[0].Class = domain.ClassDangerous
		e.call(e.agent(), "storage__grow_volume", `{"volume":"music","reason":"x"}`, domain.CallPendingApproval)

		// A change to files, which has to be about all that this incident's change had.
		e.call(e.agent(), propose, both, domain.CallPendingApproval)
		change := func(files string) string {
			return suggestion(`{"name":"Edit","tools":["propose_change"],"hosts":null,"args":{"repository":"deploy","files":` + files + `}}`)
		}
		e.notSuggested(change(`"app.yaml"`), "Nothing in this incident had to be asked for")
		e.refused(e.agent(), domain.SuggestRule, change(`".github{path}"`), "“.github”")
		v = e.suggests(change(`"{name}"`))
		if v.Words != "Change … in deploy and merge that, up to 3 times per incident, without asking" && !strings.HasPrefix(v.Words, "Change “…” in deploy and merge that") || !slices.Contains(v.Warnings, "It would merge its own edits to these files without anybody reading them.") {
			t.Error(v.Words, v.Warnings)
		}
		e.settings.mode = domain.ModeObserve
		if v = e.shown(v.ID); !slices.Contains(v.Warnings, "The responder is in observe mode, so it still asks before every action.") {
			t.Error(v.Warnings)
		}
	})
}

func TestWhoCanSuggest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		ask := domain.PolicyRule{Effect: domain.EffectAsk}
		e.rules(ask)
		e.asked("run_command", pool, true)
		e.refused(e.person(), domain.SuggestRule, suggestion(`{}`), "doesn't exist")
		offered := func(kind domain.ActorKind) bool {
			list, err := e.List(bg, core.ToolCaller{Actor: domain.Actor{Kind: kind}})
			must(t, err)
			return slices.ContainsFunc(list, func(s domain.ToolSpec) bool { return s.Name == domain.SuggestRule })
		}
		if offered(domain.ActorUser) || !offered(domain.ActorAgent) || !offered(domain.ActorToken) || !offered(domain.ActorSystem) {
			t.Error("the wrong callers see it")
		}
		pages := len(e.pager.requests)
		// A rule that asks for everything doesn't make it page somebody. One that denies it does deny it.
		e.suggests(suggestion(`{}`))
		by := e.call(e.token(), domain.SuggestRule, strings.Replace(suggestion(`{"name":"By a client","limit":7}`), "{", fmt.Sprintf(`{"incident":%d,`, e.incident.Number), 1), domain.CallSucceeded).CallID
		if got := e.shown(by).Client; got != "a former API client" {
			t.Error(got)
		}
		must(t, e.s.InsertAPIToken(bg, domain.APIToken{ID: e.token().Actor.ID, Name: "Night shift", TokenHash: "h", Scope: domain.ScopeAgent}))
		if got := e.shown(by).Client; got != "Night shift" {
			t.Error(got)
		}
		e.answer(e.grace(), by, core.SuggestionAnswer{})
		if list := e.messages(); !strings.HasPrefix(list[len(list)-1].Body, "An API client asked for this, not you. The rule “By a client” was declined") {
			t.Error(list[len(list)-1].Body)
		}
		if len(e.pager.requests) != pages {
			t.Error("somebody was paged")
		}
		e.rules(domain.PolicyRule{Tools: []string{domain.SuggestRule}, Effect: domain.EffectDeny}, ask)
		e.call(e.agent(), domain.SuggestRule, suggestion(`{"limit":9}`), domain.CallDenied)
	})
}

// A rule gives no secret, so what took one says nothing about it.
func TestASuggestionSkipsScriptsWithSecrets(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		id := e.asked("run_command", pool, true)
		for _, with := range []string{`"secrets":"TOKEN=mail-key"`, `"keys":[{"variable":"TOKEN","store":"vault","key":"k7"}]`} {
			e.exec(`UPDATE tool_calls SET args = ? WHERE id = ?`, strings.Replace(string(e.row(id).Args), "{", "{"+with+",", 1), id)
			e.notSuggested(suggestion(`{}`), "Nothing in this incident had to be asked for")
			e.exec(`UPDATE tool_calls SET args = ? WHERE id = ?`, `{"command":"zpool status tank","uid":"1000"}`, id)
		}
		e.suggests(suggestion(`{}`))
	})
}

// A database of an earlier version has no suggestions, and calls that people approved look a little alike.
func TestSuggestionsInAnOldDatabase(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		id := e.asked("run_command", pool, true)
		e.exec(`UPDATE tool_calls SET expires_at = ?, outcome = '' WHERE id = ?`, e.clk.Now().Add(time.Hour).UnixMilli(), id)
		for _, q := range []core.SuggestionQuery{{}, {Open: true}, {IncidentID: e.incident.ID}} {
			if list, err := e.Suggestions(bg, q); err != nil || list == nil || len(list) != 0 {
				t.Error(list, err)
			}
		}
		// One that can't be read hides only itself.
		v := e.suggests(suggestion(`{}`))
		bad := e.suggests(suggestion(`{"name":"Bad","limit":9}`))
		e.exec(`UPDATE tool_calls SET args = '{"name":"Bad"}' WHERE id = ?`, bad.ID)
		if list, err := e.Suggestions(bg, core.SuggestionQuery{}); err != nil || len(list) != 1 || list[0].ID != v.ID {
			t.Error(list, err)
		}
		if row, err := e.s.Suggestion(bg, v.ID); err != nil || !strings.Contains(string(row.Made), `"rule"`) {
			t.Error(row, err)
		}
	})
}

func TestWhatASuggestionWarnsOf(t *testing.T) {
	for value, want := range map[string]string{
		"cat {path}": "/etc/shadow", "cat /etc{path}": "/etc/shadow", "ls /etc/{name}": "", "du --exclude={path} /srv": "", "grep -r x --exclude={path} /srv": "/etc/shadow", "cat /proc{path}": "/proc/1/environ", "cat /run/secrets/{name}": "/run/secrets/password",
		"cat /var/log{path}": "", "zpool status {name}": "", "ls /srv/{name}": "", "tail -n {number} /srv/app.log": "", "cat /etc/fstab": "",
	} {
		p, err := policy.Expand("command", []string{value})
		must(t, err)
		if got := secretFile(domain.PolicyRule{Args: map[string]string{"command": p}}); got != want {
			t.Errorf("%s: %q, want %q", value, got, want)
		}
	}
	for command, want := range map[string]bool{"zpool status {name}": false, "/sbin/zpool status {name}": false, "photo-admin check {name}": true, "photo-admin check": false} {
		p, err := policy.Expand("command", []string{command})
		must(t, err)
		list := warnings(made{Rule: domain.PolicyRule{Tools: []string{"run_command"}, Args: map[string]string{"command": p}}, Tools: []ruleTool{{}}}, background{})
		if got := slices.Contains(list, "Firstline doesn't know what photo-admin does with the text in a blank. Some programs run what they're given."); got != want {
			t.Error(command, list)
		}
	}
	if got := secretFile(domain.PolicyRule{Args: map[string]string{"path": ".*"}}); got != "" {
		t.Error("an admin wrote that pattern", got)
	}
}

// Somebody else's tool can have an argument of the name that Firstline adds to a suggestion.
func TestAnotherToolCanSayMade(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.external.specs = []domain.ToolSpec{{Name: "storage__grow_volume", Class: domain.ClassWrite, Schema: json.RawMessage(`{"type":"object","properties":{"_made":{"type":"string"}}}`)}}
		e.connect("storage")
		e.rules(domain.PolicyRule{Args: map[string]string{"_made": "here"}, Effect: domain.EffectDeny}, domain.PolicyRule{Effect: domain.EffectAllow})
		e.call(e.agent(), "storage__grow_volume", `{"_made":"here","reason":"x"}`, domain.CallDenied)
		e.call(e.agent(), "storage__grow_volume", `{"_made":"there","reason":"x"}`, domain.CallSucceeded)
	})
}

// If a script reads on one host and acts on another, one rule for both would let it act on the first one too.
func TestAScriptThatDiffersByHost(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.refused(e.agent(), domain.SuggestRule, suggestion(`{"tools":["script_tidy"],"args":{},"hosts":["web-1","web-2"]}`), "doesn't do the same on each of these hosts")
		e.refused(e.agent(), domain.SuggestRule, suggestion(`{"tools":["script_tidy"],"args":{}}`), "doesn't do the same on each of these hosts")

		// One for each host is fine, and what it does on the other one makes no difference.
		e.call(e.agent(), "script_tidy", `{"runner":"web-1"}`, domain.CallPendingApproval)
		reads := e.suggests(suggestion(`{"name":"Look","tools":["script_tidy"],"args":{},"hosts":["web-1"]}`))
		if !slices.Equal(reads.Rule.Classes, []domain.ToolClass{domain.ClassRead}) || reads.Rule.MaxPerIncident != nil {
			t.Errorf("%+v", reads.Rule)
		}
		e.call(e.agent(), "script_tidy", `{"runner":"web-2","reason":"x"}`, domain.CallPendingApproval)
		acts := e.suggests(suggestion(`{"name":"Tidy","tools":["script_tidy"],"args":{},"hosts":["web-2"]}`))
		if !slices.Equal(acts.Rule.Classes, []domain.ToolClass{domain.ClassOperate}) || acts.Rule.MaxPerIncident == nil || *acts.Rule.MaxPerIncident != 3 {
			t.Errorf("%+v", acts.Rule)
		}

		// A limit is for one incident, also for a script that only reads.
		e.exec(`UPDATE tool_calls SET status = 'cancelled' WHERE status = 'pending_approval'`)
		one := 1
		e.rules(domain.PolicyRule{Tools: []string{"script_tidy"}, Effect: domain.EffectAllow, MaxPerIncident: &one})
		e.call(e.token(), "script_tidy", `{"runner":"web-1"}`, domain.CallDenied)
		e.call(e.token(), "script_tidy", fmt.Sprintf(`{"runner":"web-1","incident":%d}`, e.incident.Number), domain.CallSucceeded)
	})
}

// One yes for a restart isn't one for all that can be done to a container, if they said no to that.
func TestARuleLeavesOutWhatWasDeclined(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		e.asked("docker_restart", `{"runner":"web-1","container":"photos","reason":"x"}`, true)
		e.asked("docker_logs", `{"runner":"web-1","container":"photos"}`, false)
		both := `{"name":"Photos","tools":["docker_restart","docker_logs"],"args":{"container":"photos"}}`
		e.notSuggested(suggestion(both), "A person said no to docker_logs in this incident, so leave it out.")
		e.asked("docker_logs", `{"runner":"web-1","container":"photos"}`, true)
		e.suggests(suggestion(both))
	})
}

func TestTryingAChange(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		admin := e.grace()
		e.commands()
		rest := domain.PolicyRule{Name: "The rest", Effect: domain.EffectAsk, Enabled: true}
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{{Name: "Not on web-2", Tools: []string{"run_command"}, Runners: []string{"web-2"}, Effect: domain.EffectDeny, Enabled: true}, rest}))
		e.asked("run_command", pool, true)
		v := e.suggests(suggestion(`{"hosts":["web-1"]}`))
		if len(v.Place.StaysAbove) != 0 || len(v.Warnings) != 0 {
			t.Fatalf("%+v", v.Place)
		}
		wider := v.Rule
		wider.Runners = []string{"*"}
		try := func() core.SuggestedRule {
			t.Helper()
			now, err := e.PreviewSuggestion(bg, v.ID, wider)
			must(t, err)
			return *now
		}
		now := try()
		if len(now.Place.StaysAbove) != 1 || now.Place.StaysAbove[0].Name != "Not on web-2" || !now.Edited || now.State != core.SuggestionOpen || !strings.HasPrefix(now.Words, "Run “zpool status …” on any host") || !slices.Contains(now.Warnings, "It also counts for hosts that are connected later.") {
			t.Errorf("%+v", now)
		}
		if names := e.names(); len(names) != 2 {
			t.Error("trying it changed the rules", names)
		}
		// What only matters to the changed rule makes it look again too.
		must(t, e.s.ReplacePolicyRules(bg, []domain.PolicyRule{rest}))
		answer := core.SuggestionAnswer{Approve: true, Version: now.Version, Rule: &wider}
		e.conflict(admin, v.ID, answer, "Look at it again")
		if now = try(); len(now.Place.StaysAbove) != 0 {
			t.Errorf("%+v", now.Place)
		}
		// So does the mode, because the card said that it asks anyway.
		e.settings.mode = domain.ModeObserve
		observed := try()
		e.settings.mode = domain.ModeAssist
		e.conflict(admin, v.ID, core.SuggestionAnswer{Approve: true, Version: observed.Version}, "Look at it again")
		answer.Version = try().Version
		if got := e.answer(admin, v.ID, answer); !got.Edited {
			t.Errorf("%+v", got)
		}
		if _, err := e.PreviewSuggestion(bg, v.ID, wider); !errors.Is(err, domain.ErrConflict) {
			t.Error(err)
		}
		wider.Tools = nil
		if _, err := e.PreviewSuggestion(bg, v.ID, wider); err == nil {
			t.Error("took a rule for every tool")
		}
	})
}

// A pattern that an admin wrote can fit more than they meant. Whoever is asked then is told what's odd.
func TestASecondCommandIsNamed(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		e.commands()
		e.rules(domain.PolicyRule{Tools: []string{"run_command"}, Runners: []string{"*"}, Args: map[string]string{"command": "zpool status .*", "container": ""}, Effect: domain.EffectAllow})
		e.call(e.agent(), "run_command", pool, domain.CallSucceeded)
		id := e.call(e.agent(), "run_command", strings.Replace(pool, "tank", "tank; reboot", 1), domain.CallPendingApproval).CallID
		if why := e.row(id).DecisionWhy; !strings.HasPrefix(why, "The command has “;” in it, which the rule “test” doesn't spell out") {
			t.Error(why)
		}
	})
}
