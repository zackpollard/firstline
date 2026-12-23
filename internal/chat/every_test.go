package chat

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// unpaged opens an incident that nobody is told about.
func unpaged(t *testing.T, db *store.Store, title string) domain.Incident {
	t.Helper()
	i := domain.Incident{Title: title, Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
	check(t, db.CreateIncident(t.Context(), &i))
	return i
}

// cards counts what a chat was sent about an incident, by whether it was new or an edit.
func cards(app *recorder, title string) (sent, edited int, last post) {
	for _, p := range app.sent() {
		switch {
		case p.Kind != "card" || p.Title != title:
			continue
		case p.Message == "":
			sent++
		default:
			edited++
		}
		last = p
	}
	return sent, edited, last
}

func pins(app *recorder) (n int) {
	for _, p := range app.sent() {
		if p.Kind == "pin" {
			n++
		}
	}
	return n
}

func TestEveryIncidentWithoutAPage(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		before := unpaged(t, db, "Backups are late")
		over(t, db, clk, &before)
		i := unpaged(t, db, "Uploads are slow")
		title := titleOf(i)
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, title); sent != 0 {
			t.Fatal("nobody was paged and nobody asked for it", app.sent())
		}

		clk.Advance(time.Minute)
		app.every = true
		check(t, s.syncRoom(t.Context(), r))
		for _, p := range app.sent() {
			if p.Kind == "page" {
				t.Fatal("that makes a sound", p)
			}
		}
		if sent, _, card := cards(app, title); sent != 1 || card.Thread == "" || pressed(card, "Take over") == "" {
			t.Fatal("no card in a topic of its own", app.sent())
		}
		if pins(app) != 1 {
			t.Fatal("only the one that somebody was paged for is worth a pin", app.sent())
		}
		if sent, _, _ := cards(app, titleOf(before)); sent != 0 {
			t.Fatal("that was over before anybody asked for it")
		}

		// One can be over before the chat's next look.
		clk.Advance(time.Minute)
		short := unpaged(t, db, "Search failed")
		over(t, db, clk, &short)
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, card := cards(app, titleOf(short)); sent != 1 || card.State.Status != "resolved" {
			t.Fatal("it came and went without a word", app.sent())
		}

		// Off again, the chat still says how what it shows ends.
		app.every = false
		late := unpaged(t, db, "Mail is late")
		clk.Advance(time.Minute)
		over(t, db, clk, &i)
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, card := cards(app, title); sent != 1 || card.State.Status != "resolved" {
			t.Fatal("the card still says it's open", card)
		}
		if sent, _, _ := cards(app, titleOf(late)); sent != 0 {
			t.Fatal("it was switched off")
		}

		// On again, it begins with what's open then.
		over(t, db, clk, &late)
		clk.Advance(time.Minute)
		app.every = true
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(late)); sent != 0 {
			t.Fatal("that was over while it was off")
		}
	})
}

// A restart, or another switch, doesn't start it afresh. Another bot or chat does.
func TestSinceWhenAChatGetsEveryIncident(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		app.every = true
		check(t, s.syncRoom(t.Context(), r))
		clk.Advance(time.Minute)
		i := unpaged(t, db, "Uploads are slow")
		over(t, db, clk, &i)
		clk.Advance(time.Minute)
		moved := r
		moved.rev = "another chat"
		check(t, (&Service{DB: s.DB, Clock: s.Clock, Log: s.Log, Ready: s.Ready}).syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(i)); sent != 1 {
			t.Fatal("it was lost with the restart", app.sent())
		}
		check(t, s.syncRoom(t.Context(), moved))
		if sent, _, _ := cards(app, titleOf(i)); sent != 1 {
			t.Fatal("the new chat got what was over before")
		}
	})
}

// What waits for somebody goes first. The others take turns, so a few busy ones don't hide the rest.
func TestWhoGoesFirst(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, photos, app := fixture(t, db, clk, true)
		app.every = true
		var silent []domain.Incident
		for n := range 4 {
			clk.Advance(time.Second)
			silent = append(silent, unpaged(t, db, "Service "+strconv.Itoa(n)))
		}
		asked := unpaged(t, db, "Uploads are slow")
		check(t, db.InsertQuestion(t.Context(), &domain.Question{IncidentID: asked.ID, Body: "Can uploads wait?"}))
		mine := unpaged(t, db, "Mail is late")
		mine.OwnerKind, mine.OwnerID = domain.OwnerUser, r.UserID
		check(t, db.UpdateIncident(t.Context(), &mine))
		once := func() (post, bool) {
			before := len(app.sent())
			if err := s.syncOne(t.Context(), []room{r}, false); err != nil && !errors.Is(err, errMore) {
				t.Fatal(err)
			}
			return app.last(), len(app.sent()) > before
		}
		var order []string
		for {
			p, more := once()
			if !more {
				break
			}
			if p.Kind == "card" {
				order = append(order, p.Title)
			}
		}
		want := []string{titleOf(photos), titleOf(asked), titleOf(mine)} // the fixture's page waits, and is the older one
		slices.SortFunc(want[:2], func(a, b string) int { return strings.Compare(b, a) })
		for n := range silent {
			want = append(want, titleOf(silent[len(silent)-1-n]))
		}
		if !slices.Equal(order, want) {
			t.Fatal(order, want)
		}
		if pins(app) != 3 {
			t.Fatal("a pin that nobody needs", app.sent())
		}
		// The three newest change all the time, and the oldest once.
		silent[0].Summary = "It's over soon."
		check(t, db.UpdateIncident(t.Context(), &silent[0]))
		seen := map[string]bool{}
		for n := range 4 {
			for k := 1; k < 4; k++ {
				silent[k].Summary = strconv.Itoa(n)
				check(t, db.UpdateIncident(t.Context(), &silent[k]))
			}
			p, _ := once()
			seen[p.Title] = true
		}
		if len(seen) != 4 {
			t.Fatal("somebody never gets a turn", seen)
		}
	})
}

// A question that can wait is easy to miss on a card that came without a sound, so the next page
// still says it. It doesn't once a page led to the card.
func TestAQuietQuestionOnASilentCard(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		app.every = true
		silent := unpaged(t, db, "Films are missing")
		check(t, s.syncRoom(t.Context(), r))
		check(t, s.syncRoom(t.Context(), r))
		early := quietly(t, db, silent, "Is the shelf new?") // it has a message of its own
		check(t, s.syncRoom(t.Context(), r))
		over(t, db, clk, &silent)
		over(t, db, clk, &i)
		asked := quietly(t, db, silent, "Did somebody move the films?")
		quietly(t, db, i, "Is the disk new?")
		check(t, s.syncRoom(t.Context(), r))
		if _, edited, card := cards(app, titleOf(silent)); edited == 0 || !strings.Contains(card.Plain(), "Did somebody move the films?") {
			t.Fatal("it isn't on the card", card)
		}
		items, err := db.QuietItems(t.Context(), "delivery")
		check(t, err)
		if len(items) != 2 || items[0].ID != early.ID || items[1].ID != asked.ID {
			t.Fatal(items)
		}
	})
}

// The page still comes, and joins the card that's there.
func TestAPageAfterTheCard(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		s, r, i, app := fixture(t, db, clk, true)
		pager(t, s, db, clk)
		s.URL = &url.URL{Scheme: "https", Host: "firstline.example"}
		exec(`UPDATE page_deliveries SET sent_at=NULL,status='sending',provider_ref=''`)
		app.every = true
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(i)); sent != 1 {
			t.Fatal(app.sent())
		}
		exec(`UPDATE page_deliveries SET sent_at=?,status='sent',provider_ref='77'`, clk.Now().UnixMilli())
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(i)); sent != 1 {
			t.Fatal("a second card", app.sent())
		}
		if last := app.last(); last.Message != "77" || labels(last) != "Acknowledge, Open" {
			t.Fatal("the page doesn't lead to the topic", last, labels(last))
		}
	})
}

// In a group it's enough that one of them asked for it, and it's still one card for everybody.
func TestEveryIncidentInAGroup(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		r.account = ""
		asked := &recorder{full: true, every: true}
		other := second(t, db, r)
		other.app = asked
		for _, rooms := range [][]room{{r, other}, {other, r}} {
			introduce(rooms)
			i := unpaged(t, db, "Uploads are slow")
			check(t, s.syncRoom(t.Context(), rooms...))
			if sent, _, _ := cards(asked, titleOf(i)); sent != 1 {
				t.Fatal("the one who asked for it doesn't have it", asked.sent())
			}
			if sent, _, _ := cards(app, titleOf(i)); sent != 0 {
				t.Fatal("it went out under the other one's name")
			}
			app.every = true // and now both of them ask for it
			check(t, s.syncRoom(t.Context(), rooms...))
			if order, err := db.ChatOrder(t.Context(), r.rev, i.ID); err != nil || len(order) != 1 || order[0] != other.ID {
				t.Fatal("two channels post about it", order, err)
			}
			if sent, _, _ := cards(app, titleOf(i)); sent != 0 {
				t.Fatal("a second card", app.sent())
			}
			app.every = false
			over(t, db, clk, &i)
			check(t, s.syncRoom(t.Context(), rooms...))
			clk.Advance(25 * time.Hour)
		}
	})
}

// A channel that's off for a week starts again with what's open then.
func TestEveryIncidentAfterAPause(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		s, r, _, app := fixture(t, db, clk, true)
		app.every = true
		check(t, s.syncRoom(t.Context(), r))
		check(t, db.EndChatFollows(t.Context()))
		missed := unpaged(t, db, "Search failed")
		clk.Advance(time.Minute)
		over(t, db, clk, &missed)
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(missed)); sent != 1 {
			t.Fatal("it was in use all along")
		}
		for name, switched := range map[string]string{"channel": `UPDATE channels SET enabled=?`, "person": `UPDATE users SET disabled=NOT ?`} {
			exec(switched, false)
			check(t, db.EndChatFollows(t.Context()))
			clk.Advance(7 * 24 * time.Hour)
			before, still := unpaged(t, db, "Mail is late "+name), unpaged(t, db, "Uploads are slow "+name)
			over(t, db, clk, &before)
			quietly(t, db, before, "Did somebody move it?")
			clk.Advance(time.Hour)
			exec(switched, true)
			check(t, db.EndChatFollows(t.Context()))
			check(t, s.syncRoom(t.Context(), r))
			if sent, _, _ := cards(app, titleOf(before)); sent != 0 {
				t.Fatal("that was over before it was in use again")
			}
			if sent, _, _ := cards(app, titleOf(still)); sent != 1 {
				t.Fatal("no card for what's open", app.sent())
			}
		}
	})
}

// Whoever posted first keeps the incident, whatever happens to the others.
func TestTheFirstCardStays(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, photos, app := fixture(t, db, clk, true)
		app.every, r.account = true, ""
		theirs := &recorder{full: true, every: true}
		other := second(t, db, r)
		other.app = theirs
		check(t, s.syncRoom(t.Context(), other)) // the first one's channel is off
		clk.Advance(time.Minute)
		check(t, s.syncRoom(t.Context(), r)) // and now the other one's is
		rooms := []room{r, other}
		introduce(rooms)
		check(t, s.syncRoom(t.Context(), rooms...))
		if order, err := db.ChatOrder(t.Context(), r.rev, photos.ID); err != nil || !slices.Equal(order, []string{other.ID, r.ID}) {
			t.Fatal("the page moved it to another card", order, err)
		}
	})
}

// One that the app refuses, or fails with, takes its turn like the others.
func TestAFailureTakesItsTurn(t *testing.T) {
	for name, status := range map[string]channels.StatusError{"refused": 400, "failed": 500} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				s, r, _, app := fixture(t, db, clk, true)
				check(t, s.syncRoom(t.Context(), r))
				app.every = true
				older := unpaged(t, db, "Uploads are slow")
				clk.Advance(time.Second)
				broken := unpaged(t, db, "Search failed")
				tries := 0
				for sent := 0; sent == 0; sent, _, _ = cards(app, titleOf(older)) {
					if tries++; tries > 3 {
						t.Fatal("it's always the same one that is tried", app.sent())
					}
					ctx, stop := context.WithCancel(t.Context())
					app.hook = func(p post) error {
						if p.Kind != "card" || p.Title != titleOf(broken) {
							return nil
						}
						if status == 400 {
							stop() // the time is over, and the next look begins somewhere
						}
						return status
					}
					_, _ = s.syncRooms(ctx, []room{r})
					stop()
				}
			})
		})
	}
}

// What somebody was paged for doesn't take every turn once nobody has to answer there any more.
func TestASilentOneGetsItsShare(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		s, r, photos, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		app.every = true
		n := 0
		app.after = func(p post) { // there's something new after each post
			n++
			photos.Summary = strconv.Itoa(n)
			check(t, db.UpdateIncident(t.Context(), &photos))
		}
		silent := unpaged(t, db, "Uploads are slow")
		photos.Summary = "It's back soon."
		check(t, db.UpdateIncident(t.Context(), &photos))
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(silent)); sent != 0 {
			t.Fatal("the page still waits, so that goes first")
		}
		exec(`UPDATE pages SET status='acked'`)
		check(t, s.syncRoom(t.Context(), r))
		if sent, _, _ := cards(app, titleOf(silent)); sent != 1 {
			t.Fatal("it never gets its card", app.sent())
		}
	})
}

type topicRecorder struct {
	*recorder
	names []string
}

func (a *topicRecorder) UpdateTopic(_ context.Context, _, name, _ string) error {
	a.names = append(a.names, name)
	return nil
}

// Many topics get their icons at once, and what's needed is looked at in between.
func TestOneTopicAtATime(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		app.every = true
		editor := &topicRecorder{recorder: app}
		r.app = editor
		for n := range 3 {
			unpaged(t, db, "Service "+strconv.Itoa(n))
		}
		for {
			before := len(editor.names)
			err := s.syncOne(t.Context(), []room{r}, false)
			if len(editor.names) > before+1 && len(editor.names) != 1 {
				t.Fatal("several at once", editor.names)
			}
			if err == nil {
				break
			}
			if !errors.Is(err, errMore) {
				t.Fatal(err)
			}
		}
		if len(editor.names) != 4 {
			t.Fatal(editor.names)
		}
	})
}

// One that somebody had taken over, and that comes back by itself, needs nobody.
func TestNoPinWhenItComesBack(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, app := fixture(t, db, clk, true)
		check(t, s.syncRoom(t.Context(), r))
		app.every = true
		i := unpaged(t, db, "Uploads are slow")
		step := func(what string, owner domain.OwnerKind, want int) {
			t.Helper()
			before := pins(app)
			i.OwnerKind, i.OwnerID = owner, r.UserID
			check(t, db.UpdateIncident(t.Context(), &i))
			check(t, s.syncRoom(t.Context(), r))
			if got := pins(app) - before; got != want {
				t.Fatal(what, got, app.sent())
			}
		}
		step("silent", domain.OwnerAgent, 0)
		step("taken over", domain.OwnerUser, 1)
		step("handed back", domain.OwnerAgent, 0)
		over(t, db, clk, &i)
		check(t, s.syncRoom(t.Context(), r))
		i.Status, i.ResolvedAt = domain.IncidentInvestigating, nil
		step("back", domain.OwnerAgent, 0)
		step("taken over again", domain.OwnerUser, 1)
	})
}

// A slow look at a chat can still be going on when its channel leads somewhere else.
func TestAnOldLookDoesNotFollow(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		_, r, _, _ := fixture(t, db, clk, true)
		old, i := domain.Channel{UserID: r.UserID, Kind: r.Kind, Name: "Tablet", Enabled: true, ConfigEnc: "config"}, unpaged(t, db, "Uploads are slow")
		check(t, db.PutChannel(t.Context(), &old))
		moved := old
		check(t, db.FollowChat(t.Context(), old, r.rev, true))
		moved.ConfigEnc = "another chat"
		check(t, db.PutChannel(t.Context(), &moved))
		check(t, db.FollowChat(t.Context(), moved, "new", true))
		clk.Advance(time.Minute)
		over(t, db, clk, &i)
		for _, every := range []bool{true, false} {
			check(t, db.FollowChat(t.Context(), old, r.rev, every))
			if list, err := db.ChatIncidents(t.Context(), old.ID, "new"); err != nil || !slices.ContainsFunc(list, func(c store.ChatIncident) bool { return c.ID == i.ID }) {
				t.Fatal("the new chat lost what ended after it began", every, list, err)
			}
		}
	})
}

// News can come in when a look has just seen that there's nothing more to do.
func TestNewsAtTheEndOfALook(t *testing.T) {
	s := &Service{}
	if !s.begin("chat") || s.begin("chat") || !s.begin("another") {
		t.Fatal("it isn't one look at a time for each chat")
	}
	if s.over("chat", false) {
		t.Fatal("it was over without a look at what came in")
	}
	if !s.over("chat", false) || !s.begin("chat") {
		t.Fatal("the chat isn't free again")
	}
	if s.over("chat", true) {
		t.Fatal("it was over with more to do")
	}
	s.free("chat")
	if !s.begin("chat") {
		t.Fatal("the chat isn't free after its channel went away")
	}
}

// What was wrong with the old chat says nothing about the new one, and nothing changes in a chat
// that was given up.
func TestAnOldLookLeavesTheNewSettingsAlone(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, i, app := fixture(t, db, clk, true)
		r.Channel = domain.Channel{UserID: r.UserID, Kind: r.Kind, Name: "Tablet", Enabled: true, ConfigEnc: "old"}
		check(t, db.PutChannel(t.Context(), &r.Channel))
		moved := r.Channel
		moved.ConfigEnc = "new"
		check(t, db.PutChannel(t.Context(), &moved))
		says := func(want string) {
			t.Helper()
			if ch, err := db.Channel(t.Context(), r.ID); err != nil || ch.LastError != want {
				t.Fatalf("the channel says %q, want %q: %v", ch.LastError, want, err)
			}
		}
		for range 2 {
			s.fails(t.Context(), r, "refresh", channels.StatusError(400))
			s.fails(t.Context(), r, "refresh", errors.New("no connection"))
			clk.Advance(time.Minute)
		}
		says("")
		check(t, db.NoteTrouble(t.Context(), moved, unreachable))
		s.works(t.Context(), r, "refresh")
		says(unreachable)
		topics := &topicRecorder{recorder: app}
		r.app = topics
		p := pass{Service: s, room: r, incident: i, posted: map[string]store.ChatPost{"topic": {Thread: "12"}}}
		if err := p.topic(t.Context()); !errors.Is(err, errChanged) || len(topics.names) > 0 {
			t.Fatal("the topic of a chat that was given up got a new name", err)
		}
	})
}

// What has passed is taken back, whatever an old look says and even if that fails at first.
func TestTroubleIsTakenBack(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s, r, _, _ := fixture(t, db, clk, true)
		old := domain.Channel{UserID: r.UserID, Kind: r.Kind, Name: "Tablet", Enabled: true, ConfigEnc: "old"}
		check(t, db.PutChannel(t.Context(), &old))
		r.Channel = old
		r.ConfigEnc = "new"
		check(t, db.PutChannel(t.Context(), &r.Channel))
		before := r
		before.Channel = old
		gone, stop := context.WithCancel(t.Context())
		stop()
		for name, first := range map[string]func(){
			"an old look ends":     func() { s.works(t.Context(), before, "refresh") },
			"the database refuses": func() { s.works(gone, r, "refresh") },
		} {
			for range 2 {
				s.fails(t.Context(), r, "refresh", errors.New("no connection"))
				clk.Advance(time.Minute)
			}
			first()
			ch, err := db.Channel(t.Context(), r.ID)
			if err != nil || ch.LastError != unreachable {
				t.Fatalf("%s: the channel says %q: %v", name, ch.LastError, err)
			}
			s.works(t.Context(), r, "refresh")
			if ch, err = db.Channel(t.Context(), r.ID); err != nil || ch.LastError != "" {
				t.Fatalf("%s: it works again and says %q: %v", name, ch.LastError, err)
			}
		}
	})
}
