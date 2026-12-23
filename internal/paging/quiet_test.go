package paging

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
)

// quietly leaves questions that wait on another incident, which has recovered.
func (f *fixture) quietly(bodies ...string) {
	i := domain.Incident{Title: "Mail is down", Status: domain.IncidentMonitoring, Severity: domain.SeverityMinor}
	must(f.t, f.db.CreateIncident(f.ctx, &i))
	for _, body := range bodies {
		q := domain.Question{IncidentID: i.ID, Body: body, Options: []string{}}
		must(f.t, f.db.InsertQuestion(f.ctx, &q))
		must(f.t, f.db.QuietQuestion(f.ctx, q.ID))
	}
}

// mentions counts how often each text went out in mail that arrived.
func (f *fixture) mentions(text string) (n int) {
	f.out.mu.Lock()
	defer f.out.mu.Unlock()
	for _, m := range f.out.mail {
		if strings.Contains(m.Text, text) && (f.out.refuse == nil || !f.out.refuse(m)) {
			n++
		}
	}
	return n
}

func TestEachQuietQuestionGoesOutOnce(t *testing.T) {
	each(t, func(f *fixture) {
		users := []domain.User{f.u}
		for _, name := range []string{"Bob", "Cleo", "Dora", "Eve", "Finn"} {
			users = append(users, f.user(name, domain.RoleResponder))
		}
		p := domain.EscalationPolicy{Slug: "main", Name: "Main", IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{WaitMinutes: 1}}}
		for _, u := range users {
			f.email(u)
			p.Steps[0].Targets = append(p.Steps[0].Targets, domain.PageTarget{Kind: "user", ID: u.ID})
		}
		must(f.t, f.db.PutEscalationPolicy(f.ctx, &p))
		f.quietly("What fixed it?", "Is the disk new?")
		f.request(false)
		f.tick()
		f.s.Wait()
		if f.out.count() != len(users) {
			f.t.Fatalf("%d of %d messages", f.out.count(), len(users))
		}
		for _, q := range []string{"What fixed it?", "Is the disk new?"} {
			if n := f.mentions(q); n != 1 {
				f.t.Errorf("%q went out %d times", q, n)
			}
		}
	})
}

func TestAQuietQuestionSurvivesAFailedMessage(t *testing.T) {
	each(t, func(f *fixture) {
		other := f.user("Bob", domain.RoleResponder)
		f.email(f.u)
		f.email(other)
		f.policy(1, f.u, other)
		f.out.refuse = func(m core.Mail) bool { return strings.Contains(m.To, "Ada") }
		f.quietly("What fixed it?")
		f.request(false)
		for range 12 {
			f.tick()
			f.s.Wait()
			f.clk.Advance(20 * time.Second)
		}
		if n := f.mentions("What fixed it?"); n != 1 {
			f.t.Errorf("it arrived %d times", n)
		}
	})
}

// Acknowledging a page doesn't stop a message that is on its way.
func TestAQuietQuestionStaysWithAMessageOnItsWay(t *testing.T) {
	for name, c := range map[string]struct {
		arrives, stalls bool
		waiting         int // items for another message while this one is being sent, and after
		after           int
	}{
		"it arrives":            {arrives: true},
		"it fails":              {after: 1},
		"nobody hears about it": {arrives: true, stalls: true, waiting: 1},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.email(f.u)
				f.policy(1, f.u)
				f.quietly("What fixed it?")
				page := f.request(false)
				want := func(when string, n int) {
					f.t.Helper()
					items, err := f.db.QuietItems(f.ctx, "another delivery")
					must(f.t, err)
					if len(items) != n {
						f.t.Errorf("%s: %d items for another message, want %d", when, len(items), n)
					}
				}
				f.out.refuse = func(core.Mail) bool {
					f.ack(*page, f.u)
					if c.stalls {
						f.clk.Advance(3 * time.Minute)
					}
					want("on its way", c.waiting)
					return !c.arrives
				}
				f.tick()
				f.s.Wait()
				if f.out.count() != 1 {
					f.t.Fatal("nothing was sent")
				}
				want("after", c.after)
			})
		})
	}
}

// However much room a text takes, it goes out, and doesn't keep the ones behind it waiting.
func TestLongQuietQuestionsAllGoOut(t *testing.T) {
	each(t, func(f *fixture) {
		f.email(f.u)
		f.policy(1, f.u)
		all := []string{"one é", "two 漢", "three 😀", "four <", "What fixed it?"}
		var long []string
		for _, q := range all[:4] {
			long = append(long, q+strings.Repeat(q[strings.Index(q, " ")+1:], 400))
		}
		f.quietly(append(long, all[4])...)
		for range len(all) {
			page := f.request(false)
			f.tick()
			f.s.Wait()
			f.ack(*page, f.u)
			f.clk.Advance(time.Hour)
		}
		for _, q := range all {
			if n := f.mentions(q); n != 1 {
				f.t.Errorf("%q went out %d times", q, n)
			}
		}
	})
}

// A question may only count as told where people get to see it.
func TestQuietQuestionsWaitForAMessageThatShowsThem(t *testing.T) {
	for name, c := range map[string]struct {
		kind         domain.ChannelKind
		config, text string
		urgent       bool
	}{
		"a call says only the title": {"twilio_voice", `{"accountSid":"AC1","authToken":"t","from":"+15550100","to":"+15550101"}`, "Check the host.", false},
		"a long page is cut short":   {"pushover", `{"token":"app","user":"key"}`, strings.Repeat("Check the host. ", 70), false},
		"an urgent page":             {"pushover", `{"token":"app","user":"key"}`, "Check the host.", true},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.channel(f.u, c.kind, c.config)
				f.policy(1, f.u)
				sent := make(chan string, 8)
				f.route(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodPost {
						raw, _ := io.ReadAll(r.Body)
						sent <- string(raw)
					}
					_, _ = io.WriteString(w, `{"status":1,"receipt":"r1","sid":"CA1"}`)
				})
				f.quietly("What fixed it?")
				_, err := f.s.Page(f.ctx, domain.System, core.PageRequest{Kind: domain.ReasonRequested, IncidentID: f.i.ID, Text: c.text, Urgent: c.urgent})
				must(f.t, err)
				f.tick()
				f.s.Wait()
				if len(sent) == 0 {
					f.t.Fatal("nothing was sent")
				}
				if text := <-sent; strings.Contains(text, "What+fixed") {
					f.t.Error(text)
				}
				items, err := f.db.QuietItems(f.ctx, "another delivery")
				must(f.t, err)
				if len(items) != 1 {
					f.t.Error("it's gone, and nobody saw it")
				}
			})
		})
	}
}

// The page that opens an incident in somebody's chat doesn't say what the chat is about to ask. Their mail doesn't either.
func TestTheFirstPageInAChatLeavesTheQuestionToIt(t *testing.T) {
	for _, mode := range []string{"chat", "chat and mail", "chat is off", "another incident"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.s.d.ChatReader = mode != "chat is off"
				q := domain.Question{IncidentID: f.i.ID, Body: "What fixed it?", Options: []string{}}
				must(f.t, f.db.InsertQuestion(f.ctx, &q))
				must(f.t, f.db.QuietQuestion(f.ctx, q.ID))
				if mode == "another incident" {
					must(f.t, f.db.AnswerQuestion(f.ctx, q.ID, "I did.", f.u.ID))
					f.quietly("What fixed it?")
				}
				said := make(chan string, 10)
				f.route(func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					said <- string(raw)
					io.WriteString(w, `{"ok":true,"result":{"message_id":7}}`)
				})
				f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
				if mode == "chat and mail" {
					f.email(f.u)
				}
				f.request(false)
				f.tick()
				f.s.Wait()
				if len(said) != 1 {
					f.t.Fatal(len(said), "messages in the chat")
				}
				n := f.mentions("What fixed it?") + strings.Count(<-said, "What fixed it?")
				if want := map[bool]int{true: 1}[mode == "chat is off" || mode == "another incident"]; n != want {
					f.t.Errorf("it was mentioned %d times, want %d", n, want)
				}
			})
		})
	}
}

// A chat keeps its own list of them, so a page doesn't tell its reader again. Others still hear it,
// and so does somebody whose chat only got a card without a sound.
func TestAQuietQuestionInTheChatIsNotMentioned(t *testing.T) {
	each(t, func(f *fixture) {
		other := f.user("Bob", domain.RoleResponder)
		f.email(f.u)
		f.quietly("What fixed it?")
		open, err := f.db.OpenQuestions(f.ctx)
		must(f.t, err)
		chat := f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)
		say := func(item, message string) {
			f.t.Helper()
			must(f.t, f.db.SaveChatPost(f.ctx, store.ChatPost{Channel: chat.ID, Revision: "one", Incident: open[0].IncidentID, Item: item, Message: message}, "", nil, 0))
		}
		page := f.request(false)
		want := func(what string, u domain.User, n int) {
			f.t.Helper()
			d := domain.PageDelivery{ID: id.New("dlv"), PageID: page.ID, UserID: u.ID, CreatedAt: f.clk.Now(), AckHash: id.New("ack")}
			must(f.t, f.db.QueuePageDelivery(f.ctx, d))
			items, err := f.db.QuietItems(f.ctx, d.ID)
			must(f.t, err)
			if len(items) != n {
				f.t.Errorf("%s: %d items, want %d", what, len(items), n)
			}
		}
		say("card", "5")
		want("the card of an open incident doesn't have it", f.u, 1)
		i, err := f.db.Incident(f.ctx, open[0].IncidentID)
		must(f.t, err)
		now := f.clk.Now()
		i.Status, i.ResolvedAt = domain.IncidentResolved, &now
		must(f.t, f.db.UpdateIncident(f.ctx, &i))
		want("nobody looks for it on a card that came without a sound", f.u, 1)
		led := domain.Page{ID: id.New("pag"), IncidentID: i.ID, Status: domain.PageAcked, CreatedAt: now, UpdatedAt: now}
		must(f.t, f.db.SavePage(f.ctx, domain.Page{}, led))
		d := domain.PageDelivery{ID: id.New("dlv"), PageID: led.ID, UserID: f.u.ID, ChannelID: &chat.ID, ChannelKind: chat.Kind, CreatedAt: now, AckHash: id.New("ack")}
		must(f.t, f.db.QueuePageDelivery(f.ctx, d))
		must(f.t, f.db.RouteChat(f.ctx, d.ID, chat.ID, "one"))
		want("a page led to the card, which has it now", f.u, 0)
		want("nobody told Bob", other, 1)
		say("card", "")
		want("without a card", f.u, 1)
		say("question:"+open[0].ID, "6")
		want("it has its own message", f.u, 0)
	})
}
