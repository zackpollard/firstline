package chat

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// An app that didn't hear in time brings a press again, perhaps to another replica. It counts once, and
// nobody is told that their button was already used.
func TestAnEventThatComesTwice(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		q := domain.Question{IncidentID: i.ID, Body: "Which disk is new?", Options: []string{"The first", "The second"}}
		check(t, db.InsertQuestion(t.Context(), &q))
		check(t, s.syncRoom(t.Context(), r))
		other := &Service{DB: db, Clock: clk, Log: s.Log, Ready: s.Ready, Conversation: s.Conversation}
		n := len(app.sent())
		u := press(0, n, pressed(app.last(), "The first"), "12")
		u.Event = "press-1"
		var both sync.WaitGroup
		for _, s := range []*Service{s, other} {
			both.Go(func() {
				if err := s.consume(t.Context(), "bot", []room{r}, u); err != nil {
					t.Error(err)
				}
				s.replies.Wait()
			})
		}
		both.Wait()
		if got, err := db.Question(t.Context(), q.ID); err != nil || got.Answer != "The first" {
			t.Error("the answer is", got, err)
		}
		if said := app.said(); said != "Answer sent." {
			t.Errorf("they were told %q", said)
		}

		talk := &listener{}
		s.Conversation = talk
		text := says(0, 2, "Leave the disk alone.")
		text.Event = "text-1"
		for range 2 {
			take(t, s, []room{r}, text)
		}
		text.Event = "text-2" // they wrote it once more
		take(t, s, []room{r}, text)
		if len(talk.messages) != 2 || talk.messages[0].IncidentID != i.ID {
			t.Errorf("the responder got %+v", talk.messages)
		}
	})
}

// People write to each other all the time in a chat with the bot. That's nobody's business here, so it
// leaves nothing behind and costs the database nothing.
func TestWhatPeopleWriteToEachOther(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, _ := fixture(t, db, clk, true)
		talk := &listener{}
		s.Conversation = talk
		r.address, r.account = "-7", ""
		u := says(0, 0, "Lunch?")
		u.Recipient, u.MessageID = r.address, "900"
		for name, says := range map[string]func(){"to each other": func() {}, "in another thread": func() { u.Thread = "5" }, "in reply to somebody": func() { u.Reply = "899" }} {
			u.Event = name
			says()
			check(t, s.consume(t.Context(), "bot", []room{r}, u))
			if unseen, err := db.ClaimChatEvent(t.Context(), "bot", u.Event); err != nil || !unseen {
				t.Error("it kept what people write", name, err)
			}
		}
		u.Event, u.Thread, u.Reply, u.ToBot = "to the bot", "", "", true
		check(t, s.consume(t.Context(), "bot", []room{r}, u))
		if unseen, err := db.ClaimChatEvent(t.Context(), "bot", u.Event); err != nil || unseen {
			t.Error("what's for the bot would count twice", err)
		}
		if len(talk.messages) > 1 || len(talk.messages) == 1 && talk.messages[0].IncidentID != i.ID {
			t.Errorf("the responder got %+v", talk.messages)
		}
	})
}

// An app can have its own way to write a command. The answer goes where it was asked for, and help
// says it the way people have to write it there.
func TestACommandOfTheApp(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		asks := func(event, name string) post {
			u := says(0, 0, "")
			u.Event, u.Command, u.MessageID, u.Handle = event, name, "", "handle-"+event
			take(t, s, []room{r}, u)
			p := app.last()
			if p.Kind != "notice" || p.Answers.Handle != u.Handle {
				t.Errorf("%s got %+v", name, p)
			}
			return p
		}
		if p := asks("1", "incidents"); p.Title != "One open incident" {
			t.Error("the incidents are", p.Title)
		}
		for n, name := range []string{"help", "start", "restart"} {
			for before, want := range map[string]string{"": "/status  Health", "/bot ": "/bot status  Health"} {
				app.before = before
				if p := asks("help"+before+string(rune('0'+n)), name); !strings.HasPrefix(p.Text, want) || strings.Contains(p.Text, "help") {
					t.Errorf("%s got %q", name, p.Text)
				}
			}
		}
		stranger := says(0, 0, "")
		for _, event := range []string{"8", "9"} { // they wait for an answer each time
			before := len(app.sent())
			stranger.Event, stranger.Command, stranger.Account, stranger.Recipient = event, "status", "55", "-7"
			take(t, s, []room{r}, stranger)
			if p := app.last(); len(app.sent()) != before+1 || p.PrivateTo != "55" || p.Text != "You aren’t linked to this chat." {
				t.Errorf("a stranger got %+v", p)
			}
		}
	})
}

// Some apps can't put the code in a link, so people send it themselves. They hear when it's no good,
// and nobody hears about a link that isn't one.
func TestSendingTheCode(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		code := id.Token("link")
		check(t, db.StartLink(t.Context(), store.ChatLink{Digest: id.Hash(code), User: r.UserID, Bot: "bot", Config: "sealed"}))
		u := says(1, 0, code)
		u.Forwarded = true
		take(t, s, []room{r}, u)
		u = says(2, 0, code)
		u.Recipient = "-7" // a group
		take(t, s, []room{r}, u)
		if account, err := db.LinkedAccount(t.Context(), r.UserID, id.Hash(code)); err != nil || account != "" {
			t.Fatal("it linked", account, err)
		}
		take(t, s, []room{r}, says(3, 0, code+" "))
		if account, err := db.LinkedAccount(t.Context(), r.UserID, id.Hash(code)); err != nil || account != "12" {
			t.Fatal("it didn't link", account, err)
		}
		if p := app.last(); p.PrivateTo != "12" || !strings.HasPrefix(p.Text, "Linked.") {
			t.Error("they got", p)
		}
		take(t, s, []room{r}, says(4, 0, code))
		if p := app.last(); p.PrivateTo != "12" || !strings.HasPrefix(p.Text, "This code is too old") {
			t.Error("they got", p)
		}
	})
}

// With a form, the text comes with the press. It's the same answer as one that was written.
func TestATextInAForm(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		q := domain.Question{IncidentID: i.ID, Body: "Which disk is full?"}
		check(t, db.InsertQuestion(t.Context(), &q))
		check(t, s.syncRoom(t.Context(), r))
		asked := app.sent()
		n := len(asked)
		u := press(0, n, pressed(asked[n-1], "Answer"), "12")
		u.Event, u.Form = "1", "The second"
		take(t, s, []room{r}, u)
		got, err := db.Question(t.Context(), q.ID)
		if err != nil || got.Answer != "The second" || got.AnsweredBy != r.UserID {
			t.Error("the answer is", got, err)
		}
		if len(app.sent()) != n {
			t.Error("it still asks for a reply:", app.last())
		}
	})
}

// In a group, everybody sees the button that asks why somebody denied an action. Only they can say.
func TestOnlyWhoDeniedCanSayWhy(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, _ := fixture(t, db, clk, true)
		talk := &listener{}
		s.Conversation = talk
		c := proposed(t, db, i, "docker_restart", host(t, db, "web-1"), map[string]any{"container": "photos"})
		check(t, db.RejectToolCall(t.Context(), c.ID, r.UserID))
		other := domain.User{Name: "Kim", Email: "kim@example.invalid", Role: domain.RoleAdmin}
		check(t, db.PutUser(t.Context(), &other))
		if err := s.explain(t.Context(), &response{room: r, incident: i.ID}, other, c.ID, "Never mind."); !errors.Is(err, domain.ErrForbidden) || len(talk.messages) != 0 {
			t.Error("somebody else gave the reason:", err, talk.messages)
		}
		owner, err := db.User(t.Context(), r.UserID)
		check(t, err)
		check(t, s.explain(t.Context(), &response{room: r, incident: i.ID}, owner, c.ID, "The backup still runs."))
		if len(talk.messages) != 1 || !strings.HasSuffix(talk.messages[0].Body, "The backup still runs.") {
			t.Error("the responder got", talk.messages)
		}
	})
}
