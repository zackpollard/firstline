package chat

import (
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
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
			if err := s.syncOne(t.Context(), []room{r}); err != nil && !errors.Is(err, errMore) {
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
		if len(items) != 1 || items[0].ID != asked.ID {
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
