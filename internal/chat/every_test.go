package chat

import (
	"net/url"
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
		if last := app.last(); last.Kind != "unpin" {
			t.Fatal("the card is still pinned", last)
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
