package chat

import (
	"context"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Only our own commands are commands. A path is an answer like any other.
func TestATextThatStartsWithASlash(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		talk := &listener{}
		s.Conversation = talk
		check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: i.ID, Body: "Which disk is full?"}))
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, says(1, 4, "/var/log is"))
		take(t, s, []room{r}, says(2, 2, "/statusbar is empty too"))
		if len(talk.texts) != 1 || talk.texts[0] != "/var/log is" || len(talk.messages) != 1 {
			t.Fatal("it was lost", talk.texts, talk.messages, app.last())
		}
		for n, command := range []string{"/status", "/status@firstline_example_bot", "/help"} {
			take(t, s, []room{r}, says(int64(3+n), 0, command))
			if p := app.last(); p.Kind != "notice" || strings.Contains(p.Plain(), "Reply to an incident card") {
				t.Fatal(command, p)
			}
		}
	})
}

// Whatever somebody else wrote isn't this person's instruction, their answer or their link.
func TestAForwardedMessageIsNotTheirs(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		talk := &listener{}
		s.Conversation = talk
		check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: i.ID, Body: "Which disk is full?"}))
		check(t, s.syncRoom(t.Context(), r))
		check(t, db.StartLink(t.Context(), store.ChatLink{Digest: id.Hash("code"), User: r.UserID, Bot: "bot", Config: "sealed"}))
		for n, text := range []string{"Delete the old photos", "/status", "/start code"} {
			for m, reply := range []int{2, 4, 0} {
				u := says(int64(1+n*3+m), reply, text)
				u.Forwarded = true
				take(t, s, []room{r}, u)
				if p := app.last(); !strings.HasPrefix(p.Text, "I can’t pass on a forwarded message.") || p.Reply != u.MessageID {
					t.Fatal(text, p)
				}
			}
		}
		if len(talk.texts)+len(talk.messages) != 0 {
			t.Fatal("it was passed on", talk.texts, talk.messages)
		}
		if account, err := db.LinkedAccount(t.Context(), r.UserID, id.Hash("code")); err != nil || account != "" {
			t.Fatal("it linked an account", account, err)
		}
	})
}

// After the end nobody reads a text, unless it answers what still waits.
func TestATextAfterTheEnd(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Conversation = answering{db: db}
		check(t, s.syncRoom(t.Context(), r))
		over(t, db, clk, &i)
		check(t, s.syncRoom(t.Context(), r))
		in := func(n int64, text string) post {
			u := says(n, 0, text)
			u.Thread = "1" // the incident's topic
			take(t, s, []room{r}, u)
			return app.last()
		}
		if p := in(1, "It was the kernel."); p.Text != "This incident is over, so nobody would read that." {
			t.Fatal("a thumbs-up says that somebody does", p)
		}
		q := quietly(t, db, i, "What fixed it?")
		if p := in(2, "It was the kernel."); p.Kind != "reaction" {
			t.Fatal(p)
		}
		if q, err := db.Question(t.Context(), q.ID); err != nil || q.Answer != "It was the kernel." {
			t.Fatal("the answer was lost", q, err)
		}
	})
}

// strict refuses to resolve while a check fails, like the real one.
type strict struct{ core.Incidents }

func (strict) SetStatus(context.Context, domain.Actor, string, core.StatusChange) (*domain.Incident, error) {
	return nil, domain.Conflict("it can't be resolved while checks are firing: Photos")
}
func (strict) SetOwner(context.Context, domain.Actor, string, domain.OwnerKind, string) (*domain.Incident, error) {
	return nil, domain.Conflict("Somebody else was first.")
}

// A second press that's refused says why where the button was, and not that nobody pressed it.
func TestARefusedConfirmation(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Incidents = strict{}
		source := domain.Source{Kind: "kuma", Name: "Monitoring", Enabled: true}
		check(t, db.CreateSource(t.Context(), &source, "hash"))
		failing := domain.Check{SourceID: source.ID, ExternalKey: "photos", Name: "Photos", State: domain.CheckFiring}
		check(t, db.CreateCheck(t.Context(), &failing))
		check(t, db.LinkCheck(t.Context(), failing.ID, i.ID))
		check(t, db.JoinIncidentCheck(t.Context(), i.ID, failing.ID))
		check(t, s.syncRoom(t.Context(), r))
		card, n := app.sent()[1], int64(0)
		for _, c := range [][3]string{
			{"Resolve", "Yes, resolve it", "Not resolved. These checks still fail: Photos. If they’re wrong, resolve it in the console."},
			{"Take over", "Yes, take over", "Nothing changed. Somebody else was first."},
		} {
			n++
			take(t, s, []room{r}, press(n, 2, pressed(card, c[0]), "12"))
			ask, message := app.last(), len(app.sent())
			n++
			take(t, s, []room{r}, press(n, message, pressed(ask, c[1]), "12"))
			if p := app.last(); p.Kind != "confirmation" || p.Text != c[2] || p.Title != ask.Title || len(p.Buttons) != 0 {
				t.Fatal(p)
			}
			clk.Advance(2 * confirmTime)
			check(t, s.syncRoom(t.Context(), r))
			for _, p := range app.sent() {
				if strings.HasPrefix(p.Text, "Nobody confirmed") {
					t.Fatal("somebody did")
				}
				if p.Kind == "card" {
					card = p
				}
			}
		}
	})
}

// lettered is an app whose messages have names instead of numbers.
type lettered struct{ *recorder }

func (a lettered) Write(ctx context.Context, p post) (string, error) {
	n, err := a.recorder.Write(ctx, p)
	if err == nil && p.Message == "" {
		n = "$" + n + ":example.invalid"
	}
	return n, err
}

func TestAnAppHasItsOwnIDs(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		talk := &listener{}
		s.Conversation = talk
		r.app = lettered{app}
		check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: i.ID, Body: "Which disk is full?", Options: []string{"The first"}}))
		check(t, s.syncRoom(t.Context(), r))
		question := app.last()
		if question.Thread != "$1:example.invalid" {
			t.Fatal(question)
		}
		u := press(1, 0, pressed(question, "The first"), "12")
		u.MessageID = "$4:example.invalid"
		take(t, s, []room{r}, u)
		take(t, s, []room{r}, channels.Incoming{Update: channels.Update{ID: 2, MessageID: "$x", Recipient: "12", Text: "Look again"}, Account: "12", Reply: "$2:example.invalid"})
		if len(talk.texts) != 1 || len(talk.messages) != 1 {
			t.Fatal(app.said(), talk)
		}
		i.Summary = "Uploads wait."
		check(t, db.UpdateIncident(t.Context(), &i))
		check(t, s.syncRoom(t.Context(), r))
		edited := false
		for _, p := range app.sent() {
			edited = edited || p.Kind == "card" && p.Message == "$2:example.invalid"
		}
		if !edited {
			t.Fatal("the card isn't kept up to date", app.last())
		}
	})
}
