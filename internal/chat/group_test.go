package chat

import (
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// The button of a page counted for everybody in a group before there was anything to link. Until
// somebody links it, that has to go on, or nobody can acknowledge a page there after an upgrade.
func TestWhoCanAcknowledge(t *testing.T) {
	const page, elsewhere = "Acknowledged by On call", "Your account cannot do that here."
	for name, c := range map[string]struct {
		change func(*testing.T, *store.Store, []room) []room
		by     string
		said   string
	}{
		"a group that nobody linked": {func(_ *testing.T, _ *store.Store, r []room) []room {
			r[0].account, r[0].member = "", ""
			return r
		}, "55", page},
		"a stranger in a linked group": {func(_ *testing.T, _ *store.Store, r []room) []room {
			r[0].account = ""
			return r
		}, "55", "You aren’t linked to this chat."},
		"a viewer who was paged": {func(t *testing.T, db *store.Store, r []room) []room {
			becomes(t, db, r[0], domain.RoleViewer)
			return r
		}, "12", page},
		"a viewer, about somebody else's page": {func(t *testing.T, db *store.Store, r []room) []room {
			r[0].account = ""
			other := second(t, db, r[0])
			becomes(t, db, other, domain.RoleViewer)
			return []room{r[0], other}
		}, "13", elsewhere},
		"somebody else who is linked in the group": {func(t *testing.T, db *store.Store, r []room) []room {
			r[0].account = ""
			return []room{r[0], second(t, db, r[0])}
		}, "13", "Acknowledged by Second"},
		"two users with the same private chat": {func(t *testing.T, db *store.Store, r []room) []room {
			other := second(t, db, r[0])
			other.member = "12"
			return []room{r[0], other}
		}, "12", page},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
				s, r, _, app := fixture(t, db, clk, true)
				pager(t, s, db, clk)
				token := s.Paging.PageButton("delivery")
				exec(`UPDATE page_deliveries SET ack_hash=?`, id.Hash(token))
				take(t, s, c.change(t, db, []room{r}), press(1, 77, token, c.by))
				state, err := db.PageState(t.Context(), "page")
				check(t, err)
				if app.said() != c.said || (state.Status == domain.PageAcked) != strings.HasPrefix(c.said, "Acknowledged") {
					t.Fatal(state.Status, app.said())
				}
			})
		})
	}
}

func becomes(t *testing.T, db *store.Store, r room, role domain.Role) {
	t.Helper()
	u, err := db.User(t.Context(), r.UserID)
	check(t, err)
	u.Role = role
	check(t, db.PutUser(t.Context(), &u))
}

// Whatever else is pressed needs to know who it was, and says what to do about it.
func TestOtherButtonsNeedALink(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		s.Incidents = &owners{}
		check(t, s.syncRoom(t.Context(), r))
		over := pressed(app.sent()[1], "Take over")
		group := r
		group.account, group.member = "", ""
		take(t, s, []room{group}, press(1, 2, over, "55"))
		if want := "Nobody is linked to this group yet, so only Acknowledge works. Link it on the channel’s page."; app.said() != want {
			t.Fatal(app.said())
		}
		other := second(t, db, r)
		other.member = "12"
		app.answers = nil
		take(t, s, []room{r, other}, press(2, 2, over, "12"))
		if want := "Two Firstline accounts use this chat account. Switch the channel off for one of them."; app.said() != want {
			t.Fatal(app.said())
		}
	})
}

// paged sends somebody else in a group the page that the fixture made.
func paged(t *testing.T, db *store.Store, clk *clock.Fake, r room) {
	t.Helper()
	now := clk.Now()
	d := domain.PageDelivery{ID: id.New("dlv"), AckHash: id.New("ack"), UserID: r.UserID, PageID: "page", ChannelID: &r.ID, ChannelKind: r.Kind, CreatedAt: now}
	check(t, db.QueuePageDelivery(t.Context(), d))
	_, err := db.ClaimPageDelivery(t.Context(), d, now)
	check(t, err)
	d.Status, d.SentAt, d.Attempts, d.ProviderRef = domain.DeliverySent, &now, 1, "message of "+r.UserID
	check(t, db.RecordPageDelivery(t.Context(), d))
	check(t, db.RouteChat(t.Context(), d.ID, r.ID, r.rev))
}

func TestAGroupHasOneOfEverything(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		tool := &decisions{db: db}
		s.Tools = tool
		r.account = ""
		clk.Advance(time.Second)
		rooms := []room{second(t, db, r), r}
		paged(t, db, clk, rooms[0])
		introduce(rooms)
		restart(t, db, i)
		check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: i.ID, Body: "Can uploads wait?"}))
		check(t, db.InsertMessage(t.Context(), &domain.Message{IncidentID: i.ID, Direction: domain.FromAgent, Kind: domain.MessageText, Body: "Still looking."}))
		for range 3 {
			check(t, s.syncRoom(t.Context(), rooms...))
		}
		count := map[string]int{}
		var approval post
		for _, p := range app.sent() {
			count[p.Kind]++
			if p.Kind == "approval" {
				approval = p
			}
		}
		for _, kind := range []string{"topic", "card", "pin", "question", "approval", "text"} {
			if count[kind] != 1 {
				t.Errorf("%d of kind %s", count[kind], kind)
			}
		}
		// Each of them can approve it, but only whoever pressed first can confirm.
		take(t, s, rooms, press(1, 5, pressed(approval, "Approve"), "13"))
		confirm := app.last()
		take(t, s, rooms, press(2, 5, pressed(confirm, "Yes, run it"), "12"))
		if pressed(confirm, "Yes, run it") == "" || tool.count != 0 {
			t.Fatal(app.said())
		}
		take(t, s, rooms, press(3, 5, pressed(confirm, "Yes, run it"), "13"))
		calls, err := db.IncidentToolCalls(t.Context(), i.ID)
		check(t, err)
		if tool.count != 1 || calls[0].DecidedBy != rooms[0].UserID {
			t.Fatal(app.said(), calls)
		}
		// Whoever pressed too late hears who did.
		app.answers = nil
		take(t, s, rooms, press(4, 5, pressed(approval, "Approve"), "12"))
		if app.said() != "Second approved it just now." {
			t.Fatal(app.said())
		}
		// When the one it was posted for switches their channel off, the others still have a card.
		sent := len(app.sent())
		alone := []room{rooms[0]}
		alone[0].with = nil
		check(t, s.syncRoom(t.Context(), alone...))
		if n := len(app.sent()); n == sent || app.sent()[sent].Kind != "topic" {
			t.Fatal("the group has no card any more")
		}
	})
}

// Who may approve is decided for each of them.
func TestOnlySomeMayApproveInAGroup(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		s.Tools = &decisions{db: db}
		r.account = ""
		other := second(t, db, r)
		other.app = &richRecorder{}
		rooms := []room{r, other} // the second one hasn't switched it on
		introduce(rooms)
		restart(t, db, i)
		check(t, s.syncRoom(t.Context(), rooms...))
		take(t, s, rooms, press(1, 4, pressed(app.last(), "Approve"), "13"))
		if app.said() != "Your account cannot do that here." {
			t.Fatal(app.said())
		}
		take(t, s, rooms, press(2, 4, pressed(app.last(), "Approve"), "12"))
		if pressed(app.last(), "Yes, run it") == "" {
			t.Fatal(app.said())
		}
	})
}

// People in a group also talk to each other.
func TestAGroupTalksInPeace(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		talk := &listener{}
		s.Conversation = talk
		r.account = ""
		check(t, s.syncRoom(t.Context(), r))
		before, n := len(app.sent()), int64(0)
		says := func(account, text string, change func(*channels.Incoming)) []post {
			n++
			u := channels.Incoming{Update: channels.Update{ID: n, MessageID: "900", Recipient: "12-group", Text: text}, Account: account}
			if change != nil {
				change(&u)
			}
			before = len(app.sent())
			take(t, s, []room{r}, u)
			return app.sent()[before:]
		}
		r.address = "12-group"
		quiet := func(what string, posts []post) {
			t.Helper()
			if len(posts) != 0 {
				t.Errorf("%s got an answer: %v", what, posts)
			}
		}
		for _, account := range []string{"12", "55"} {
			quiet("a remark", says(account, "Dinner at eight?", nil))
			quiet("a reply to a friend", says(account, "Yes", func(u *channels.Incoming) { u.Reply = "812" }))
			quiet("a photo", says(account, "", func(u *channels.Incoming) { u.Attachment = true }))
			quiet("a joke from elsewhere", says(account, "Ha", func(u *channels.Incoming) { u.Forwarded = true }))
			quiet("a command for something else", says(account, "/shrug", nil))
		}
		if posts := says("12", "/incidents", nil); len(posts) != 1 {
			t.Error("a command got no answer", posts)
		}
		if posts := says("12", "Hello?", func(u *channels.Incoming) { u.ToBot = true }); len(posts) != 1 || !strings.Contains(posts[0].Text, "Reply to an incident card") {
			t.Error("the bot was asked and says nothing", posts)
		}
		says("12", "Check the queue", func(u *channels.Incoming) { u.Thread = "1" }) // the incident's topic
		if len(talk.messages) != 1 || talk.messages[0].IncidentID != i.ID {
			t.Error("the topic isn't read", talk.messages)
		}
		if posts := says("55", "/incidents", nil); len(posts) != 1 || posts[0].PrivateTo != "55" || posts[0].Text != "You aren’t linked to this chat." {
			t.Error("a stranger should hear why, in private", posts)
		}
		quiet("the same stranger, an hour later", says("55", "/status", nil))
		clk.Advance(25 * time.Hour)
		if posts := says("55", "/status", nil); len(posts) != 1 {
			t.Error("a day later it's worth saying again", posts)
		}
	})
}
