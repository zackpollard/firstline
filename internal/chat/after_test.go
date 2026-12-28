package chat

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// answering saves what people answer.
type answering struct {
	core.Conversation
	db *store.Store
}

func (a answering) Answer(ctx context.Context, user, question, text string) error {
	return a.db.AnswerQuestion(ctx, question, text, user)
}

func over(t *testing.T, db *store.Store, clk *clock.Fake, i *domain.Incident) {
	t.Helper()
	now := clk.Now()
	i.Status, i.ResolvedAt = domain.IncidentResolved, &now
	check(t, db.UpdateIncident(t.Context(), i))
}

func quietly(t *testing.T, db *store.Store, i domain.Incident, body string, options ...string) domain.Question {
	t.Helper()
	q := domain.Question{IncidentID: i.ID, Body: body, Options: options}
	check(t, db.InsertQuestion(t.Context(), &q))
	check(t, db.QuietQuestion(t.Context(), q.ID))
	return q
}

func labels(p post) string {
	var out []string
	for _, b := range p.Buttons {
		out = append(out, b.Label)
	}
	return strings.Join(out, ", ")
}

// sees syncs, and returns the card as it is then. Nothing but edits may have been sent.
func sees(t *testing.T, s *Service, r room, app *recorder, texts ...string) post {
	t.Helper()
	before := len(app.sent())
	check(t, s.syncRoom(t.Context(), r))
	var card post
	for n, p := range app.sent() {
		if p.Kind == "card" {
			card = p
		}
		if n >= before && p.Message == "" {
			t.Fatal("a new message", p)
		}
	}
	for _, text := range texts {
		if !strings.Contains(card.Plain(), text) {
			t.Fatalf("no %q on the card:\n%s", text, card.Plain())
		}
	}
	return card
}

func says(n int64, reply int, text string) channels.Incoming {
	return channels.Incoming{Update: channels.Update{ID: n, MessageID: strconv.FormatInt(900+n, 10), Recipient: "12", Text: text}, Account: "12", Reply: strconv.Itoa(reply)}
}

func TestAnsweringTheMorningAfter(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		s.Ready = func(context.Context) bool { return false } // nobody has to work on it
		check(t, s.syncRoom(t.Context(), r))
		over(t, db, clk, &i)
		first := quietly(t, db, i, "Did you change anything?", "Yes", "No")
		card := sees(t, s, r, app, "When you have time", "Did you change anything?")
		if got := labels(card); got != "Yes, No, Other answer" {
			t.Fatal(got)
		}
		clk.Advance(5 * 24 * time.Hour)
		quietly(t, db, i, "Is the disk new?\n\nIts serial number is unknown.")
		card = sees(t, s, r, app, "1. Did you change anything?", "2. Is the disk new?")
		if got := labels(card); got != "1: Yes, 1: No, 1: Other answer, 2: Answer" {
			t.Fatal(got)
		}
		take(t, s, []room{r}, says(1, 2, "It is."))
		if !strings.Contains(app.last().Text, "Several questions wait there") {
			t.Fatal("nobody knows which one that answers", app.last())
		}
		take(t, s, []room{r}, press(2, 2, pressed(card, "2: Answer"), "12"))
		prompt := app.last()
		if prompt.Kind != "prompt" || !strings.Contains(prompt.Plain(), "Is the disk new?") {
			t.Fatal("it doesn't say what is being answered", prompt)
		}
		take(t, s, []room{r}, says(3, len(app.sent()), "It's from March."))
		card = sees(t, s, r, app, "On call: It's from March.", "When you have time")
		if got := labels(card); got != "1: Yes, 1: No, 1: Other answer" {
			t.Fatal(got)
		}
		take(t, s, []room{r}, says(4, 2, "Only the kernel.")) // there's one left, so it's about that
		card = sees(t, s, r, app, "\nAnswered\n", "On call: Only the kernel.")
		if q, err := db.Question(t.Context(), first.ID); err != nil || q.Answer != "Only the kernel." || q.AnsweredVia != "Example" || len(card.Buttons) != 0 {
			t.Fatal(q, err, labels(card))
		}
		clk.Advance(25 * time.Hour)
		if left, err := db.ChatIncidents(t.Context(), r.ID, r.rev); err != nil || len(left) != 0 {
			t.Fatal("there's nothing left to follow", left, err)
		}
	})
}

// One that was asked before the end has a message of its own, and keeps its buttons.
func TestAQuietQuestionOutlivesItsIncident(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		q := quietly(t, db, i, "Did you change anything?", "Yes", "No")
		check(t, s.syncRoom(t.Context(), r))
		asked := app.last()
		over(t, db, clk, &i)
		sees(t, s, r, app, "Did you change anything?")
		take(t, s, []room{r}, press(1, 4, pressed(asked, "Yes"), "12"))
		if said := app.said(); said != "Answer saved." {
			t.Fatal(said)
		}
		sees(t, s, r, app, "On call: Yes")
		if p := app.last(); p.Kind != "question" || !strings.HasSuffix(p.Plain(), "Did you change anything?\nOn call: Yes") || len(p.Buttons) != 0 {
			t.Fatal(p)
		}
		if after, err := db.Question(t.Context(), q.ID); err != nil || after.AnsweredBy != r.UserID {
			t.Fatal(after, err)
		}
	})
}

// A note asks nothing. Once its incident is over there's nothing to press, and it still holds.
func TestANoteLosesItsButton(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		quietly(t, db, i, "Note after recovery: the disk is 80% full.", domain.Noted)
		check(t, s.syncRoom(t.Context(), r))
		if p := app.last(); p.Kind != "question" || len(p.Buttons) == 0 {
			t.Fatal(p)
		}
		over(t, db, clk, &i)
		if _, err := db.WithdrawStaleQuestions(t.Context()); err != nil {
			t.Fatal(err)
		}
		if card := sees(t, s, r, app); strings.Contains(card.Plain(), "When you have time") {
			t.Error(card.Plain())
		}
		if p := app.last(); p.Kind != "question" || len(p.Buttons) != 0 || !strings.HasSuffix(p.Plain(), "the disk is 80% full.") {
			t.Error(p)
		}
		clk.Advance(time.Minute)
		i.Status, i.ResolvedAt, i.ActiveSince = domain.IncidentInvestigating, nil, clk.Now()
		check(t, db.UpdateIncident(t.Context(), &i))
		before := len(app.sent())
		sees(t, s, r, app)
		for _, p := range app.sent()[before:] {
			if p.Kind == "question" {
				t.Error("nobody took the note back", p)
			}
		}
	})
}

// The rights of the moment count, not those from when the card was sent.
func TestOnlyWhoMayAnswersAfterTheEnd(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		check(t, s.syncRoom(t.Context(), r))
		over(t, db, clk, &i)
		q := quietly(t, db, i, "Did you change anything?", "Yes", "No")
		card := sees(t, s, r, app)
		as := func(role domain.Role, disabled bool) {
			t.Helper()
			user, err := db.User(t.Context(), r.UserID)
			check(t, err)
			user.Role, user.Disabled = role, disabled
			check(t, db.PutUser(t.Context(), &user))
		}
		still := func(who string) {
			t.Helper()
			if now, err := db.Question(t.Context(), q.ID); err != nil || now.Status != domain.QuestionOpen {
				t.Fatal(who, " answered it: ", now, err)
			}
		}
		as(domain.RoleViewer, false)
		take(t, s, []room{r}, press(1, 2, pressed(card, "Yes"), "12"))
		take(t, s, []room{r}, says(2, 2, "Only the kernel."))
		still("a viewer")
		as(domain.RoleAdmin, true)
		take(t, s, []room{r}, press(3, 2, pressed(card, "Yes"), "12"))
		take(t, s, []room{r}, says(4, 2, "Only the kernel."))
		still("somebody whose account is off")
		as(domain.RoleResponder, false)
		take(t, s, []room{r}, press(5, 2, pressed(card, "Yes"), "13"))
		still("somebody else")
		take(t, s, []room{r}, press(6, 2, pressed(card, "Yes"), "12"))
		if now, err := db.Question(t.Context(), q.ID); err != nil || now.Answer != "Yes" || now.AnsweredBy != r.UserID {
			t.Fatal(now, app.said(), err)
		}
	})
}

// Somebody can delete the card, or the bot may have lost its pin.
func TestACardThatIsGoneAfterTheEnd(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		check(t, s.syncRoom(t.Context(), r))
		app.hook = func(p post) error {
			if p.Message == "2" || p.Kind == "unpin" {
				return channels.StatusError(400)
			}
			return nil
		}
		sent := len(app.sent())
		over(t, db, clk, &i)
		check(t, s.syncRoom(t.Context(), r))
		if len(app.sent()) != sent {
			t.Fatal("nothing is asked, so it isn't worth a new message", app.last())
		}
		quietly(t, db, i, "Did you change anything?", "Yes", "No")
		check(t, s.syncRoom(t.Context(), r))
		card := app.last()
		if len(app.sent()) != sent+1 || card.Kind != "card" || card.Message != "" || pressed(card, "Yes") == "" {
			t.Fatal("the question has nowhere to be answered", card)
		}
		take(t, s, []room{r}, press(1, sent+1, pressed(card, "Yes"), "12"))
		check(t, s.syncRoom(t.Context(), r))
		if card = app.last(); card.Message != strconv.Itoa(sent+1) || !strings.Contains(card.Plain(), "On call: Yes") {
			t.Fatal(card)
		}
		if ch, err := db.Channel(t.Context(), r.ID); err != nil || ch.LastError != "" {
			t.Fatal("there's nothing for its owner to repair: ", ch.LastError, err)
		}
	})
}

// A replica can stop after an edit arrived and before it was written down. The buttons it sent
// work nowhere then, so the next one sends its own.
func TestAnotherReplicaTakesOverTheCard(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		over(t, db, clk, &i)
		q := quietly(t, db, i, "Did you change anything?", "Yes", "No")
		app.after = func(post) { panic("the power went out") }
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("it was written down")
				}
			}()
			_ = s.syncRoom(t.Context(), r)
		}()
		app.after = nil
		lost := app.last()
		next := &Service{DB: db, Clock: clk, Log: s.Log, Ready: s.Ready, Conversation: answering{db: db}}
		card := sees(t, next, r, app, "Did you change anything?")
		take(t, next, []room{r}, press(1, 2, pressed(lost, "Yes"), "12"))
		if now, err := db.Question(t.Context(), q.ID); err != nil || now.Status != domain.QuestionOpen {
			t.Fatal("a button that nobody knows of", now, err)
		}
		take(t, next, []room{r}, press(2, 2, pressed(card, "No"), "12"))
		sees(t, next, r, app, "On call: No")
		sent := len(app.sent())
		for _, replica := range []*Service{s, next} {
			check(t, replica.syncRoom(t.Context(), r))
		}
		if len(app.sent()) != sent {
			t.Fatal("there was nothing new to say", app.last())
		}
	})
}

// Without rich messages everything is unfolded, and what's asked mustn't fall off the end.
func TestALongCardKeepsItsQuestions(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		i.Postmortem = "The disk was full.\n\n" + strings.Repeat("It filled up. ", 400)
		over(t, db, clk, &i)
		quietly(t, db, i, "Did you change anything?", "Yes", "No")
		card := sees(t, s, r, app, "The disk was full.", "Did you change anything?")
		if n := channels.Characters(card.Plain()); n > 3400 {
			t.Fatal(n, "characters")
		}
	})
}

func TestAViewerIsNotAsked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		user, err := db.User(t.Context(), r.UserID)
		check(t, err)
		user.Role = domain.RoleViewer
		check(t, db.PutUser(t.Context(), &user))
		check(t, s.syncRoom(t.Context(), r))
		over(t, db, clk, &i)
		quietly(t, db, i, "Did you change anything?", "Yes", "No")
		if card := sees(t, s, r, app, "Did you change anything?"); len(card.Buttons) != 0 {
			t.Fatal(labels(card))
		}
	})
}

func TestWhatItLearned(t *testing.T) {
	for tool, c := range map[string]struct{ args, output, learned, at string }{
		"update_my_runbook": {`{"component":"photos","version":1,"body":"The queue is slow to start.\nOne restart isn't enough."}`, "Saved version 2.", "One restart isn't enough.", "/app/components/photos#learned"},
		"remember":          {`{"title":"The queue is slow","body":"It took 40 seconds.","kind":"fact","components":["photos"]}`, "Saved mem_1 (unconfirmed), version 1.", "The queue is slow\nIt took 40 seconds.", "/app/memory/mem_1"},
		"update_memory":     {`{"id":"mem_2","version":3,"body":"It took a minute."}`, "Saved mem_2 (unconfirmed), version 4.", "It took a minute.", "/app/memory/mem_2"},
		"mark_practice":     {`{"said":"It's just a drill"}`, "It's recorded as a practice run.", "", ""},
	} {
		t.Run(tool, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, i, app := fixture(t, db, clk, true)
				s.URL = &url.URL{Scheme: "https", Host: "firstline.example"}
				photos := domain.Component{Slug: "photos", Name: "Photos"}
				check(t, db.PutComponent(t.Context(), &photos))
				i.Components = []domain.IncidentComponent{{ComponentID: photos.ID, AddedAt: clk.Now()}}
				check(t, db.UpdateIncident(t.Context(), &i))
				for version, lines := range []string{"The queue is slow to start.", "The queue is slow to start.\nOne restart isn't enough.", "Something else, later."} {
					_, err := db.Rewrite(t.Context(), bus.New(db, s.Log), domain.AgentActor("run"), photos.ID, i, store.Rewrite{Version: version, Body: lines})
					check(t, err)
				}
				check(t, s.syncRoom(t.Context(), r))
				over(t, db, clk, &i)
				call := domain.ToolCall{IncidentID: &i.ID, Actor: domain.ReviewActor(i.ID), Tool: tool, Args: []byte(c.args), Class: domain.ClassPlatform, Status: domain.CallDenied}
				check(t, db.InsertToolCall(t.Context(), &call))
				if card := sees(t, s, r, app); len(card.Body) != 0 || labels(card) != "Open" {
					t.Fatal("nothing was saved, so there's nothing to say", card)
				}
				call.Status, call.Output = domain.CallSucceeded, c.output
				check(t, db.InsertToolCall(t.Context(), &call))
				card := sees(t, s, r, app)
				if c.learned == "" {
					if len(card.Body) != 0 || labels(card) != "Open" {
						t.Fatal("there's nothing to learn from what was staged", card)
					}
					return
				}
				if len(card.Body) != 1 || card.Body[0].Kind != "fold" || !strings.HasSuffix(card.Plain(), "\nWhat it learned\n"+c.learned) {
					t.Fatal(card.Plain())
				}
				at := strings.ReplaceAll("https://firstline.example"+c.at, "/components/photos", "/components/"+photos.ID)
				if labels(card) != "See what it learned, Open" || card.Buttons[0].URL != at {
					t.Fatal(card.Buttons)
				}
			})
		})
	}
}

func TestTakingBackAQuestionEditsItsMessage(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		ctx := t.Context()
		run := domain.Run{IncidentID: i.ID, Status: domain.RunWaiting}
		check(t, db.CreateRun(ctx, &run))
		for _, options := range [][]string{{"Yes", "No"}, {domain.Noted}} {
			q := domain.Question{IncidentID: i.ID, RunID: &run.ID, Body: "Is the disk new?", Options: options}
			check(t, db.InsertQuestion(ctx, &q))
			if q.IsNote() {
				check(t, db.QuietQuestion(ctx, q.ID))
			}
			check(t, s.syncRoom(ctx, r))
			if p := app.last(); p.Kind != "question" || len(p.Buttons) == 0 {
				t.Fatal(p)
			}
			_, err := db.WithdrawQuestion(ctx, i.ID, q.ID)
			check(t, err)
			check(t, db.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: i.ID, Actor: domain.AgentActor(run.ID), Kind: domain.TimelineNote, Title: "Took back a question", Data: []byte(`{"questionId":"` + q.ID + `"}`)}))
			if q.IsNote() {
				clk.Advance(time.Second)
				over(t, db, clk, &i)
			}
			sees(t, s, r, app)
			if p := app.last(); p.Kind != "question" || len(p.Buttons) != 0 || !strings.Contains(p.Plain(), "Not needed any more.") {
				t.Fatal(p)
			}
		}
	})
}
