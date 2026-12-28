package chat

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// take handles one update and waits until what it had to say has been said.
func take(t *testing.T, s *Service, rooms []room, u channels.Incoming) {
	t.Helper()
	check(t, s.consume(t.Context(), "bot", rooms, u))
	s.replies.Wait()
}

func press(n int64, message int, token, account string) channels.Incoming {
	return channels.Incoming{Update: channels.Update{ID: n, MessageID: strconv.Itoa(message), Recipient: "12", Token: token, CallbackID: "press"}, Account: account}
}

func pressed(p post, label string) string {
	for _, b := range p.Buttons {
		if b.Label == label {
			return b.Value
		}
	}
	return ""
}

func restart(t *testing.T, db *store.Store, i domain.Incident) domain.ToolCall {
	t.Helper()
	c := domain.ToolCall{Tool: "docker_restart", IncidentID: &i.ID, Args: []byte(`{"container":"photos"}`), Class: domain.ClassOperate, Status: domain.CallPendingApproval, Decision: domain.EffectAsk}
	check(t, db.InsertToolCall(t.Context(), &c))
	return c
}

func TestRoomStopsWhenItsChannelChanges(t *testing.T) {
	for name, change := range map[string]func(context.Context, *store.Store, domain.Channel) error{
		"switched off": func(ctx context.Context, db *store.Store, c domain.Channel) error {
			c.Enabled = false
			return db.PutChannel(ctx, &c)
		},
		"changed": func(ctx context.Context, db *store.Store, c domain.Channel) error {
			return db.SwitchChat(ctx, c.ID, c.ConfigEnc, "other settings")
		},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, i, app := fixture(t, db, clk, true)
				restart(t, db, i)
				app.hook = func(post) error {
					app.hook = nil
					return change(t.Context(), db, r.Channel)
				}
				check(t, s.syncRoom(t.Context(), r))
				if n := len(app.sent()); n != 1 {
					t.Fatalf("got %d posts, and only the one under way may still arrive", n)
				}
			})
		})
	}
}

func TestConfirmationSurvivesARefresh(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		restart(t, db, i)
		check(t, s.syncRoom(t.Context(), r))
		preview := app.last()
		refreshed := make(chan error, 1)
		var once sync.Once
		app.hook = func(p post) error {
			if pressed(p, "Yes, run it") == "" {
				return nil
			}
			once.Do(func() { // a refresh between the press and the confirmation
				go func() { refreshed <- s.syncRoom(t.Context(), r) }()
				time.Sleep(300 * time.Millisecond)
			})
			return nil
		}
		take(t, s, []room{r}, press(1, 4, pressed(preview, "Approve"), "12"))
		check(t, <-refreshed)
		check(t, s.syncRoom(t.Context(), r))
		confirm := app.last()
		if pressed(confirm, "Yes, run it") == "" || len(app.sent()) != 5 {
			t.Fatalf("the refresh replaced the confirmation: %v", app.sent()[4:])
		}
	})
}

// linked makes this the account of a channel's owner in a group, as saving the channel with a code does.
func linked(t *testing.T, db *store.Store, r room, account string) {
	t.Helper()
	code := id.New("link")
	check(t, db.StartLink(t.Context(), store.ChatLink{Digest: code, User: r.UserID, Bot: "bot", Kind: string(r.Kind)}))
	_, err := db.FinishLink(t.Context(), "bot", code, account)
	check(t, err)
	check(t, db.LinkGroup(t.Context(), r.Channel, r.rev, "bot", code))
}

// group is a room that several people can share, with its owner linked.
func group(t *testing.T, db *store.Store, r room) room {
	t.Helper()
	r.account = ""
	linked(t, db, r, r.member)
	return r
}

// second adds somebody else who gets pages in the same group.
func second(t *testing.T, db *store.Store, r room) room {
	t.Helper()
	u := domain.User{Name: "Second", Email: "second@example.invalid", Role: domain.RoleResponder}
	check(t, db.PutUser(t.Context(), &u))
	ch := domain.Channel{UserID: u.ID, Kind: "example", Name: "Phone", Enabled: true, ConfigEnc: "second"}
	check(t, db.PutChannel(t.Context(), &ch))
	r.Channel, r.member = ch, "13"
	linked(t, db, r, r.member)
	return r
}

func TestSharedGroup(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		r = group(t, db, r)
		q := domain.Question{IncidentID: i.ID, Body: "Can uploads wait?", Options: []string{"Yes"}}
		check(t, db.InsertQuestion(t.Context(), &q))
		check(t, s.syncRoom(t.Context(), r))
		rooms := []room{r, second(t, db, r)}
		talk := &listener{}
		s.Conversation = talk
		var question post
		for _, p := range app.sent() {
			if p.Kind == "question" {
				question = p
			}
		}
		take(t, s, rooms, press(1, 4, pressed(question, "Yes"), "13"))
		if len(talk.answers) != 1 || talk.answers[0] != rooms[1].UserID {
			t.Fatal("the button on another person's card did nothing", talk.answers, app.said())
		}
		u := channels.Incoming{Update: channels.Update{ID: 2, Recipient: "12", Text: "Check the queue"}, Account: "13", Reply: "2"}
		take(t, s, rooms, u)
		if len(talk.messages) != 1 || talk.messages[0].AuthorID != rooms[1].UserID || talk.messages[0].IncidentID != i.ID {
			t.Fatal("the reply to another person's card was lost", talk.messages, app.last())
		}
	})
}

// listener keeps what the responder is told.
type listener struct {
	core.Conversation
	answers  []string // who gave them
	texts    []string
	messages []domain.Message
}

func (l *listener) Answer(_ context.Context, user, _, text string) error {
	l.answers, l.texts = append(l.answers, user), append(l.texts, text)
	return domain.ErrConflict // nothing further is recorded
}

func (l *listener) Send(_ context.Context, m domain.Message) error {
	l.messages = append(l.messages, m)
	return nil
}

type owners struct {
	core.Incidents
	changes []domain.OwnerKind
}

func (o *owners) SetOwner(_ context.Context, _ domain.Actor, _ string, kind domain.OwnerKind, _ string) (*domain.Incident, error) {
	o.changes = append(o.changes, kind)
	return nil, nil
}

func (o *owners) SetStatus(_ context.Context, _ domain.Actor, _ string, change core.StatusChange) (*domain.Incident, error) {
	o.changes = append(o.changes, domain.OwnerKind(change.To))
	return nil, nil
}

func TestConfirmationIsForWhatWasShown(t *testing.T) {
	changes := map[string]func(*domain.Incident){
		"":              func(*domain.Incident) {},
		"summary":       func(i *domain.Incident) { i.Summary = "Still looking." },
		"another owner": func(i *domain.Incident) { i.OwnerKind, i.OwnerID = domain.OwnerUser, "usr_other" },
		"reopened":      func(i *domain.Incident) { i.ActiveSince = i.ActiveSince.Add(time.Hour) },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, i, app := fixture(t, db, clk, true)
				incidents := &owners{}
				s.Incidents = incidents
				check(t, s.syncRoom(t.Context(), r))
				take(t, s, []room{r}, press(1, 2, pressed(app.sent()[1], "Resolve"), "12"))
				confirm := app.last()
				change(&i)
				check(t, db.UpdateIncident(t.Context(), &i))
				take(t, s, []room{r}, press(2, len(app.sent()), pressed(confirm, "Yes, resolve it"), "12"))
				want := 1
				if name == "another owner" || name == "reopened" {
					want = 0
				}
				if len(incidents.changes) != want {
					t.Fatal(incidents.changes, app.said())
				}
			})
		})
	}
}

func TestRelinkReplacesApprovalButtons(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = &decisions{db: db}
		restart(t, db, i)
		r = group(t, db, r)
		check(t, s.syncRoom(t.Context(), r))
		before := len(app.sent())
		linked(t, db, r, "13")
		r.member = "13"
		check(t, s.syncRoom(t.Context(), r))
		if len(app.sent()) != before+1 {
			t.Fatal("the buttons still belong to the previous account")
		}
		take(t, s, []room{r}, press(1, 4, pressed(app.last(), "Approve"), "13"))
		if pressed(app.last(), "Yes, run it") == "" {
			t.Fatal(app.said())
		}
	})
}

// Linking a group to another account leaves the channel's settings as they are, so the reader can still have
// the one from before.
func TestAnAccountThatIsNotLinkedAnyMore(t *testing.T) {
	const stranger = "You aren’t linked to this chat."
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		pager(t, s, db, clk)
		tool := &decisions{db: db}
		s.Tools = tool
		r = group(t, db, r)
		c := restart(t, db, i)
		check(t, s.syncRoom(t.Context(), r))
		take(t, s, []room{r}, press(1, 4, pressed(app.last(), "Approve"), "12"))
		linked(t, db, r, "13")
		app.answers = nil
		take(t, s, []room{r}, press(2, 4, pressed(app.last(), "Yes, run it"), "12"))
		if now, err := db.ToolCall(t.Context(), c.ID); err != nil || now.DecidedBy != "" || app.said() != stranger {
			t.Fatal(now.DecidedBy, err, app.said())
		}
		take(t, s, []room{r}, press(3, 77, s.Paging.PageButton("delivery"), "12"))
		if page, err := db.PageState(t.Context(), "page"); err != nil || page.Status == domain.PageAcked {
			t.Fatal("they answered a page", err, app.said())
		}
		take(t, s, []room{r}, press(4, 77, s.Paging.PageButton("delivery"), "13"))
		if page, err := db.PageState(t.Context(), "page"); err != nil || page.Status != domain.PageAcked {
			t.Fatal("whoever is linked now can't", err, app.said())
		}
	})
	eachRule(t, func(t *testing.T, b *bench) {
		b.r = group(t, b.db, b.r)
		b.suggests(pool)
		b.sync()
		b.press("Approve", "12")
		linked(t, b.db, b.r, "13")
		b.press("Yes, add the rule", "12")
		b.heard(stranger)
		b.added(false)
	})
}

// A confirmation that was used, or that nobody pressed in time, has nothing to press any more.
func TestConfirmationLosesItsButton(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		s.Incidents = &owners{}
		check(t, s.syncRoom(t.Context(), r))
		ask := func(n int64, label string) (post, int) {
			t.Helper()
			var card post
			for _, p := range app.sent() {
				if p.Kind == "card" {
					card = p
				}
			}
			take(t, s, []room{r}, press(n, 2, pressed(card, label), "12"))
			return app.last(), len(app.sent())
		}
		used, message := ask(1, "Take over")
		take(t, s, []room{r}, press(2, message, pressed(used, "Yes, take over"), "12"))
		expect := func(message int, text string) {
			t.Helper()
			if p := app.last(); p.Message != strconv.Itoa(message) || p.Title != used.Title || p.Text != text || len(p.Buttons) != 0 {
				t.Fatal(p)
			}
		}
		expect(message, "On call took it over.")
		clk.Advance(confirmTime)
		check(t, s.syncRoom(t.Context(), r))
		for _, p := range app.sent() {
			if strings.HasPrefix(p.Text, "Nobody confirmed") {
				t.Fatal("somebody did")
			}
		}

		used, message = ask(3, "Resolve")
		clk.Advance(confirmTime - time.Second)
		check(t, s.syncRoom(t.Context(), r))
		if p := app.last(); p.Kind == "confirmation" && len(p.Buttons) == 0 {
			t.Fatal("it lost its button too soon")
		}
		clk.Advance(time.Second)
		check(t, s.syncRoom(t.Context(), r))
		expect(message, "Nobody confirmed this within a minute, so nothing changed.")
		sent := len(app.sent())
		check(t, s.syncRoom(t.Context(), r))
		if len(app.sent()) != sent {
			t.Fatal("it was edited twice")
		}
	})
}

// The others who share a chat may have changed since the reader started, just like whoever pressed.
func TestWhoElseIsInTheChatNow(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, _ := fixture(t, db, clk, true)
		private := r
		r = group(t, db, r)
		other := second(t, db, r)
		rooms := []room{r, other}
		introduce(rooms)
		others := func() (members []string) {
			t.Helper()
			from, err := s.identify(t.Context(), rooms, press(1, 1, "x", "12"))
			check(t, err)
			if from.twice || len(from.rooms) == 0 || from.rooms[0].member != "12" {
				t.Fatalf("%+v", from)
			}
			for _, with := range from.rooms[0].with {
				members = append(members, with.member)
			}
			return members
		}
		if got := others(); !slices.Equal(got, []string{"13"}) {
			t.Error(got)
		}
		linked(t, db, other, "14")
		if got := others(); !slices.Equal(got, []string{"14"}) {
			t.Error(got)
		}

		// Linked to an account that somebody else uses in private, it's no longer clear whose that is.
		linked(t, db, other, "12")
		private.account, private.member, private.address = "12", "12", "elsewhere"
		there := press(2, 1, "x", "12")
		there.Recipient = private.address
		from, err := s.identify(t.Context(), []room{private, other}, there)
		if check(t, err); !from.twice {
			t.Errorf("%+v", from)
		}
		linked(t, db, other, "13")

		ch := other.Channel
		ch.Enabled = false
		check(t, db.PutChannel(t.Context(), &ch))
		if got := others(); len(got) != 0 {
			t.Error("a channel that's off still counts", got)
		}
	})
}
