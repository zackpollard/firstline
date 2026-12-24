package store_test

import (
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// An app can bring the same event to two replicas at once, and again a day later.
func TestAChatEventCountsOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		claim := func(bot, event string) bool {
			t.Helper()
			ok, err := db.ClaimChatEvent(t.Context(), bot, event)
			if err != nil {
				t.Fatal(err)
			}
			return ok
		}
		var wins sync.Map
		var all sync.WaitGroup
		for n := range 8 {
			all.Go(func() {
				if ok, err := db.ClaimChatEvent(t.Context(), "bot", "event"); err != nil {
					t.Error(err)
				} else if ok {
					wins.Store(n, true)
				}
			})
		}
		all.Wait()
		won := 0
		wins.Range(func(any, any) bool { won++; return true })
		if won != 1 {
			t.Errorf("it counted %d times", won)
		}
		if !claim("another bot", "event") || !claim("bot", "another event") {
			t.Error("another bot, or another event, counts by itself")
		}
		prune := func() {
			t.Helper()
			if _, err := db.PruneChat(t.Context(), clk.Now()); err != nil {
				t.Fatal(err)
			}
		}
		clk.Advance(25 * time.Hour) // a look at what nobody heard goes back a day
		prune()
		if claim("bot", "event") {
			t.Error("it was forgotten while it can still come again")
		}
		clk.Advance(24 * time.Hour)
		prune()
		if !claim("bot", "event") {
			t.Error("it's kept for ever")
		}
	})
}

// A thread can go while the card it hung from stays. What was in it is posted anew, and only that.
func TestForgettingAThread(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, _ *clock.Fake) {
		u := domain.User{Name: "Sam", Email: "sam@example.invalid", Role: domain.RoleAdmin}
		if err := db.PutUser(t.Context(), &u); err != nil {
			t.Fatal(err)
		}
		ch := domain.Channel{UserID: u.ID, Kind: "example", Name: "Chat", Enabled: true, ConfigEnc: "config"}
		if err := db.PutChannel(t.Context(), &ch); err != nil {
			t.Fatal(err)
		}
		var incidents []string
		for _, title := range []string{"Photos is down", "Films is down"} {
			i := domain.Incident{Title: title, Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
			if err := db.CreateIncident(t.Context(), &i); err != nil {
				t.Fatal(err)
			}
			incidents = append(incidents, i.ID)
			for item, thread := range map[string]string{"card": "", "pin": "", "topic": "thread", "call:1": "thread", "question:1": "", "text:1": "thread", "page:1": ""} {
				if err := db.SaveChatPost(t.Context(), store.ChatPost{Channel: ch.ID, Revision: "rev", Incident: i.ID, Item: item, Message: item + title, Thread: thread}, "", nil, 0); err != nil {
					t.Fatal(err)
				}
			}
		}
		left := func(incident string) (items []string) {
			t.Helper()
			posts, err := db.IncidentPosts(t.Context(), ch.ID, "rev", incident)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range posts {
				items = append(items, p.Item)
			}
			slices.Sort(items)
			return items
		}
		all := left(incidents[1])
		if err := db.ForgetPosts(t.Context(), ch.ID, "rev", incidents[0], "thread"); err != nil {
			t.Fatal(err)
		}
		if got := left(incidents[0]); !slices.Equal(got, []string{"card", "page:1", "pin", "question:1", "text:1"}) {
			t.Error("it still knows", got)
		}
		if got := left(incidents[1]); !slices.Equal(got, all) {
			t.Error("another incident lost some:", got)
		}
	})
}
