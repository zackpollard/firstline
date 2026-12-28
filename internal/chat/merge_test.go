package chat

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

func TestMergedRoom(t *testing.T) {
	storetest.EachExec(t, func(t *testing.T, db *store.Store, clk *clock.Fake, exec storetest.Exec) {
		ctx := t.Context()
		s, r, i, app := fixture(t, db, clk, true)
		pager(t, s, db, clk)
		s.URL = &url.URL{Scheme: "https", Host: "firstline.example"}
		exec(`UPDATE page_deliveries SET provider_ref='77'`)
		k := unpaged(t, db, "Storage")
		_, err := s.Paging.Page(ctx, domain.System, core.PageRequest{IncidentID: i.ID, Kind: domain.ReasonRequested, Text: "Check the disk."})
		check(t, err)
		call := restart(t, db, i)
		check(t, db.InsertQuestion(ctx, &domain.Question{IncidentID: i.ID, Body: "Which disk?", Options: []string{"First"}}))
		check(t, s.syncRoom(ctx, r))
		posts := app.sent()
		if len(posts) != 6 {
			t.Fatalf("expected a topic, card, pin, question, approval and page, got %d posts", len(posts))
		}
		resolve := pressed(posts[1], "Resolve")
		if resolve == "" || pressed(posts[3], "First") == "" || pressed(posts[4], "Approve") == "" || pressed(posts[5], "Acknowledge") == "" {
			t.Fatal("missing action before merge")
		}
		take(t, s, []room{r}, press(1, 2, resolve, "12"))
		confirm := pressed(app.last(), "Yes, resolve it")
		if confirm == "" {
			t.Fatal("no confirmation")
		}
		svc := incident.New(incident.Deps{Store: db, Publisher: bus.New(db, s.Log), Settings: vault.New(db, s.Box, nil), Clock: clk})
		svc.OnMerge = func(ctx context.Context, a, k domain.Incident, _ string) (func(context.Context) error, error) {
			if _, err := db.WithdrawMergedQuestions(ctx, a.ID); err != nil {
				return nil, err
			}
			if err := db.DropToolCall(ctx, call.ID, domain.CallCancelled, "Merged into #1"); err != nil {
				return nil, err
			}
			return s.Paging.Merge(ctx, a, k)
		}
		_, err = svc.Merge(ctx, domain.UserActor(r.UserID), i.ID, k.ID, "One disk")
		check(t, err)
		for range 3 {
			check(t, s.syncRoom(ctx, r))
		}
		const merged = "Merged into #2"
		edits := map[string]bool{}
		for _, p := range app.sent()[7:] {
			if p.Kind == "unpin" {
				edits[p.Kind] = true
			} else if p.Message != "" && p.Kind != "pin" {
				if len(p.Buttons) != 0 || !strings.Contains(p.Plain(), merged) {
					t.Error(p.Kind, "still active or missing destination")
				}
				edits[p.Kind] = true
			}
		}
		for _, kind := range []string{"card", "question", "approval", "confirmation", "ack", "unpin"} {
			if !edits[kind] {
				t.Error(kind, "wasn't edited")
			}
		}
		kPage, err := db.LatestPage(ctx, k.ID)
		check(t, err)
		before := len(app.sent())
		take(t, s, []room{r}, press(2, 2, resolve, "12"))
		take(t, s, []room{r}, press(3, 7, confirm, "12"))
		take(t, s, []room{r}, press(4, 77, pressed(posts[5], "Acknowledge"), "12"))
		if strings.Count(app.said(), merged) != 3 {
			t.Error(app.said())
		}
		take(t, s, []room{r}, says(5, 77, "ack"))
		if app.last().Text != merged || app.last().Link != s.console(k.Number) {
			t.Fatal("missing destination on reply to the old page")
		}
		page, err := db.LatestPage(ctx, k.ID)
		check(t, err)
		if page.ID != kPage.ID || !page.Status.Live() {
			t.Fatal(page)
		}
		before++
		u := says(6, 0, "The other disk")
		u.Thread = posts[1].Thread
		for range 2 {
			take(t, s, []room{r}, u)
		}
		check(t, s.syncRoom(ctx, r))
		if len(app.sent()) != before+1 || app.last().Text != merged || app.last().Link != s.console(k.Number) {
			t.Fatal("expected just one answer")
		}
	})
}
