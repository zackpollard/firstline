package subscribe

import (
	"html"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestConfirmationFollowsTheLatestChoice(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, m := setup(t, db, clk)
		ctx := t.Context()
		photos := domain.Component{Name: "Photos <beta>", Slug: "photos", Public: true}
		mail := domain.Component{Name: "Mail", Slug: "mail", Public: true}
		must(t, db.PutComponent(ctx, &photos))
		must(t, db.PutComponent(ctx, &mail))
		signup := func(ids ...string) {
			t.Helper()
			body := "email=Ada@example.org"
			for _, key := range ids {
				body += "&component=" + key
			}
			if w := req(d, "POST", "/subscribe", body); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
		}
		message := func(want ...string) string {
			t.Helper()
			before := len(m.sent)
			tick(t, d)
			tick(t, d)
			if len(m.sent) != before+1 {
				t.Fatal(m.sent)
			}
			text := m.sent[before].Text
			fields := strings.Fields(text)
			link := fields[len(fields)-1]
			w := req(d, "GET", link, "")
			if w.Code != 200 || strings.Contains(w.Body.String(), "<beta>") {
				t.Fatal(w.Code, w.Body)
			}
			for _, word := range want {
				if !strings.Contains(text, word) || !strings.Contains(w.Body.String(), html.EscapeString(word)) {
					t.Fatal(text, w.Body)
				}
			}
			return link
		}
		confirm := func(link string, want int) {
			t.Helper()
			if w := req(d, "POST", link, ""); w.Code != want {
				t.Fatal(w.Code, w.Body)
			}
		}
		active := func(ids ...string) {
			t.Helper()
			subs, err := New(d).List(ctx)
			must(t, err)
			if len(subs) != 1 || subs[0].ConfirmedAt == nil || !slices.Equal(subs[0].Components, ids) {
				t.Fatal(subs)
			}
		}
		signup(photos.ID)
		first := message(photos.Name)
		signup()
		all := message("all components")
		confirm(all, 200)
		confirm(first, 404)
		active()
		signup(mail.ID)
		jobs, err := db.DueNotifications(ctx, clk.Now(), 10)
		must(t, err)
		if len(jobs) != 1 {
			t.Fatal(jobs)
		}
		claimed, err := db.ClaimNotification(ctx, jobs[0], clk.Now())
		must(t, err)
		if !claimed {
			t.Fatal("not claimed")
		}
		// The process stopped after claiming the confirmation.
		clk.Advance(2 * time.Minute)
		onlyMail := message(mail.Name)
		active()
		clk.Advance(time.Hour)
		signup(photos.ID, mail.ID)
		both := message(photos.Name, mail.Name)
		confirm(onlyMail, 200)
		active(mail.ID)
		confirm(both, 200)
		confirm(both, 404)
		active(photos.ID, mail.ID)
		signup(mail.ID, photos.ID, mail.ID)
		tick(t, d)
		if len(m.sent) != 4 {
			t.Fatal("resent a confirmed choice")
		}
		signup()
		again := message("all components")
		active(photos.ID, mail.ID)
		confirm(again, 200)
		active()

		subs, err := New(d).List(ctx)
		must(t, err)
		unsubscribe := "/subscribe/" + New(d).token(subs[0].ID, true)
		clk.Advance(time.Hour)
		signup(mail.ID)
		pending := message(mail.Name)
		confirm(unsubscribe, 200)
		confirm(pending, 404)
		subs, err = New(d).List(ctx)
		must(t, err)
		if len(subs) != 0 {
			t.Fatal("confirmation restored an unsubscribed address")
		}
	})
}

func TestConfirmationDoesNotNamePrivateComponents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, m := setup(t, db, clk)
		c := domain.Component{Name: "Photos", Slug: "photos", Public: true}
		must(t, db.PutComponent(t.Context(), &c))
		signup := func(email string) { req(d, "POST", "/subscribe", "email="+email+"@example.org&component="+c.ID) }
		signup("ada")
		tick(t, d)
		fields := strings.Fields(m.sent[0].Text)
		signup("grace")
		c.Name, c.Public = "private host", false
		must(t, db.PutComponent(t.Context(), &c))
		tick(t, d)
		if len(m.sent) != 1 {
			t.Fatal(m.sent)
		}
		for _, method := range []string{"GET", "POST"} {
			w := req(d, method, fields[len(fields)-1], "")
			if w.Code != 410 || strings.Contains(w.Body.String(), c.Name) {
				t.Fatal(w.Code, w.Body)
			}
		}
	})
}

// Anyone can type someone's address into the form again. That mustn't break the link
// the person is about to follow, or take back a message that's on its way.
func TestAStrangersChoiceDoesNotBreakTheFirstLink(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, m := setup(t, db, clk)
		ctx := t.Context()
		photos := domain.Component{Name: "Photos", Slug: "photos", Public: true}
		mail := domain.Component{Name: "Mail", Slug: "mail", Public: true}
		must(t, db.PutComponent(ctx, &photos))
		must(t, db.PutComponent(ctx, &mail))
		links := func(messages int) map[string]string {
			t.Helper()
			before := len(m.sent)
			tick(t, d)
			if len(m.sent) != before+messages {
				t.Fatalf("want %d messages, got %+v", messages, m.sent[before:])
			}
			out := map[string]string{}
			for _, sent := range m.sent[before:] {
				choice, rest, _ := strings.Cut(strings.TrimPrefix(sent.Text, "You will receive status updates for "), ".\n")
				fields := strings.Fields(rest)
				out[choice] = fields[len(fields)-1]
			}
			return out
		}
		choose := func(link string, ids ...string) {
			t.Helper()
			if w := req(d, "POST", link, ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			subs, err := New(d).List(ctx)
			must(t, err)
			if len(subs) != 1 || subs[0].ConfirmedAt == nil || !slices.Equal(subs[0].Components, ids) {
				t.Fatal(subs)
			}
		}
		signup := func(ids ...string) {
			req(d, "POST", "/subscribe", "email=ada@example.org&component="+strings.Join(ids, "&component="))
			clk.Advance(time.Second)
		}
		signup(photos.ID)
		signup(mail.ID)
		signup(photos.ID, mail.ID)
		sent := links(3)
		choose(sent["Photos"], photos.ID)
		choose(sent["Mail"], mail.ID)

		clk.Advance(time.Hour)
		signup(photos.ID)
		again := links(1)
		signup(photos.ID, mail.ID)
		if links(1)["Photos and Mail"] != sent["Photos and Mail"] {
			t.Fatal("asking twice for the same choice broke its first link")
		}
		choose(again["Photos"], photos.ID)
	})
}

// The news is already in the queue of events when the new choice is confirmed.
func TestConfirmingAnotherChoiceLosesNoNews(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		d, m := setup(t, db, clk)
		ctx := t.Context()
		photos := domain.Component{Name: "Photos", Slug: "photos", Public: true}
		must(t, db.PutComponent(ctx, &photos))
		confirm := func(form string) {
			t.Helper()
			req(d, "POST", "/subscribe", "email=ada@example.org"+form)
			tick(t, d)
			fields := strings.Fields(m.sent[len(m.sent)-1].Text)
			clk.Advance(time.Second)
			if form == "" {
				incident := domain.Incident{Title: "down", Status: domain.IncidentTriggered, Public: true, Components: []domain.IncidentComponent{{ComponentID: photos.ID, Impact: domain.ImpactOutage}}}
				must(t, db.CreateIncident(ctx, &incident))
				must(t, db.AppendEvent(ctx, domain.Event{Type: core.EventIncidentOpened, IncidentID: incident.ID}))
				clk.Advance(time.Second)
			}
			if w := req(d, "POST", fields[len(fields)-1], ""); w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
		}
		confirm("&component=" + photos.ID)
		confirm("")
		tick(t, d)
		if len(m.sent) != 3 || m.sent[2].Subject != "Photos is unavailable" {
			t.Fatal(m.sent)
		}
	})
}
