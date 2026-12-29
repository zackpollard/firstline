package paging

import (
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// scene is an incident that Ada follows in her chat and by mail. Only the mail is counted.
type scene struct {
	*fixture
	chat domain.Channel
	rev  string
}

func inAChat(t *testing.T, run func(*scene)) {
	t.Helper()
	each(t, func(f *fixture) {
		must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "critical", RemindMinutes: 30}, false))
		f.s.d.ChatReader = true
		f.i.ActiveSince = f.clk.Now()
		must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
		f.route(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"ok":true,"result":{"message_id":7}}`)
		})
		f.email(f.u)
		f.policy(2, f.u)
		s := &scene{fixture: f, chat: f.channel(f.u, "telegram", `{"botToken":"123:bot","chatId":"12"}`)}
		stored, err := f.db.Channel(f.ctx, s.chat.ID)
		must(f.t, err)
		app, err := f.s.Chat(f.ctx, stored)
		must(f.t, err)
		s.rev = ChatDestination(app)
		s.posts("card")
		run(s)
	})
}

func (s *scene) posts(item string) {
	s.t.Helper()
	must(s.t, s.db.SaveChatPost(s.ctx, store.ChatPost{Channel: s.chat.ID, Revision: s.rev, Incident: s.i.ID, Item: item, Message: "7"}, "", nil, 0))
}

// hears is what a chat keeps once it asked aloud.
func (s *scene) hears(q domain.Question) {
	s.t.Helper()
	s.posts("question:" + q.ID)
	s.posts(Heard(q.ID))
}

// deals has somebody do something about the incident.
func (s *scene) deals(u domain.User) {
	s.t.Helper()
	_, err := s.room.Note(s.ctx, domain.UserActor(u.ID), s.i.ID, core.TimelineNote{Kind: domain.TimelineNote, Title: "Looked at it"})
	must(s.t, err)
}

func (s *scene) asks(urgent bool) (domain.Question, *domain.Page) {
	s.t.Helper()
	q := domain.Question{IncidentID: s.i.ID, Body: "Can the host restart?"}
	must(s.t, s.db.InsertQuestion(s.ctx, &q))
	p, err := s.s.Page(s.ctx, domain.System, core.PageRequest{Kind: domain.ReasonQuestion, IncidentID: s.i.ID, RefID: q.ID, Text: q.Body, Urgent: urgent})
	must(s.t, err)
	return q, p
}

func (s *scene) attended(want bool) {
	s.t.Helper()
	p := s.latest()
	ch, err := s.s.Attended(s.ctx, s.i.ID, p.Reasons[0].RefID)
	must(s.t, err)
	if want && ch != s.chat.ID || !want && ch != "" {
		s.t.Fatalf("she's asked in %q, and the page is %+v", ch, p)
	}
}

// Ada has acknowledged, and is asked one thing after the other. Her chat tells her, and no page does.
func TestWhoeverIsThereIsAskedWithoutAPage(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.request(false)
		s.after(0, 1, "a first page goes out")
		s.ack(s.latest(), s.u)
		for range 3 {
			s.clk.Advance(5 * time.Minute)
			q, _ := s.asks(false)
			s.attended(true)
			s.hears(q)
			s.after(0, 1, "she's asked in the chat")
			s.after(20*time.Minute, 1, "she has time to answer")
			must(s.t, s.db.AnswerQuestion(s.ctx, q.ID, "Yes", s.u.ID))
			s.deals(s.u)
			s.after(0, 1, "she answered")
			if p := s.latest(); p.Status != domain.PageCancelled {
				s.t.Fatalf("a page about something settled: %+v", p)
			}
		}
	})
}

func TestAnUnansweredRequestIsPagedForAfterAll(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		q, _ := s.asks(false)
		s.hears(q)
		s.after(29*time.Minute, 0, "she has half an hour")
		s.after(time.Minute, 1, "then she's paged")
		s.attended(false)
		if p := s.latest(); p.Step != -1 || p.LeadUserID == nil || *p.LeadUserID != s.u.ID {
			s.t.Fatalf("%+v", p)
		}
	})
}

// The watchdog reports a page that nobody got. One that waits on purpose isn't one, until it's due.
func TestAPageThatHoldsBackHasntFailed(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		q, _ := s.asks(false)
		s.failing(false)
		s.hears(q)
		s.after(0, 0, "she's asked in the chat")
		s.clk.Advance(29 * time.Minute)
		s.failing(false)
		s.clk.Advance(time.Minute)
		s.failing(true)
		s.after(0, 1, "then she's paged")
		s.failing(false)
	})
}

// A chat that's broken, or slow, or whose bot was thrown out can't tell anybody.
func TestARequestThatNeverGotToTheChatIsPagedFor(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		first, _ := s.asks(false)
		s.hears(first)
		s.after(time.Minute, 0, "the chat gets a moment")
		s.asks(false)
		s.after(shown-time.Second, 0, "also for the second one")
		s.after(time.Second, 1, "which never got there")
	})
}

func TestWhoHasToBePagedAtOnce(t *testing.T) {
	for name, run := range map[string]func(*scene){
		"nobody has done anything": func(*scene) {},
		"it's too long ago":        func(s *scene) { s.deals(s.u); s.clk.Advance(around + time.Second) },
		"it was before it opened again": func(s *scene) {
			s.deals(s.u)
			s.clk.Advance(time.Minute)
			s.i.ActiveSince = s.clk.Now()
			must(s.t, s.db.UpdateIncident(s.ctx, &s.i))
		},
		"somebody without a chat did":    func(s *scene) { s.deals(s.user("Bob", domain.RoleAdmin)) },
		"the chat is switched off":       func(s *scene) { s.deals(s.u); s.s.d.ChatReader = false },
		"the chat is another one by now": func(s *scene) { s.deals(s.u); s.exec(`DELETE FROM chat_posts`) },
		"an older replica may lead": func(s *scene) {
			s.deals(s.u)
			must(s.t, s.db.TouchReplica(s.ctx, "old", "0.15.1"))
			must(s.t, s.db.TouchReplica(s.ctx, "new", "0.15.2"))
		},
		"she turned the channel off":     func(s *scene) { s.deals(s.u); s.exec(`UPDATE channels SET enabled=? WHERE id=?`, false, s.chat.ID) },
		"the channel is for urgent ones": func(s *scene) { s.deals(s.u); s.exec(`UPDATE channels SET urgent_only=? WHERE id=?`, true, s.chat.ID) },
		"she may only look now":          func(s *scene) { s.deals(s.u); s.u.Role = domain.RoleViewer; must(s.t, s.db.PutUser(s.ctx, &s.u)) },
	} {
		t.Run(name, func(t *testing.T) {
			inAChat(t, func(s *scene) {
				run(s)
				s.asks(false)
				s.attended(false)
				s.after(0, 1, "somebody has to be told")
			})
		})
	}
}

// Only a question or an approval has a post of its own. Whatever else comes up needs a page, also
// while one holds back.
func TestOtherReasonsDontHoldBack(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		s.asks(false)
		s.after(0, 0, "it holds back")
		s.request(false)
		s.attended(false)
		s.after(0, 1, "somebody has to get to a keyboard")
	})
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		s.asks(false)
		s.after(0, 0, "it holds back")
		s.i.Severity = domain.SeverityCritical
		must(s.t, s.db.UpdateIncident(s.ctx, &s.i))
		s.after(0, 1, "it became critical")
	})
}

// An urgent one waits no longer for her than for anybody.
func TestAnUrgentRequestHoldsBackForOneStep(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		q, _ := s.asks(true)
		s.attended(true)
		s.hears(q)
		s.after(59*time.Second, 0, "a step takes a minute")
		s.after(time.Second, 1, "then it's a page")
	})
}

// A question from the middle of a fix waits to see whether that worked. After that it's new to her.
func TestAWaitingQuestionIsAskedInTheChatToo(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.failingCheck()
		s.deals(s.u)
		q := s.settling(false)
		s.after(wait, 0, "she's there")
		s.attended(true)
		if got := s.question(q); got.PageAt != nil || got.Quiet {
			s.t.Fatalf("%+v", got)
		}
	})
}

// Once it's urgent, a question whose wait is over has waited long enough.
func TestAWaitingQuestionDoesntHoldBackTheAlarm(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.failingCheck()
		s.request(false)
		s.after(0, 1, "a first page")
		s.ack(s.latest(), s.u)
		s.settling(false)
		s.i.Severity = domain.SeverityCritical
		must(s.t, s.db.UpdateIncident(s.ctx, &s.i))
		s.after(0, 2, "it became critical")
	})
}

// Somebody who's told first isn't told the same again as part of the policy.
func TestTheLeadIsToldOncePerRound(t *testing.T) {
	each(t, func(f *fixture) {
		must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "never"}, false))
		grace := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.email(grace)
		f.policy(2, f.u, grace)
		f.request(false)
		f.after(0, 1, "Ada")
		f.ack(f.latest(), f.u)
		f.request(false)
		f.after(0, 2, "Ada, who acknowledged before")
		f.after(time.Minute, 3, "Grace, because Ada knows")
		f.after(time.Minute, 4, "Ada again, in the second round")
		f.after(time.Minute, 5, "and Grace")
		f.after(time.Minute, 5, "and it's over")
		if p := f.latest(); p.Status != domain.PageExhausted {
			f.t.Fatalf("%+v", p)
		}
	})
}

// Whoever deals with an incident knows that it's still open.
func TestNobodyIsToldThatWhatTheyWorkOnIsOpen(t *testing.T) {
	each(t, func(f *fixture) {
		must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "never", UnresolvedMinutes: 60}, false))
		f.i.ActiveSince = f.clk.Now()
		must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
		f.email(f.u)
		f.policy(1, f.u)
		f.after(50*time.Minute, 0, "it's early")
		(&scene{fixture: f}).deals(f.u)
		f.after(59*time.Minute, 0, "she's on it")
		f.after(time.Minute, 1, "nobody has done anything for an hour")
	})
}

// Only an admin can approve a change to a repository, so nobody else is asked for it first.
func TestAnApprovalForAdminsNeedsOne(t *testing.T) {
	for role, want := range map[domain.Role]bool{domain.RoleAdmin: true, domain.RoleResponder: false} {
		t.Run(string(role), func(t *testing.T) {
			inAChat(t, func(s *scene) {
				s.u.Role = role
				must(s.t, s.db.PutUser(s.ctx, &s.u))
				s.deals(s.u)
				c := domain.ToolCall{IncidentID: &s.i.ID, Tool: "propose_change", Class: domain.ClassWrite, Status: domain.CallPendingApproval, Args: []byte(`{}`)}
				must(s.t, s.db.InsertToolCall(s.ctx, &c))
				_, err := s.s.Page(s.ctx, domain.System, core.PageRequest{Kind: domain.ReasonApproval, IncidentID: s.i.ID, RefID: c.ID, Text: "Change it."})
				must(s.t, err)
				s.attended(want)
			})
		})
	}
}

// At night she's asked in her chat only about what's urgent.
func TestNobodyIsAskedOutOfHours(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.works(&s.u, "03:00", "03:01")
		s.deals(s.u)
		s.asks(false)
		s.attended(false)
		if p := s.latest(); p.Status != domain.PageHeld {
			s.t.Fatalf("%+v", p)
		}
	})
	inAChat(t, func(s *scene) {
		s.works(&s.u, "03:00", "03:01")
		s.deals(s.u)
		s.asks(true)
		s.attended(true)
	})
}

// In a group somebody is only called by their own account, once they linked it.
func TestAGroupHasToKnowWhomToCall(t *testing.T) {
	for name, linked := range map[string]bool{"linked": true, "not linked": false} {
		t.Run(name, func(t *testing.T) {
			inAChat(t, func(s *scene) {
				s.exec(`UPDATE channels SET enabled=? WHERE id=?`, false, s.chat.ID)
				s.chat = s.channel(s.u, "telegram", `{"botToken":"123:bot","chatId":"-12"}`)
				stored, err := s.db.Channel(s.ctx, s.chat.ID)
				must(s.t, err)
				app, err := s.s.Chat(s.ctx, stored)
				must(s.t, err)
				s.rev = ChatDestination(app)
				s.posts("card")
				if linked {
					s.exec(`INSERT INTO chat_members(channel_id,revision,account) VALUES(?,?,?)`, s.chat.ID, s.rev, "12")
				}
				s.deals(s.u)
				s.asks(false)
				s.attended(linked)
			})
		})
	}
}

// Whatever was answered in the meantime needn't be in the chat.
func TestOnlyWhatsOpenHasToBeInTheChat(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		first, _ := s.asks(false)
		second, _ := s.asks(false)
		s.hears(second)
		must(s.t, s.db.AnswerQuestion(s.ctx, first.ID, "Yes", s.u.ID))
		s.after(shown, 0, "she's asked about the other one")
		s.attended(true)
	})
}

// What isn't fresh was in the chat before, without a sound. So it's paged for.
func TestAReminderGoesOutAsAPage(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.asks(false)
		s.after(0, 1, "nobody was there")
		s.ack(s.latest(), s.u)
		s.after(29*time.Minute, 1, "she saw it")
		s.after(time.Minute, 2, "and forgot")
	})
}

// A post without a sound doesn't tell anybody, for example one that was on its way when the page began.
func TestAQuietPostIsPagedForToo(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.deals(s.u)
		q, _ := s.asks(false)
		s.posts("question:" + q.ID)
		s.after(shown-time.Second, 0, "the chat gets a moment")
		s.after(time.Second, 1, "it made no sound")
	})
}

// An approval expires after an hour, however long reminders wait.
func TestAPageNeverHoldsBackForLong(t *testing.T) {
	for minutes, want := range map[int64]time.Duration{0: 30 * time.Minute, 10: 10 * time.Minute, 24 * 60: 30 * time.Minute} {
		t.Run(want.String(), func(t *testing.T) {
			inAChat(t, func(s *scene) {
				must(s.t, s.db.PutSetting(s.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "critical", RemindMinutes: minutes}, false))
				s.deals(s.u)
				q, _ := s.asks(false)
				s.hears(q)
				s.after(want-time.Second, 0, "she has time to answer")
				s.after(time.Second, 1, "then it's a page")
			})
		})
	}
	if got := holdsFor(domain.PagingSettings{}, domain.EscalationPolicy{Steps: []domain.EscalationStep{{WaitMinutes: 600}}}, true); got != patience {
		t.Error("an urgent one waits for", got)
	}
}

// What nobody answered isn't put off by the next question.
func TestAnExhaustedPageDoesntHoldBackAgain(t *testing.T) {
	inAChat(t, func(s *scene) {
		s.asks(false)
		s.after(0, 1, "nobody is there")
		s.after(time.Minute, 2, "a second round")
		s.after(time.Minute, 2, "it's over")
		if p := s.latest(); p.Status != domain.PageExhausted {
			s.t.Fatalf("%+v", p)
		}
		s.deals(s.u)
		s.asks(false)
		s.attended(false)
		s.after(0, 3, "both are on a new page")
	})
}

func TestAPageStopsHoldingBackOnceNobodyIsThere(t *testing.T) {
	for name, change := range map[string]func(*scene){
		"she may only look now": func(s *scene) { s.u.Role = domain.RoleViewer; must(s.t, s.db.PutUser(s.ctx, &s.u)) },
		"she went home":         func(s *scene) { s.works(&s.u, "03:00", "03:01") },
		"her chat is gone":      func(s *scene) { s.exec(`UPDATE channels SET enabled=? WHERE id=?`, false, s.chat.ID) },
	} {
		t.Run(name, func(t *testing.T) {
			inAChat(t, func(s *scene) {
				grace := s.user("Grace", domain.RoleResponder)
				s.email(grace)
				s.exec(`DELETE FROM escalation_policies`)
				s.policy(1, grace)
				s.deals(s.u)
				q, _ := s.asks(false)
				s.hears(q)
				s.after(5*time.Minute, 0, "she's asked")
				change(s)
				s.after(0, 1, "somebody else has to know")
			})
		})
	}
}

// What came up after somebody got a page isn't in it, so their turn in the policy counts.
func TestTheLeadHearsWhatWasAddedLater(t *testing.T) {
	each(t, func(f *fixture) {
		must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "never"}, false))
		f.email(f.u)
		f.policy(1, f.u)
		f.request(false)
		f.after(0, 1, "Ada")
		f.ack(f.latest(), f.u)
		f.request(false)
		f.after(0, 2, "Ada again")
		f.clk.Advance(30 * time.Second)
		f.request(false)
		f.after(30*time.Second, 3, "the third request isn't in that")
		f.after(time.Minute, 3, "and now it's over")
	})
}

// Somebody with several chats is asked in one of them.
func TestOnlyOneChatRings(t *testing.T) {
	inAChat(t, func(s *scene) {
		follows := func(chat string, urgent bool) domain.Channel {
			ch, err := s.s.Channels().Create(s.ctx, domain.UserActor(s.u.ID), domain.Channel{UserID: s.u.ID, Kind: "telegram", Name: "Other", Enabled: true, UrgentOnly: urgent}, []byte(`{"botToken":"123:bot","chatId":"`+chat+`"}`))
			must(s.t, err)
			stored, err := s.db.Channel(s.ctx, ch.ID)
			must(s.t, err)
			app, err := s.s.Chat(s.ctx, stored)
			must(s.t, err)
			must(s.t, s.db.SaveChatPost(s.ctx, store.ChatPost{Channel: ch.ID, Revision: ChatDestination(app), Incident: s.i.ID, Item: "card", Message: "7"}, "", nil, 0))
			return stored
		}
		follows("13", true)
		follows("14", false)
		s.deals(s.u)
		s.asks(false)
		s.attended(true) // in the first one
		s.exec(`UPDATE channels SET urgent_only=? WHERE id=?`, true, s.chat.ID)
		p := s.latest()
		ch, err := s.s.Attended(s.ctx, s.i.ID, p.Reasons[0].RefID)
		must(s.t, err)
		if stored, err := s.db.Channel(s.ctx, ch); err != nil || stored.UrgentOnly {
			s.t.Fatalf("an ordinary question rings where only urgent ones may: %+v %v", stored, err)
		}
	})
}
