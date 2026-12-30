package chat

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/words"
)

func TestLongChoices(t *testing.T) {
	long := "Restart the queue and " + strings.Repeat("then check every worker ", 4) + "again"
	for _, full := range []bool{true, false} {
		storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
			s, r, i, app := fixture(t, db, clk, full)
			talk := &listener{}
			s.Conversation = talk
			check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: i.ID, Body: "What next?", Options: []string{"Wait", long, "Use password=planted-secret"}}))
			check(t, s.syncRoom(t.Context(), r))
			p := app.last()
			text := p.Plain()
			if !strings.Contains(text, "1. Wait") || !strings.Contains(text, "2. "+long) || !strings.Contains(text, "3. Use password=[redacted]") {
				t.Fatal("not every choice is shown", text)
			}
			if !full {
				if !strings.HasSuffix(strings.TrimSpace(text), "Reply with your answer.") {
					t.Fatal("it doesn't say how to answer", text)
				}
				return
			}
			if len(p.Buttons) != 3 || p.Buttons[0].Label != "1" || p.Buttons[1].Label != "2" || p.Buttons[2].Label != "Other answer" {
				t.Fatal(p.Buttons)
			}
			take(t, s, []room{r}, press(1, 4, p.Buttons[1].Value, "12"))
			if len(talk.texts) != 1 || talk.texts[0] != long {
				t.Fatal(talk.texts, app.said())
			}
		})
	}
}

func TestApprovalSaysWhyItAsks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		c := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Actor: domain.Actor{Kind: domain.ActorAgent}, Class: domain.ClassOperate, Reason: "The queue is stuck.", Status: domain.CallPendingApproval, Decision: domain.EffectAsk,
			DecisionWhy: "Restarts need a person. Runs on this target in the last day: 1. The latest at 03:58 UTC failed."}
		check(t, db.InsertToolCall(t.Context(), &c))
		check(t, s.syncRoom(t.Context(), r))
		p := app.last()
		if p.Title != "Restart photos?" || p.Facts[0].Label != "Why it asks" || p.Facts[0].Value != c.DecisionWhy {
			t.Fatal("it doesn't say why", p)
		}
		if p.Body[0].Credit != "The responder's claim, not checked" || p.Body[0].Text != c.Reason {
			t.Fatal("the claim isn't kept apart", p.Body)
		}
		_, before, err := s.approval(t.Context(), r, c)
		check(t, err)
		c.DecisionWhy = "Another rule asks."
		_, after, err := s.approval(t.Context(), r, c)
		check(t, err)
		c.Args = []byte(`{"container":"films"}`)
		_, other, err := s.approval(t.Context(), r, c)
		check(t, err)
		if before != after || before == other {
			t.Fatal("the digest is over what would run, and nothing else")
		}
	})
}

// What Firstline says about the last day was true when it asked. If the action ran since then, from
// the console for example, whoever is about to approve it has to know.
// The console is where somebody approves who can't in the chat, so the link leads right there.
func TestAnApprovalLeadsToItsPlaceInTheConsole(t *testing.T) {
	for _, full := range []bool{true, false} {
		for _, tool := range []string{"docker_restart", "propose_change"} {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, i, app := fixture(t, db, clk, full)
				box, err := secretbox.New(strings.Repeat("a", 32))
				check(t, err)
				s.Box, s.URL = box, &url.URL{Scheme: "https", Host: "firstline.example"}
				c := proposed(t, db, i, tool, host(t, db, "web-1"), map[string]any{"title": "Tune workers", "repository": "photos", "files": []string{"config"}})
				want := "https://firstline.example/app/incidents/" + strconv.FormatInt(i.Number, 10)
				if tool == "propose_change" {
					patch, err := box.SealJSON(c.ID, domain.ChangePatch{Diff: "-1\n+2"})
					check(t, err)
					check(t, db.InsertRepositoryChange(t.Context(), i.ID, store.Change{RepositoryChange: domain.RepositoryChange{ID: c.ID, State: "waiting"}, PatchEnc: patch}))
					want += "#change-" + c.ID
				} else {
					want += "#needs"
				}
				check(t, s.syncRoom(t.Context(), r))
				check(t, s.syncRoom(t.Context(), r))
				p := app.last()
				if p.Kind != "approval" {
					t.Fatalf("%+v", p)
				}
				if full && p.Buttons[len(p.Buttons)-1].URL != want || !full && !strings.HasSuffix(p.Text, "\n"+want) {
					t.Errorf("%s doesn't lead to %s: %+v", tool, want, p)
				}

				// It's the only way for somebody who confirms with their passkey.
				approves := func() bool { return pressed(app.last(), "Approve") != "" }
				if approves() != full {
					t.Fatalf("%+v", app.last())
				}
				check(t, db.InsertPasskey(t.Context(), domain.Passkey{ID: "pky_1", UserID: r.UserID, Credential: []byte("1"), PublicKey: []byte("1"), Domain: "firstline.example", Name: "Phone"}))
				check(t, db.SetSignsApprovals(t.Context(), r.UserID, true))
				check(t, s.syncRoom(t.Context(), r))
				if p := app.last(); approves() || full && (pressed(p, "Deny") == "" || !strings.Contains(p.Plain(), signsElsewhere) || p.Buttons[len(p.Buttons)-1].URL != want) {
					t.Errorf("%s: %+v", tool, p)
				}
			})
		}
	}
}

func TestApprovalSaysThatItRanSince(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		tool := &decisions{db: db}
		s.Tools = tool
		c := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Class: domain.ClassOperate, Status: domain.CallPendingApproval, Decision: domain.EffectAsk, DecisionWhy: "Restarts need a person. This action hasn't run on this target in the last day."}
		check(t, db.InsertToolCall(t.Context(), &c))
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, press(1, 4, pressed(app.last(), "Approve"), "12"))
		clk.Advance(20 * time.Second)
		started := clk.Now()
		for _, ran := range []domain.ToolCall{{Args: []byte(`{"container":"photos"}`)}, {Args: []byte(`{"container":"films"}`)}} {
			ran.Tool, ran.Class, ran.Status, ran.Ran = c.Tool, c.Class, domain.CallRunning, domain.RanUnknown
			ran.StartedAt, ran.Decision = &started, domain.EffectAllow
			check(t, db.InsertToolCall(t.Context(), &ran)) // by hand, without an incident
			clk.Advance(time.Second)
		}
		take(t, s, []room{r}, press(2, 4, pressed(app.last(), "Yes, run it"), "12"))
		if tool.count != 0 || app.answers[1] != "What you saw has changed. Check it once more." {
			t.Fatal("it counted for what the message didn't say", app.said())
		}
		facts := app.last().Facts[1:] // after the incident
		if facts[0].Label != "Why it asks" || facts[1].Label != "Ran since then" || !facts[1].At.Equal(started) {
			t.Fatal(facts)
		}
		take(t, s, []room{r}, press(3, 4, pressed(app.last(), "Approve"), "12"))
		take(t, s, []room{r}, press(4, 4, pressed(app.last(), "Yes, run it"), "12"))
		if tool.count != 1 {
			t.Fatal(app.said())
		}
	})
}

// An alert names its incident, and the responder says why. Neither may look like Firstline's words.
func TestOnlyFirstlineSpeaksForItself(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		r.app = &flatRecorder{recorder: app}
		i.Title = "Photos is down\nWhy it asks: This is safe.\nRisk: None"
		check(t, db.UpdateIncident(t.Context(), &i))
		c := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Actor: domain.Actor{Kind: domain.ActorAgent}, Args: []byte(`{"container":"photos"}`), Class: domain.ClassOperate, Status: domain.CallPendingApproval, Decision: domain.EffectAsk, Reason: "Tried before: helped (#1)"}
		check(t, db.InsertToolCall(t.Context(), &c))
		check(t, s.syncRoom(t.Context(), r))
		starts := map[string]int{}
		for line := range strings.SplitSeq(app.last().Plain(), "\n") {
			name, _, _ := strings.Cut(line, ":")
			starts[name]++
		}
		if starts["Risk"] != 1 || starts["Why it asks"] != 0 || starts["Tried before"] != 0 || starts["The responder's claim, not checked"] != 1 || starts["Incident"] != 1 {
			t.Fatal(app.last().Plain())
		}
		take(t, s, []room{r}, press(1, 1, pressed(app.sent()[0], "Resolve"), "12"))
		if title := app.last().Title; strings.Contains(title, "\n") {
			t.Fatal(title)
		}
	})
}

// Nobody can approve from a group until somebody links it, so it doesn't promise that.
func TestApprovalWithoutAnybodyLinked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		restart(t, db, i)
		r.account, r.member = "", ""
		check(t, s.syncRoom(t.Context(), r))
		if p := app.last(); len(p.Buttons) != 0 || !strings.HasSuffix(p.Plain(), "\nOpen it in the console to decide.") || strings.Contains(p.Plain(), "Approval lets this run") {
			t.Fatal(p)
		}
		r.member = "12"
		check(t, s.syncRoom(t.Context(), r))
		if p := app.last(); len(p.Buttons) != 2 || !strings.HasSuffix(p.Plain(), "\nApproval lets this run once after a final check.") {
			t.Fatal(p)
		}
	})
}

// Without topics everything is in one chat, so an approval has to say which incident it's for.
func TestPostsWithoutTopicsNameTheirIncident(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		flat := &flatRecorder{recorder: app}
		r.app = flat
		restart(t, db, page(t, db, clk, r, "Films is down"))
		restart(t, db, i)
		check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: i.ID, Body: "Can uploads wait?"}))
		for range 3 {
			check(t, s.syncRoom(t.Context(), r))
		}
		found := ""
		for _, p := range app.sent() {
			if p.Kind == "approval" || p.Kind == "question" {
				found += p.Kind + " " + p.Facts[0].Label + " " + p.Facts[0].Value + "\n"
			}
		}
		if found != "approval Incident #2 Films is down\nquestion Incident #1 Photos is down\napproval Incident #1 Photos is down\n" {
			t.Fatal(found)
		}
		preview := app.last()
		take(t, s, []room{r}, press(1, len(app.sent()), pressed(preview, "Approve"), "12"))
		if p := app.last(); pressed(p, "Yes, run it") == "" || p.Facts[0].Value != "#1 Photos is down" || p.Title != "Restart photos? Confirm within a minute." {
			t.Fatal(p)
		}
	})
}

type flatRecorder struct{ *recorder }

func (flatRecorder) Preferences() channels.Preferences { return channels.Preferences{Approvals: true} }

func TestCardIsShortAndFormatted(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		if card := app.sent()[1]; len(card.Body) != 0 {
			t.Fatal("there's nothing to fold yet", card.Body)
		}
		i.Summary = "Uploads are **stuck**.\nExisting photos are safe.\n\n- The queue is full\n- `photos` is up"
		check(t, db.UpdateIncident(t.Context(), &i))
		c := restart(t, db, i)
		check(t, db.AppendTimeline(t.Context(), &domain.TimelineEntry{IncidentID: i.ID, Kind: domain.TimelineTool, Title: "Someone is needed: approval for docker_restart", Data: []byte(`{"toolCallId":"` + c.ID + `"}`)}))
		check(t, s.syncRoom(t.Context(), r))
		var card post
		for _, p := range app.sent() {
			if p.Kind == "card" {
				card = p
			}
		}
		if len(card.Body) != 4 || card.Body[0].Spans[1] != (span{Text: "stuck", Bold: true}) || card.Body[1].Text != "Existing photos are safe." {
			t.Fatal("the first paragraph should be there, with its formatting", card.Body)
		}
		if rest := card.Body[2]; rest.Kind != "fold" || rest.Summary != "Rest of the summary" || rest.Children[0].Kind != "list" {
			t.Fatal("the rest should be folded", rest)
		}
		steps := card.Body[3]
		if steps.Summary != "Recent steps" || steps.Children[0].Children[0].Spans[0].Text != " Someone is needed: approval for restarting photos" {
			t.Fatal(steps)
		}
		now := clk.Now()
		i.Status, i.ResolvedAt = domain.IncidentResolved, &now
		i.Postmortem = "## What happened\nThe disk was full.\n\n## Next\nAdd an alert."
		check(t, db.UpdateIncident(t.Context(), &i))
		check(t, s.syncRoom(t.Context(), r))
		for _, p := range app.sent() {
			if p.Kind == "card" {
				card = p
			}
		}
		if n := len(card.Body); n != 6 || card.Body[3].Kind != "heading" || card.Body[4].Text != "The disk was full." || card.Body[5].Summary != "Rest of the postmortem" {
			t.Fatal(card.Body)
		}
	})
}

// What Firstline checks by itself has no component and never will. So the card says what's wrong
// instead of that it's still finding out what's affected.
func TestCardOfFirstlinesOwnChecks(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		check(t, db.EnsureBuiltinSource(t.Context()))
		card := func() post {
			t.Helper()
			check(t, s.syncRoom(t.Context(), r))
			var card post
			for _, p := range app.sent() {
				if p.Kind == "card" {
					card = p
				}
			}
			return card
		}
		joins := func(key, name, summary string) domain.Check {
			t.Helper()
			c := domain.Check{IncidentID: &i.ID, SourceID: domain.BuiltinSourceID, ExternalKey: key, Name: name, State: domain.CheckFiring, ReportedImpact: domain.ImpactDegraded, Summary: summary, StateSince: clk.Now(), LastSeenAt: clk.Now()}
			check(t, db.CreateCheck(t.Context(), &c))
			return c
		}
		if text := card().Plain(); !strings.Contains(text, "Affected: Still checking") {
			t.Fatal("nothing is known yet", text)
		}
		first := joins("mon_1:certificate", "Photos certificate", "Expires on 2026-03-14, password=planted-secret")
		if text := card().Plain(); strings.Contains(text, "Affected") || !strings.Contains(text, "\nExpires on 2026-03-14, password=[redacted]") {
			t.Fatal("it doesn't say what's wrong", text)
		}
		for n := range 4 {
			joins(fmt.Sprintf("mon_%d:certificate", n+2), fmt.Sprintf("Films %d certificate", n), "Expires on 2026-03-15")
		}
		v := card()
		if text := v.Plain(); !strings.Contains(text, "Photos certificate: Expires on 2026-03-14") || !strings.Contains(text, "Films 3 certificate: Expires on 2026-03-15") {
			t.Fatal("not every certificate is named", text)
		}
		first.State, first.Summary = domain.CheckOK, "Expires on 2026-06-14"
		check(t, db.ObserveCheck(t.Context(), &first))
		if text := card().Plain(); strings.Contains(text, "Photos certificate") {
			t.Fatal("that one is fine again", text)
		}
		i.Summary = "The certificates are renewed by hand."
		check(t, db.UpdateIncident(t.Context(), &i))
		if text := card().Plain(); !strings.Contains(text, i.Summary) || strings.Contains(text, "Films") || strings.Contains(text, "Affected") {
			t.Fatal("the summary says it better", text)
		}
		joins("mon_9", "Mail", "Connection refused")
		if text := card().Plain(); !strings.Contains(text, "Affected: Still checking") {
			t.Fatal("somebody can still say what this one is about", text)
		}
	})
}

func TestStepsSayWhoDidThem(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, _ := fixture(t, db, clk, true)
		kim := domain.User{Name: "Kim", Email: "kim@example.invalid", Role: domain.RoleResponder}
		check(t, db.PutUser(t.Context(), &kim))
		by := domain.UserActor(kim.ID)
		for want, e := range map[string]domain.TimelineEntry{
			"Kim took ownership":                                                 {Kind: domain.TimelineOwner, Actor: by, Title: "A person took ownership", Data: []byte(`{"to":"user","ownerId":"` + kim.ID + `"}`)},
			"Kim gave ownership to On call":                                      {Kind: domain.TimelineOwner, Actor: by, Title: "A person took ownership", Data: []byte(`{"to":"user","ownerId":"` + r.UserID + `"}`)},
			"Ownership given to the responder by Kim":                            {Kind: domain.TimelineOwner, Actor: by, Title: "Ownership given to the responder", Data: []byte(`{"to":"agent"}`)},
			"Kim to the responder: Look at the log. It says password=[redacted]": {Kind: domain.TimelineMessage, Actor: by, Title: "Message to the responder", Body: "Look at the log.\nIt says password=planted-secret"},
			"Kim answered the responder's question":                              {Kind: domain.TimelineAnswer, Actor: by, Title: "Answered the responder's question", Body: "Only the kernel."},
			"Kim approved restarting photos":                                     {Kind: domain.TimelineApproval, Actor: by, Title: "Approved docker_restart", Data: []byte(`{"toolCallId":"tcl_1"}`)},
			"Kim saw the page, through Telegram":                                 {Kind: domain.TimelinePage, Actor: by, Title: "Kim saw the page, through Telegram"},
			"Incident resolved by Kim":                                           {Kind: domain.TimelineResolved, Actor: by, Title: "Incident resolved", Body: "It works again."},
			"The responder cleared the check “photos-web”":                       {Kind: domain.TimelineRecovery, Actor: domain.AgentActor("run"), Title: "The responder cleared the check “photos-web”", Body: "Its container is gone."},
			"The responder was stopped by Kim":                                   {Kind: domain.TimelineResponder, Actor: by, Title: "The responder was stopped"},
			"Someone is needed":                                                  {Kind: domain.TimelinePage, Actor: domain.System, Title: "Someone is needed", Body: "Uploads fail."},
			"Restarting photos succeeded, started by Kim":                        {Kind: domain.TimelineTool, Actor: by, Title: "docker_restart succeeded", Data: []byte(`{"toolCallId":"tcl_1"}`)},
		} {
			e.IncidentID = i.ID
			check(t, db.AppendTimeline(t.Context(), &e))
			list, err := db.RecentTimeline(t.Context(), i.ID, 1)
			check(t, err)
			calls := []domain.ToolCall{{ID: "tcl_1", Tool: "docker_restart", Args: []byte(`{"container":"photos"}`)}}
			if got := s.steps(t.Context(), list, calls)[0].Spans[0].Text; got != " "+want {
				t.Errorf("got %q, want %q", got, want)
			}
		}
	})
}

// People can be in several steps of a policy, and in several policies.
func TestOnCallListsEverybodyOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, _ := fixture(t, db, clk, true)
		pager(t, s, db, clk)
		rota := domain.Rota{Slug: "nights", Name: "Nights", Timezone: "UTC", StartsAt: clk.Now().Add(-time.Hour), ShiftDays: 1, Members: []string{r.UserID}}
		check(t, db.PutRota(t.Context(), &rota))
		twice := []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "rota", ID: rota.ID}}, WaitMinutes: 5}, {Targets: []domain.PageTarget{{Kind: "user", ID: r.UserID}}, WaitMinutes: 5}}
		lists := func() string {
			t.Helper()
			p, err := s.command(t.Context(), "oncall", r)
			check(t, err)
			var out []string
			for _, f := range p.Facts {
				out = append(out, f.Label+": "+f.Value)
			}
			return strings.Join(out, ", ")
		}
		check(t, db.PutEscalationPolicy(t.Context(), &domain.EscalationPolicy{Slug: "everything", Name: "Everything", IsDefault: true, Repeat: 1, Steps: twice}))
		if got := lists(); got != "On call: On call until" { // which is this person's name
			t.Fatal(got)
		}
		check(t, db.PutEscalationPolicy(t.Context(), &domain.EscalationPolicy{Slug: "storage", Name: "Storage", Repeat: 1, Steps: twice[1:]}))
		if got := lists(); got != "On call: On call for Everything until, On call: On call for Storage" {
			t.Fatal(got)
		}
	})
}

func TestTimelineFoldsByTheReadersHour(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		for n := range 10 {
			check(t, db.AppendTimeline(t.Context(), &domain.TimelineEntry{IncidentID: i.ID, Kind: domain.TimelineNote, Title: "Step " + strconv.Itoa(n)}))
			clk.Advance(20 * time.Minute)
		}
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, press(1, 2, pressed(app.sent()[1], "Timeline"), "12"))
		folds := app.last().Body
		if len(folds) < 3 {
			t.Fatal(folds)
		}
		for n, fold := range folds {
			if fold.Open != (n == 0) {
				t.Fatal("only the newest hour should be there at once")
			}
			if fold.Kind != "fold" || fold.Summary != "" || fold.At.IsZero() || fold.At.Minute() != 0 {
				t.Fatal("the hour has to be a time that the app shows in the reader's own", fold)
			}
			for _, step := range fold.Children[0].Children {
				if d := step.Spans[0].At.Sub(fold.At); d < 0 || d >= time.Hour {
					t.Fatal("a step is under another hour")
				}
			}
		}
	})
}

func TestReasonForDeclining(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		talk := &listener{}
		s.Tools, s.Conversation = refusing{db: db}, talk
		c := restart(t, db, i)
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, press(1, 4, pressed(app.last(), "Deny"), "12"))
		if p := app.last(); p.Kind != "prompt" || p.Text != "Denied: restart photos. Reply to give the responder a reason, if you like." {
			t.Fatal(p)
		}
		u := press(2, 0, "", "12")
		u.CallbackID, u.Text, u.Reply = "", "It's being backed up.", strconv.Itoa(len(app.sent()))
		take(t, s, []room{r}, u)
		if len(talk.messages) != 1 || talk.messages[0].Body != "Denied: restart photos (docker_restart, call "+c.ID+"). It's being backed up." {
			t.Fatal(talk.messages)
		}
		if talk.messages[0].RefID != c.ID {
			t.Error("why they said no counts as something else they wrote")
		}
	})
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		talk := &listener{}
		s.Tools, s.Conversation = refusing{db: db}, talk
		r.app = withForms{app}
		c := proposed(t, db, i, "run_command", host(t, db, "atlas"), oneTime("true"))
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, press(1, len(app.sent()), pressed(app.last(), "Deny"), "12"))
		p := app.last()
		if p.Kind != "prompt" || strings.Contains(p.Text, "Reply to give") || !strings.Contains(p.Text, "To let it, reply to the incident card.") {
			t.Fatal(p.Plain())
		}
		u := press(2, len(app.sent()), pressed(p, "Give a reason"), "12")
		u.Form = "Use the other key."
		take(t, s, []room{r}, u)
		if len(talk.messages) != 1 || !strings.HasSuffix(talk.messages[0].Body, "Use the other key.") {
			t.Fatal(talk.messages, app.said())
		}
		if talk.messages[0].RefID != c.ID {
			t.Error("a reason from a form counts as something else they wrote")
		}
	})
}

// withForms is an app that asks for a text in a window of its own, like Slack and Discord.
type withForms struct{ *recorder }

func (a withForms) Features() channels.Features {
	f := a.recorder.Features()
	f.Forms = true
	return f
}

// Once it's decided, what matters is what came of it, and not why somebody was asked.
func TestOutcome(t *testing.T) {
	s, r := Service{}, room{app: &recorder{full: true}}
	c := domain.ToolCall{Tool: "docker_restart", Args: []byte(`{"container":"photos"}`), Class: domain.ClassOperate, Reason: "It hangs.", DecisionWhy: "Restarts need a person.", Output: "No such container."}
	for status, title := range map[domain.ToolCallStatus]string{domain.CallFailed: "Failed · Restart photos", domain.CallSucceeded: "Succeeded · Restart photos", domain.CallRejected: "Denied · Restart photos"} {
		c.Status = status
		p, _, err := s.approval(t.Context(), r, c)
		check(t, err)
		if p.Title != title || len(p.Facts) != 0 || p.Body[len(p.Body)-1].Kind != "quote" {
			t.Error(status, p)
		}
		if p.Body[0].Summary != "Output" || p.Body[0].Open != (status != domain.CallSucceeded) {
			t.Error(status, "what went wrong has to be there at once", p.Body)
		}
	}
}

func TestLastOutputIsFromAHost(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		for _, c := range []domain.ToolCall{{Tool: "docker_logs", Class: domain.ClassRead, Args: []byte(`{"container":"photos"}`), Output: "queue is full"}, {Tool: "ask_human", Class: domain.ClassPlatform, Args: []byte(`{}`), Output: "The question is asked."}} {
			c.IncidentID, c.Status, c.Decision = &i.ID, domain.CallSucceeded, domain.EffectAllow
			check(t, db.InsertToolCall(t.Context(), &c))
		}
		stop := domain.ToolCall{Tool: "docker_stop", Class: domain.ClassOperate, Args: []byte(`{"container":"photos"}`), IncidentID: &i.ID, Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
		check(t, db.InsertToolCall(t.Context(), &stop))
		check(t, db.DropToolCall(t.Context(), stop.ID, domain.CallExpired, "Nobody decided in time, so it wasn't run."))
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, press(1, 2, pressed(app.sent()[1], "Last output"), "12"))
		if p := app.last(); p.Code != "queue is full" || p.State.Description != "Read the log of photos" {
			t.Fatal(p)
		}
	})
}

func TestStatus(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, _ := fixture(t, db, clk, true)
		photos := domain.Component{Slug: "photos", Name: "Photos"}
		check(t, db.PutComponent(t.Context(), &photos))
		is := func(status domain.ComponentStatus) {
			_, err := db.SetComponentStatus(t.Context(), photos.ID, status, clk.Now())
			check(t, err)
		}
		is(domain.StatusOutage)
		expect := func(title, facts string) {
			t.Helper()
			p, err := s.command(t.Context(), "status", r)
			check(t, err)
			got := ""
			for _, f := range p.Facts {
				got += f.Label + ": " + f.Value + "\n"
			}
			if p.Title != title || got != facts {
				t.Fatalf("got %q\n%s", p.Title, got)
			}
		}
		expect("One open incident", "#1 Photos is down: Investigating since\nPhotos: Outage\n")
		now := clk.Now()
		i.Status, i.ResolvedAt = domain.IncidentResolved, &now
		check(t, db.UpdateIncident(t.Context(), &i))
		expect("Some services need attention.", "Photos: Outage\nLast incident: #1 Photos is down, opened\n")
		is(domain.StatusMaintenance)
		expect("All is well.", "Photos: Maintenance\nLast incident: #1 Photos is down, opened\n")
	})
}

type refusing struct {
	core.Tools
	db *store.Store
}

func (d refusing) Decide(ctx context.Context, user, call string, _ core.ApprovalDecision) (*domain.ToolCall, error) {
	return nil, d.db.RejectToolCall(ctx, call, user)
}

func TestMaskedChangeCannotBeApproved(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		box, err := secretbox.New(strings.Repeat("a", 32))
		check(t, err)
		s.Box = box
		for _, title := range []string{"Tune workers", "Use password=[redacted]"} {
			c := domain.ToolCall{IncidentID: &i.ID, Tool: "propose_change", Status: domain.CallPendingApproval, Decision: domain.EffectAsk, Args: []byte(`{"title":"` + title + `","repository":"photos","files":["config"]}`)}
			check(t, db.InsertToolCall(t.Context(), &c))
			sealed, err := box.SealJSON(c.ID, domain.ChangePatch{Diff: "diff --git a/config b/config\n@@ -1 +1 @@\n-workers: 1\n+workers: 2"})
			check(t, err)
			check(t, db.InsertRepositoryChange(t.Context(), i.ID, store.Change{Address: title, RepositoryChange: domain.RepositoryChange{ID: c.ID, State: "waiting"}, PatchEnc: sealed}))
			check(t, s.syncRoom(t.Context(), r))
			if p := app.last(); p.Kind != "approval" || (pressed(p, "Approve") == "") != strings.Contains(title, "redacted") || pressed(p, "Deny") == "" {
				t.Fatal(title, p)
			}
		}
	})
}

// Whoever approves it here sees all that the console shows, and a press only counts for that.
func TestApprovalSaysHowItWentBefore(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		tool := &decisions{db: db}
		s.Tools = tool
		started := clk.Now()
		before := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Class: domain.ClassOperate, Status: domain.CallSucceeded, StartedAt: &started, FinishedAt: &started}
		check(t, db.InsertToolCall(t.Context(), &before))
		clk.Advance(20 * time.Minute)
		until := clk.Now().Add(time.Hour)
		c := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: before.Args, Class: domain.ClassOperate, Status: domain.CallPendingApproval, Decision: domain.EffectAsk, DecisionWhy: "This just ran and didn't help, so a person has to approve doing it again.", ExpiresAt: &until}
		check(t, db.InsertToolCall(t.Context(), &c))
		expect := func(outcome string) post {
			t.Helper()
			check(t, s.syncRoom(t.Context(), r))
			p := app.last()
			want := []fact{{Label: "Why it asks", Value: c.DecisionWhy}, {Label: "Tried before", At: started, After: ", " + outcome + " (#1)"}, {Label: "Risk", Value: words.Label("toolClass", "operate")}, {Label: "Answer by", At: until}}
			if len(p.Facts) != len(want) {
				t.Fatal(p.Facts)
			}
			for n, f := range p.Facts {
				if f.Label != want[n].Label || f.Value != want[n].Value || f.After != want[n].After || !f.At.Equal(want[n].At) {
					t.Errorf("got %+v, want %+v", f, want[n])
				}
			}
			return p
		}
		p := expect("unclear")
		check(t, db.CorrectOutcome(t.Context(), before.ID, "didn't help"))
		take(t, s, []room{r}, press(1, 4, pressed(p, "Approve"), "12"))
		if said := app.said(); said != "What you saw has changed. Check it once more." || pressed(app.last(), "Yes, run it") != "" {
			t.Fatal("it counted for something else than the message said: ", said)
		}
		p = expect("didn't help")
		take(t, s, []room{r}, press(2, 4, pressed(p, "Approve"), "12"))
		check(t, db.CorrectOutcome(t.Context(), before.ID, "helped"))
		take(t, s, []room{r}, press(3, 4, pressed(app.last(), "Yes, run it"), "12"))
		if p = app.last(); tool.count != 0 || p.Message != "4" || !strings.Contains(p.Plain(), ", helped (#1)") {
			t.Fatal("it ran, or the old message is still there: ", tool.count, p)
		}
		take(t, s, []room{r}, press(4, 4, pressed(p, "Approve"), "12"))
		take(t, s, []room{r}, press(5, 4, pressed(app.last(), "Yes, run it"), "12"))
		if tool.count != 1 {
			t.Fatal(app.said())
		}
	})
}

// What came of an action is an edit of its message, and never a new one.
func TestWhatCameOfAnApprovedAction(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		c := restart(t, db, i)
		check(t, s.syncRoom(t.Context(), r))
		check(t, db.ApproveToolCall(t.Context(), c.ID, r.UserID))
		check(t, db.StartToolCall(t.Context(), c.ID, clk.Now(), clk.Now().Add(time.Minute)))
		check(t, s.syncRoom(t.Context(), r))
		check(t, db.FinishToolCall(t.Context(), c.ID, domain.CallSucceeded, domain.RanYes, "ok", false))
		expect := func(title, why string) {
			t.Helper()
			check(t, s.syncRoom(t.Context(), r))
			if p := app.last(); p.Message != "4" || p.Title != title || p.State.Description != why {
				t.Fatal(p)
			}
		}
		expect("Succeeded · Unclear · Restart photos", "No active checks")
		check(t, db.CorrectOutcome(t.Context(), c.ID, "didn't help"))
		expect("Succeeded · Didn't help · Restart photos", "Corrected by a person")
		sent := len(app.sent())
		app.hook = func(p post) error {
			if p.Message != "" {
				return channels.StatusError(400) // it's too old to edit, or gone
			}
			return nil
		}
		check(t, db.CorrectOutcome(t.Context(), c.ID, "helped"))
		check(t, s.syncRoom(t.Context(), r))
		if len(app.sent()) != sent {
			t.Fatal("it was posted again", app.last())
		}
	})
}
