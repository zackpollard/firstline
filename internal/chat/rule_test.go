package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/policy"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/tools"
	"github.com/zackpollard/firstline/internal/vault"
	"github.com/zackpollard/firstline/internal/words"
)

// bench is a chat with the real tools behind it, and a responder that had to ask for a command.
type bench struct {
	*testing.T
	db     *store.Store
	clk    *clock.Fake
	s      *Service
	r      room
	i      domain.Incident
	app    *recorder
	caller core.ToolCaller
	runner domain.Runner
	seq    int64
}

const (
	noReboots, askFirst = "No reboots", "Ask before commands"
	pool                = `{"name":"Pool status","tools":["run_command"],"hosts":["*"],"args":{"command":"zpool status {name}"},"limit":5,"needed":"The state of one pool.","also":"The same look at any pool.","why":"Every disk alert starts with it."}`
)

func eachRule(t *testing.T, test func(t *testing.T, b *bench)) {
	t.Helper()
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		pager(t, s, db, clk)
		s.URL = &url.URL{Scheme: "https", Host: "firstline.example"}
		b := &bench{T: t, db: db, clk: clk, s: s, r: r, i: i, app: app}
		b.rules(domain.PolicyRule{Name: noReboots, Tools: []string{"run_command"}, Args: map[string]string{"command": ".*reboot.*"}, Effect: domain.EffectDeny},
			domain.PolicyRule{Name: askFirst, Tools: []string{"run_command"}, Effect: domain.EffectAsk})
		check(t, db.PutSetting(t.Context(), "responder", map[string]any{"enabled": true, "mode": domain.ModeAssist}, false))
		runner := domain.Runner{Name: "nas", PublicKey: "nas"}
		command := runnerproto.Builtins["run_command"].ToolSpec
		command.CommandUID, command.ScriptRevision = "1000", strings.Repeat("a", 64)
		runner.Tools = []domain.ToolSpec{command}
		check(t, db.CreateRunner(t.Context(), &runner))
		b.runner = runner
		s.Tools = tools.New(tools.Deps{Store: db, Publisher: bus.New(db, s.Log), Policy: policy.New(policy.Deps{Store: db, Clock: clk, Log: s.Log}), Box: s.Box, PublicURL: s.URL,
			Incidents: desk{}, Pager: s.Paging, Conversation: desk{}, Settings: vault.New(db, s.Box, nil), Clock: clk, Log: s.Log})
		run := domain.Run{IncidentID: i.ID, Engine: "claude-code", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued}
		check(t, db.CreateRun(t.Context(), &run))
		check(t, db.ClaimRun(t.Context(), run, run.ID))
		b.caller = core.ToolCaller{Actor: domain.AgentActor(run.ID), IncidentID: i.ID, RunID: run.ID, TokenHash: run.ID}
		b.asked("tank")
		check(t, s.syncRoom(t.Context(), r))
		test(t, b)
	})
}

func (b *bench) rules(rules ...domain.PolicyRule) {
	b.Helper()
	for n := range rules {
		rules[n].Enabled = true
	}
	check(b.T, b.db.ReplacePolicyRules(b.Context(), rules))
}

func (b *bench) names() (names []string) {
	b.Helper()
	rules, err := b.db.PolicyRules(b.Context())
	check(b.T, err)
	for _, r := range rules {
		names = append(names, r.Name)
	}
	return names
}

func (b *bench) added(want bool) {
	b.Helper()
	names := []string{noReboots, askFirst}
	if want {
		names = []string{noReboots, "Pool status", askFirst}
	}
	if got := b.names(); !slices.Equal(got, names) {
		b.Fatalf("the rules are %q, and the chat said %q", got, b.app.said())
	}
}

// invoke has the responder use a tool, while its host is connected.
func (b *bench) invoke(tool string, args json.RawMessage) (core.ToolOutcome, error) {
	b.Helper()
	check(b.T, b.db.TouchReplica(b.Context(), "rep_1", "test"))
	_, err := b.db.ConnectRunner(b.Context(), "rep_1", b.runner)
	check(b.T, err)
	return b.s.Tools.Invoke(b.Context(), b.caller, tool, args)
}

// asked has the responder ask for a command, which somebody approves and which is over then.
func (b *bench) asked(name string) {
	b.Helper()
	ctx := b.Context()
	out, err := b.invoke("run_command", json.RawMessage(`{"runner":"nas","command":"zpool status `+name+`","expected":"Its state.","seconds":5,"reason":"A disk alert"}`))
	check(b.T, err)
	check(b.T, b.db.ApproveToolCall(ctx, out.CallID, b.r.UserID))
	check(b.T, b.db.StartToolCall(ctx, out.CallID, b.clk.Now(), b.clk.Now().Add(time.Minute)))
	check(b.T, b.db.FinishToolCall(ctx, out.CallID, domain.CallSucceeded, domain.RanYes, "ONLINE", false))
}

// suggests has the responder suggest a rule, and returns its ID.
func (b *bench) suggests(args string) string {
	b.Helper()
	out, err := b.invoke(domain.SuggestRule, json.RawMessage(args))
	check(b.T, err)
	if !strings.HasPrefix(out.Output, "Suggested.") {
		b.Fatal(out.Output)
	}
	return out.CallID
}

func (b *bench) sync(rooms ...room) {
	b.Helper()
	if len(rooms) == 0 {
		rooms = []room{b.r}
	}
	check(b.T, b.s.syncRoom(b.Context(), rooms...))
}

// message is the one about a suggested rule as it is now, with its ID.
func (b *bench) message() (post, string) {
	b.Helper()
	var last post
	id := ""
	for n, p := range b.app.sent() {
		if p.Kind == "approval" && (p.Title == "Suggested rule" || strings.HasPrefix(p.Title, "Add this rule?")) {
			last, id = p, p.Message
			if id == "" {
				id = strconv.Itoa(n + 1)
			}
		}
	}
	return last, id
}

// posts are the messages that were sent and changed so far.
func (b *bench) posts() []post {
	return slices.DeleteFunc(b.app.sent(), func(p post) bool { return p.Kind == "draft" })
}

func (b *bench) press(label, account string, rooms ...room) {
	b.Helper()
	p, message := b.message()
	b.presses(pressed(p, label), message, account, rooms...)
}

func (b *bench) presses(token, message, account string, rooms ...room) {
	b.Helper()
	if token == "" {
		p, _ := b.message()
		b.Fatal("there's no such button", labels(p), p.Text)
	}
	if len(rooms) == 0 {
		rooms = []room{b.r}
	}
	b.seq++
	b.app.mu.Lock()
	b.app.answers = nil
	b.app.mu.Unlock()
	u := press(b.seq, 0, token, account)
	u.MessageID = message
	if last, _ := b.message(); last.Kind != "" {
		u.Thread = last.Thread
	}
	take(b.T, b.s, rooms, u)
}

func (b *bench) heard(want string) {
	b.Helper()
	if got := b.app.said(); got != want {
		b.Fatalf("got %q, want %q", got, want)
	}
}

// ended checks what the message says in the end, and that there's nothing to press any more.
func (b *bench) ended(by string) {
	b.Helper()
	b.sync()
	p, _ := b.message()
	if labels(p) != strings.TrimPrefix(by+", Open", ", ") || by != "" && !p.Buttons[0].Done || p.Title != "Suggested rule" {
		b.Fatal(labels(p), p.Title, p.Plain())
	}
}

func (b *bench) approves(rooms ...room) {
	b.Helper()
	b.press("Approve", b.r.member, rooms...)
	b.press("Yes, add the rule", b.r.member, rooms...)
}

func TestASuggestedRule(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		before := len(b.posts())
		needs, err := b.db.ChatIncidents(t.Context(), b.r.ID, b.r.rev)
		check(t, err)
		b.clk.Advance(time.Minute)
		call := b.suggests(pool)
		if after, err := b.db.ChatIncidents(t.Context(), b.r.ID, b.r.rev); err != nil || !slices.Equal(after, needs) {
			t.Error("it moved to the front", after, needs, err)
		}
		b.sync()
		b.sync()
		p, _ := b.message()
		var added []post
		for _, sent := range b.posts()[before:] {
			if sent.Message == "" {
				added = append(added, sent)
			}
			if sent.Kind == "page" || sent.Kind == "pin" {
				t.Error("somebody was called for it", sent)
			}
		}
		if len(added) != 1 || added[0].Kind != "approval" || added[0].Thread != "1" {
			t.Fatal("it isn't one message in the incident's thread", added)
		}
		shown := p.Plain()
		for _, text := range []string{
			"Suggested rule\nRun “zpool status …” on any host, up to 5 times per incident, without asking\nzpool status {name}\n",
			"Name: Pool status\nTool: run_command\n{name}: one name: letters, digits and _ . : @ + -, never an option\n", "Runs: As the runner, not inside a container\n",
			": Run a script on nas, “zpool status tank”. On call approved it.\n", "In the last 30 days: It had to ask for this once: 1 approved.\n",
			"Where it goes: Directly above “Ask before commands”. “No reboots” still decides first.\n",
			"\nNothing changes until an admin approves it.\n", "\nIt also counts for hosts that are connected later.\n",
			"\nNeeded this time, the responder says: The state of one pool.\n", "\nWould also allow, the responder says: The same look at any pool.\n", "\nWhy it helps, the responder says: Every disk alert starts with it.",
		} {
			if !strings.Contains(shown, text) {
				t.Errorf("%q isn't in it:\n%s", text, shown)
			}
		}
		if p.Code != "zpool status {name}" || labels(p) != "Approve, Decline, Open" {
			t.Error(p.Code, labels(p))
		}

		b.press("Approve", "12")
		b.heard("Check the rule and confirm within a minute.")
		again, _ := b.message()
		b.added(false)
		if labels(again) != "Yes, add the rule, Back" || again.Message == "" || again.Code != p.Code || again.State != p.State || len(again.Facts) != len(p.Facts) || len(again.Body) != len(p.Body) {
			t.Fatal("the second look says less than the first one", again)
		}
		b.press("Back", "12")
		b.heard("Cancelled. The rule wasn’t added.")
		b.approves()
		b.heard("Rule added. It counts from now on.")
		b.added(true)
		b.ended("Added by On call")
		v, err := b.db.Suggestion(t.Context(), call)
		if err != nil || v.DecidedVia != "Example" || v.DecidedBy != b.r.UserID {
			t.Error(v, err)
		}
		entries, err := b.db.Audit(t.Context(), 0, 10)
		check(t, err)
		if e := entries[0]; e.Action != "chat.rule" || e.ObjectID != call || e.Actor != domain.UserActor(b.r.UserID) || !strings.Contains(string(e.Data), `"12"`) || entries[1].Action != "rule.approve" {
			t.Errorf("%+v", entries[:2])
		}
		sent := len(b.posts())
		b.sync()
		if len(b.posts()) != sent {
			t.Error("there was nothing new to say", b.app.last())
		}
	})
}

// Nobody is needed for it, so even what needs nobody else goes before it.
func TestASuggestedRuleComesLast(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.app.every = true
		b.suggests(pool)
		b.clk.Advance(time.Second)
		silent := unpaged(t, b.db, "Uploads are slow")
		check(t, b.db.InsertMessage(t.Context(), &domain.Message{IncidentID: silent.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: "I’m looking at it."}))
		before := len(b.posts())
		b.sync()
		sent := b.posts()[before:]
		for n, p := range sent {
			if p.Title == "Suggested rule" && n != len(sent)-1 {
				t.Error("it went before", sent[n+1:])
			}
		}
		if len(sent) < 4 || sent[len(sent)-1].Title != "Suggested rule" {
			t.Error(sent)
		}
	})
}

func TestDecliningASuggestedRule(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		p, message := b.message()
		b.press("Decline", "12")
		b.heard("Declined. Nothing changes.")
		b.added(false)
		b.ended("Declined by On call")
		b.clk.Advance(3 * time.Hour)
		b.presses(pressed(p, "Approve"), message, "12")
		b.heard("On call declined it 3 hours ago.")
		b.added(false)
	})
}

// It can be answered for two weeks, whatever became of the incident, and is up to date until then.
func TestASuggestedRuleOutlivesItsIncident(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		b.asked("backup")
		over(t, b.db, b.clk, &b.i)
		b.sync()
		b.clk.Advance(13 * 24 * time.Hour)
		b.sync()
		b.approves()
		b.added(true)
		b.ended("Added by On call")
	})
	eachRule(t, func(t *testing.T, b *bench) { // one that comes after the end
		over(t, b.db, b.clk, &b.i)
		b.sync()
		b.clk.Advance(3 * 24 * time.Hour)
		if left, err := b.db.ChatIncidents(t.Context(), b.r.ID, b.r.rev); err != nil || len(left) != 0 {
			t.Fatal(left, err)
		}
		if n, err := b.db.ClaimLesson(t.Context(), b.i, "review", b.clk.Now().Add(time.Minute)); n != 1 || err != nil {
			t.Fatal(n, err)
		}
		review := core.ToolCaller{Actor: domain.ReviewActor(b.i.ID), IncidentID: b.i.ID}
		b.caller = review
		b.suggests(pool)
		before := len(b.posts())
		b.sync()
		p, _ := b.message()
		if len(b.posts()) != before+1 || p.Thread != "1" {
			t.Fatal(b.posts()[before:])
		}
		b.clk.Advance(time.Second)
		check(t, b.db.InsertToolCall(t.Context(), &domain.ToolCall{IncidentID: &b.i.ID, Actor: review.Actor, Tool: "remember", Class: domain.ClassPlatform, Status: domain.CallSucceeded, Args: []byte(`{"title":"The pool is fine","body":"It was a cable."}`), Output: "Saved mem_1 (unconfirmed), version 1."}))
		sees(t, b.s, b.r, b.app, "What it learned\nThe pool is fine") // a suggestion isn't a lesson, and doesn't hide one
		b.approves()
		b.added(true)
	})
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		p, message := b.message()
		over(t, b.db, b.clk, &b.i)
		b.clk.Advance(14*24*time.Hour - time.Second)
		b.sync()
		if p, _ := b.message(); pressed(p, "Approve") == "" {
			t.Fatal("it ended too soon")
		}
		b.clk.Advance(time.Second)
		b.ended("")
		if p, _ := b.message(); !strings.Contains(p.Text, "Nobody answered this in two weeks, so it ended.") || strings.Contains(p.Plain(), "Where it goes") {
			t.Error(p.Plain())
		}
		b.presses(pressed(p, "Approve"), message, "12")
		b.heard("Nobody answered this in two weeks, so it ended.")
		b.added(false)
		b.clk.Advance(24 * time.Hour)
		if left, err := b.db.ChatIncidents(t.Context(), b.r.ID, b.r.rev); err != nil || len(left) != 0 {
			t.Fatal("there's nothing left to follow", left, err)
		}
	})
}

// Whoever answers it elsewhere, the message says so, also in the middle of a confirmation. The chat
// goes on following the incident for that.
func TestASuggestedRuleAnsweredInTheConsole(t *testing.T) {
	answer := func(t *testing.T, b *bench, a core.SuggestionAnswer) {
		t.Helper()
		priya := domain.User{Name: "Priya", Email: "priya@example.invalid", Role: domain.RoleAdmin}
		check(t, b.db.PutUser(t.Context(), &priya))
		list, err := b.s.Tools.Suggestions(t.Context(), core.SuggestionQuery{Open: true})
		check(t, err)
		a.Version = list[0].Version
		if a.Rule != nil {
			rule := list[0].Rule
			once := 1
			rule.MaxPerIncident = &once
			a.Rule = &rule
		}
		_, err = b.s.Tools.AnswerSuggestion(t.Context(), priya.ID, list[0].ID, a)
		check(t, err)
	}
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		b.press("Approve", "12")
		confirm, message := b.message()
		answer(t, b, core.SuggestionAnswer{Reason: "Too wide."})
		b.presses(pressed(confirm, "Yes, add the rule"), message, "12")
		b.heard("Priya declined it just now.")
		b.added(false)
		b.ended("Declined by Priya")
	})
	eachRule(t, func(t *testing.T, b *bench) { // so fast that the chat never asked
		sent := len(b.posts())
		b.suggests(pool)
		answer(t, b, core.SuggestionAnswer{})
		b.sync()
		if p, _ := b.message(); p.Kind != "" {
			t.Error("there's nothing to ask any more", b.posts()[sent:])
		}
	})
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		over(t, b.db, b.clk, &b.i)
		b.clk.Advance(5 * 24 * time.Hour)
		b.sync()
		b.clk.Advance(5 * 24 * time.Hour)
		answer(t, b, core.SuggestionAnswer{Approve: true, Rule: &domain.PolicyRule{}})
		sent := len(b.posts())
		b.ended("Added by Priya")
		p, _ := b.message()
		if len(b.posts()) != sent+1 || !strings.Contains(p.Plain(), "once per incident") || p.Text != "It was changed before it was added." {
			t.Error(p.Plain())
		}
	})
}

// A press counts for one person, one minute and what they were shown.
func TestTheSecondPressForARule(t *testing.T) {
	both := func(b *bench) []room {
		b.r = group(b.T, b.db, b.r)
		other := second(b.T, b.db, b.r)
		becomes(b.T, b.db, other, domain.RoleAdmin)
		rooms := []room{b.r, other}
		introduce(rooms)
		return rooms
	}
	eachRule(t, func(t *testing.T, b *bench) {
		rooms := both(b)
		b.suggests(pool)
		b.sync(rooms...)
		b.press("Approve", "12", rooms...)
		b.press("Yes, add the rule", "13", rooms...)
		b.added(false)
		b.heard("This button has expired or was already used. Check the latest message.")
		b.clk.Advance(time.Minute)
		b.press("Yes, add the rule", "12", rooms...)
		b.added(false)
		b.heard("This button has expired or was already used. Check the latest message.")
		b.sync(rooms...)
		b.press("Approve", "13", rooms...)
		b.press("Yes, add the rule", "13", rooms...)
		b.added(true)
		b.sync(rooms...)
		if p, _ := b.message(); labels(p) != "Added by Second, Open" {
			t.Error(labels(p))
		}
	})
	for _, label := range []string{"Yes, add the rule", "Approve", "Decline"} {
		eachRule(t, func(t *testing.T, b *bench) {
			b.suggests(pool)
			b.sync()
			if label == "Yes, add the rule" {
				b.press("Approve", "12")
			}
			rules, err := b.db.PolicyRules(t.Context())
			check(t, err)
			rules[1].Name = "Ask me first"
			check(t, b.db.ReplacePolicyRules(t.Context(), rules))
			b.press(label, "12")
			b.heard("The rules changed since this was shown. Check it once more.")
			if names := b.names(); !slices.Equal(names, []string{noReboots, "Ask me first"}) {
				t.Fatal(names)
			}
			b.sync() // which leaves it for a minute, so somebody can read why
			p, _ := b.message()
			if !strings.HasPrefix(p.Text, "The rules changed since this was shown.") || !strings.Contains(p.Plain(), "Directly above “Ask me first”.") || labels(p) != "Approve, Decline" {
				t.Fatal(labels(p), p.Plain())
			}
			b.approves()
			if names := b.names(); !slices.Equal(names, []string{noReboots, "Pool status", "Ask me first"}) {
				t.Fatal(names)
			}
		})
	}
	eachRule(t, func(t *testing.T, b *bench) { // nobody pressed, and it's still what the message says
		b.suggests(pool)
		b.sync()
		b.rules(domain.PolicyRule{Name: "No commands", Tools: []string{"run_command"}, Effect: domain.EffectDeny})
		b.sync()
		p, _ := b.message()
		if labels(p) != "Decline, Open" || !strings.Contains(p.Text, "The rule “No commands” denies this") {
			t.Fatal(labels(p), p.Plain())
		}
	})
}

func TestWhoCanAddARule(t *testing.T) {
	for _, role := range []domain.Role{domain.RoleResponder, domain.RoleViewer} {
		eachRule(t, func(t *testing.T, b *bench) {
			b.r = group(t, b.db, b.r)
			other := second(t, b.db, b.r)
			becomes(t, b.db, other, role)
			rooms := []room{b.r, other}
			introduce(rooms)
			b.suggests(pool)
			b.sync(rooms...)
			for _, label := range []string{"Approve", "Decline"} {
				b.press(label, "13", rooms...)
				b.heard("Only an admin can add rules.")
			}
			// The button is still there for whoever may, unless they stop being an admin.
			b.press("Approve", "12", rooms...)
			becomes(t, b.db, b.r, domain.RoleResponder)
			b.press("Yes, add the rule", "12", rooms...)
			b.heard("Only an admin can add rules.")
			b.added(false)
			becomes(t, b.db, b.r, domain.RoleAdmin)
			b.press("Yes, add the rule", "12", rooms...)
			b.added(true)
		})
	}
	eachRule(t, func(t *testing.T, b *bench) {
		becomes(t, b.db, b.r, domain.RoleResponder)
		b.suggests(pool)
		b.sync()
		if p, _ := b.message(); labels(p) != "Open" || !strings.Contains(p.Text, "An admin can answer it in the console.") {
			t.Error(labels(p), p.Text)
		}
	})
	eachRule(t, func(t *testing.T, b *bench) { // an admin who didn't switch it on for this chat
		b.suggests(pool)
		b.sync()
		p, message := b.message()
		off := b.r
		off.app = silentRecorder{b.app}
		b.presses(pressed(p, "Approve"), message, "12", off)
		b.heard("Your account cannot do that here.")
		b.presses(pressed(p, "Decline"), message, "12", off)
		b.heard("Your account cannot do that here.")
		b.added(false)
		b.sync(off)
		if p, _ := b.message(); labels(p) != "Open" || !strings.Contains(p.Text, "You can turn on approval from this chat in the channel settings.") {
			t.Error(labels(p), p.Text)
		}
	})
}

// silentRecorder is a chat where nobody may approve.
type silentRecorder struct{ *recorder }

func (silentRecorder) Preferences() channels.Preferences { return channels.Preferences{Topics: true} }

// Two people, or two readers of one bot, can press at the same moment.
func TestTwoPressesForARule(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		other := second(t, b.db, b.r)
		becomes(t, b.db, other, domain.RoleAdmin)
		other.address, other.account, other.rev = "13", "13", "second"
		check(t, b.db.SaveChatPost(t.Context(), store.ChatPost{Channel: other.ID, Revision: other.rev, Incident: b.i.ID, Item: "card", Message: "900"}, "", nil, 0))
		phone := &recorder{full: true}
		other.app = phone
		b.suggests(pool)
		b.sync()
		b.press("Approve", "12")
		mine, message := b.message()
		theirs := &bench{T: t, db: b.db, clk: b.clk, s: b.s, r: other, app: phone}
		theirs.sync()
		theirs.pressIn("Approve", other)
		second, theirMessage := theirs.message()
		var wg sync.WaitGroup
		errs := make(chan error, 3)
		for _, one := range []struct {
			bot, token, message, account string
			room                         room
		}{{"bot", pressed(mine, "Yes, add the rule"), message, "12", b.r}, {"bot", pressed(mine, "Yes, add the rule"), message, "12", b.r}, {"other bot", pressed(second, "Yes, add the rule"), theirMessage, "13", other}} {
			u := press(100, 0, one.token, one.account)
			u.MessageID, u.Recipient = one.message, one.account
			wg.Go(func() { errs <- b.s.consume(context.WithoutCancel(t.Context()), one.bot, []room{one.room}, u) })
		}
		wg.Wait()
		b.s.replies.Wait()
		for range 3 {
			check(t, <-errs)
		}
		b.added(true)
		all := b.app.said() + "\n" + phone.said()
		if strings.Count(all, "Rule added.") != 1 || !strings.Contains(all, " added it just now.") {
			t.Error(all)
		}
	})
}

func (b *bench) pressIn(label string, r room) {
	b.Helper()
	p, message := b.message()
	u := press(1, 0, pressed(p, label), r.member)
	u.MessageID, u.Recipient = message, r.address
	check(b.T, b.s.consume(b.Context(), "other bot", []room{r}, u))
	b.s.replies.Wait()
}

// Whoever edits the rules has the lock for that, and may need what a press holds, such as the row of a
// channel that goes. So a press takes that lock before it holds anything.
func TestAPressWaitsForAnEditOfTheRules(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		for _, label := range []string{"Approve", "Yes, add the rule"} {
			p, message := b.message()
			b.seq = 50
			u := press(b.seq, 0, pressed(p, label), "12")
			u.MessageID = message
			done := make(chan error, 1)
			check(t, b.db.Tx(t.Context(), func(ctx context.Context) error {
				if err := b.db.LockConfigApply(ctx); err != nil {
					return err
				}
				if label == "Approve" {
					return nil // it changes nothing, so it needn't wait
				}
				go func() { done <- b.s.consume(context.WithoutCancel(t.Context()), "edited", []room{b.r}, u) }()
				time.Sleep(300 * time.Millisecond)
				_, err := b.db.ClaimChatUpdate(ctx, "edited", 1)
				return err
			}))
			if label == "Approve" {
				b.press(label, "12")
				continue
			}
			check(t, <-done)
			b.s.replies.Wait()
		}
		b.added(true)
	})
}

// A refresh, or a message that doesn't get there, takes nothing from whoever is about to confirm.
func TestARuleIsConfirmedDuringARefresh(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		b.press("Approve", "12")
		sent := len(b.posts())
		b.clk.Advance(59 * time.Second)
		b.sync()
		if len(b.posts()) != sent {
			t.Fatal("the refresh replaced the confirmation", b.app.last())
		}
		b.clk.Advance(time.Second)
		b.sync()
		if p, _ := b.message(); labels(p) != "Approve, Decline, Open" {
			t.Fatal(labels(p))
		}
		b.app.hook = func(post) error { return errors.New("no connection") }
		b.press("Approve", "12")
		b.app.hook = nil
		b.sync()
		b.press("Approve", "12")
		b.app.hook = func(post) error { panic("the power went out") }
		b.press("Back", "12")
		b.app.hook = nil
		b.sync()
		b.approves()
		b.added(true)
	})
}

// What was cancelled can't be confirmed any more, also while the message still offers it.
func TestCancellingARule(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		b.press("Approve", "12")
		confirm, message := b.message()
		b.seq++
		u := press(b.seq, 0, pressed(confirm, "Back"), "12")
		u.MessageID = message
		if out, err := b.s.carryOut(t.Context(), "bot", []room{b.r}, u); err != nil || out.answer != "Cancelled. The rule wasn’t added." {
			t.Fatal(out.answer, err)
		}
		b.presses(pressed(confirm, "Yes, add the rule"), message, "12")
		b.heard("This button has expired or was already used. Check the latest message.")
		b.added(false)
		b.sync()
		b.approves()
		b.added(true)
	})
}

// A refresh can also come between the press and the edit that asks once more.
func TestARuleIsConfirmedAfterARefresh(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		p, _ := b.message()
		u := press(1, 5, pressed(p, "Approve"), "12")
		_, u.MessageID = b.message()
		out, err := b.s.carryOut(t.Context(), "bot", []room{b.r}, u)
		check(t, err)
		sent := len(b.posts())
		b.sync()
		if len(b.posts()) != sent {
			t.Fatal("the refresh offers it afresh", b.app.last())
		}
		b.s.respond(t.Context(), b.app, u, out)
		b.seq = 1
		b.press("Yes, add the rule", "12")
		b.added(true)
	})
}

// What can't be checked here can't be approved here.
func TestARuleToReviewInTheConsole(t *testing.T) {
	long := `{"name":"Many","tools":["run_command"],"hosts":["*"],"args":{"command":["zpool status {name}","echo ` + strings.Repeat("x", 1900) + `"]},"needed":"One.","also":"More.","why":"Often."}`
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(long)
		b.sync()
		p, _ := b.message()
		if labels(p) != "Decline, Open" || !strings.Contains(p.Text, "Review it in the console.") || strings.Contains(p.Plain(), "xxx") || !strings.Contains(p.Plain(), "Name: Many") {
			t.Fatal(labels(p), p.Plain())
		}
		b.press("Decline", "12")
		b.ended("Declined by On call")
	})
	eachRule(t, func(t *testing.T, b *bench) { // it's the name of somebody else's rule, and a suggestion with that in it is refused
		b.rules(domain.PolicyRule{Name: "Ask, password=planted-secret", Tools: []string{"run_command"}, Effect: domain.EffectAsk})
		b.suggests(pool)
		b.sync()
		p, _ := b.message()
		if labels(p) != "Decline, Open" || p.Text != "Some of this is masked here. Review it in the console." || strings.Contains(p.Plain(), "planted-secret") {
			t.Fatal(labels(p), p.Plain())
		}
	})
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		rules, err := b.db.PolicyRules(t.Context())
		check(t, err)
		rules[1].Managed = true
		check(t, b.db.ReplacePolicyRules(t.Context(), rules))
		b.sync()
		p, _ := b.message()
		if labels(p) != "Decline, Open" || p.Text != "Your rules come from files, so it has to be added there. Review it in the console." {
			t.Fatal(labels(p), p.Plain())
		}
	})
}

// The words can be the same for two tools of a connected server, and don't say when the rule ends.
func TestARuleNamesItsTools(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		v := core.SuggestedRule{ID: "tcl_1", State: core.SuggestionOpen, Until: b.clk.Now().Add(time.Hour), Version: "1", Rule: domain.PolicyRule{Name: "Grow", Args: map[string]string{}}}
		shows := func(tools []string, classes ...domain.ToolClass) (post, string) {
			t.Helper()
			v.Rule.Tools, v.Rule.Classes, v.Words = tools, classes, words.Rule(domain.PolicyRule{Tools: tools})
			p, digest, err := b.s.suggestedRule(t.Context(), b.r, v)
			check(t, err)
			return p, digest
		}
		one, first := shows([]string{"storage__grow_volume"}, domain.ClassOperate, domain.ClassWrite)
		other, second := shows([]string{"storage__grow-volume"}, domain.ClassOperate, domain.ClassWrite)
		if one.State != other.State || first == second {
			t.Fatal(one.State, other.State)
		}
		if text := other.Plain(); !strings.Contains(text, "\nTool: storage__grow-volume\nOnly while marked: Operate or Write\n") || labels(other) != "Approve, Decline" {
			t.Error(labels(other), text)
		}
		if p, _ := shows([]string{"docker_logs", "docker_stats"}); !strings.Contains(p.Plain(), "\nTools: docker_logs, docker_stats\n") || strings.Contains(p.Plain(), "Only while") {
			t.Error(p.Plain())
		}
		if p, _ := shows([]string{"vault__" + strings.Repeat("grow_", 700)}); labels(p) != "Decline" || strings.Contains(p.Plain(), "grow") {
			t.Error(labels(p), p.Plain())
		}
		if p, _ := shows([]string{"vault__AKIAIOSFODNN7EXAMPLE"}); labels(p) != "Decline" || p.Text != "Some of this is masked here. Review it in the console." {
			t.Error(labels(p), p.Plain())
		}
	})
}

// The responder writes the claims, and people name their rules. Neither can look like Firstline's words.
func TestARuleWithMarkup(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		const name, claim = "*Ask* <b>me</b>\nWhere it goes: nowhere", "**Approved** [by](https://example.com) <@U1> `x`"
		b.rules(domain.PolicyRule{Name: name, Tools: []string{"run_command"}, Effect: domain.EffectAsk})
		b.suggests(strings.Replace(pool, "Every disk alert starts with it.", claim, 1))
		b.sync()
		p, _ := b.message()
		quote := p.Body[len(p.Body)-1]
		if quote.Kind != "quote" || quote.Text != claim || quote.Credit != "Why it helps, the responder says" || len(quote.Spans) > 0 {
			t.Error("it isn't quoted as it is", quote)
		}
		starts := 0
		for line := range strings.SplitSeq(p.Plain(), "\n") {
			if strings.HasPrefix(line, "Where it goes:") {
				starts++
			}
		}
		if starts != 1 || !strings.Contains(p.Plain(), "Directly above “*Ask* <b>me</b> Where it goes: nowhere”.") {
			t.Error(p.Plain())
		}
	})
}

// ringing is a chat where every new message makes a sound.
type ringing struct{ *recorder }

func (a ringing) Features() channels.Features {
	f := a.recorder.Features()
	f.Rings = true
	return f
}

func TestASuggestedRuleWhereEverythingRings(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.r.app = ringing{b.app}
		b.sync()
		b.suggests(pool)
		const shown = "Suggested rule\nRun “zpool status …” on any host"
		card := sees(t, b.s, b.r, b.app, shown, "This can wait. An admin can answer it in the console.")
		if n := slices.IndexFunc(card.Buttons, func(b button) bool { return b.Label == "Review the rule" }); n < 0 || card.Buttons[n].URL != "https://firstline.example/app/responder/policy" || pressed(card, "Approve") != "" {
			t.Error(card.Buttons)
		}
		over(t, b.db, b.clk, &b.i)
		sees(t, b.s, b.r, b.app, shown)
		b.clk.Advance(10 * 24 * time.Hour)
		list, err := b.s.Tools.Suggestions(t.Context(), core.SuggestionQuery{Open: true})
		check(t, err)
		_, err = b.s.Tools.AnswerSuggestion(t.Context(), b.r.UserID, list[0].ID, core.SuggestionAnswer{})
		check(t, err)
		card = sees(t, b.s, b.r, b.app, shown, "Declined by On call")
		if pressed(card, "Review the rule") != "" || strings.Contains(card.Plain(), "This can wait") {
			t.Error(card.Plain())
		}
	})
}

// A thread that's gone takes the message with it. What nobody answered yet is posted once more.
func TestASuggestedRuleInAThreadThatIsGone(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.suggests(pool)
		b.sync()
		b.i.Summary = "Still looking."
		check(t, b.db.UpdateIncident(t.Context(), &b.i))
		b.app.hook = func(p post) error {
			if p.Thread == "1" {
				return channels.ErrNoThread
			}
			return nil
		}
		b.sync()
		if p, _ := b.message(); p.Message != "" || p.Thread == "1" || pressed(p, "Approve") == "" {
			t.Fatal(p)
		}
		b.approves()
		b.added(true)
	})
}

// What somebody writes under it after the incident isn't the answer to something else.
func TestAReplyToASuggestedRule(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.s.Conversation = answering{db: b.db}
		b.suggests(pool)
		b.sync()
		_, message := b.message()
		over(t, b.db, b.clk, &b.i)
		q := quietly(t, b.db, b.i, "Is the disk new?")
		b.sync()
		u := says(1, 0, "Too wide.")
		u.Reply = message
		take(t, b.s, []room{b.r}, u)
		if now, err := b.db.Question(t.Context(), q.ID); err != nil || now.Status != domain.QuestionOpen || b.app.last().Text != noReader {
			t.Fatal(now, err, b.app.last())
		}
	})
}

func TestPatternsAsText(t *testing.T) {
	for want, args := range map[string]map[string]string{
		"zpool status {name}\nzpool list":                                     {"command": mustExpand(t, "command", "zpool status {name}", "zpool list"), "container": ""},
		"command: ls {path}\ncontainer: photos-web\ncontainer: photos-worker": {"command": mustExpand(t, "command", "ls {path}"), "container": mustExpand(t, "container", "photos-web", "photos-worker")},
		"container matches: photos-.*\nnetwork: edge":                         {"container": "photos-.*", "network": "edge"},
		"": {},
	} {
		if got := patterns(domain.PolicyRule{Args: args}); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func mustExpand(t *testing.T, name string, values ...string) string {
	t.Helper()
	pattern, err := policy.Expand(name, values)
	check(t, err)
	return pattern
}

func TestWhereItGoes(t *testing.T) {
	a, b, c := core.RuleRef{Name: "A"}, core.RuleRef{Name: "B"}, core.RuleRef{Name: "C"}
	for want, p := range map[string]core.RulePlace{
		"At the end of the list.": {},
		"Directly above “A”.":     {Above: []core.RuleRef{a}},
		"Directly above “A”. For what it allows, it also comes before “B”. “C” still decides first.": {Above: []core.RuleRef{a, b}, StaysAbove: []core.RuleRef{c}},
		"At the end of the list. “A”, “B” and “C” still decide first.":                               {StaysAbove: []core.RuleRef{a, b, c}},
	} {
		if got := whereItGoes(p); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestAskedBefore(t *testing.T) {
	for want, a := range map[string]core.AskedBefore{
		"": {},
		"It had to ask for this once: 1 still waiting then.":                                     {Times: 1},
		"It had to ask for this 7 times: 4 approved, 1 declined, 2 without an answer.":           {Times: 7, Approved: 4, Declined: 1, Unanswered: 2},
		"It had to ask for this 3 times: 1 approved, 1 without an answer, 1 still waiting then.": {Times: 3, Approved: 1, Unanswered: 1},
	} {
		if got := askedBefore(a); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// The reasons are those of whoever suggested the rule, which can be another agent.
func TestAnotherAgentSuggestsARule(t *testing.T) {
	eachRule(t, func(t *testing.T, b *bench) {
		b.caller = core.ToolCaller{Actor: domain.Actor{Kind: domain.ActorToken, ID: "tok_night"}, IncidentID: b.caller.IncidentID}
		check(t, b.db.InsertAPIToken(t.Context(), domain.APIToken{ID: "tok_night", Name: "Night shift", TokenHash: "h", Scope: domain.ScopeAgent}))
		b.suggests(pool)
		b.sync()
		for _, p := range []post{b.last(), b.pressedFor("Approve")} {
			text := p.Plain()
			if !strings.Contains(text, "Suggested by: The connected agent “Night shift”") || !strings.Contains(text, "Needed this time, “Night shift” says") || strings.Contains(text, "the responder says") {
				t.Error(text)
			}
		}
		b.press("Yes, add the rule", "12")
		b.added(true)
	})
}

func (b *bench) last() post {
	b.Helper()
	p, _ := b.message()
	return p
}

func (b *bench) pressedFor(label string) post {
	b.Helper()
	b.press(label, "12")
	return b.last()
}
