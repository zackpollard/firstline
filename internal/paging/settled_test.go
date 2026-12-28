package paging

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (f *fixture) askQuestion() domain.Question {
	q := domain.Question{IncidentID: f.i.ID, Body: "Can the host restart?"}
	must(f.t, f.db.InsertQuestion(f.ctx, &q))
	_, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonQuestion, RefID: q.ID, Text: q.Body})
	must(f.t, err)
	return q
}

func TestSettledPage(t *testing.T) {
	for _, tc := range []struct {
		status   domain.PageStatus
		decision domain.ToolCallStatus
	}{
		{domain.PageHeld, domain.CallApproved},
		{domain.PageActive, domain.CallRejected},
		{domain.PageExhausted, domain.CallExpired},
	} {
		t.Run(string(tc.status), func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				if tc.status == domain.PageHeld {
					f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
					must(t, f.db.PutUser(f.ctx, &f.u))
				}
				f.email(f.u)
				f.policy(1, f.u)
				must(t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "never"}, false))
				q := f.askQuestion()
				c := domain.ToolCall{IncidentID: &f.i.ID, Tool: "restart", Status: domain.CallPendingApproval, Args: []byte("{}")}
				must(t, f.db.InsertToolCall(f.ctx, &c))
				page, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonApproval, RefID: c.ID})
				must(t, err)
				f.tick()
				if tc.status == domain.PageExhausted {
					f.clk.Advance(time.Minute)
					f.tick()
				}
				must(t, f.db.AnswerQuestion(f.ctx, q.ID, "Yes", f.u.ID))
				f.restart()
				f.tick()
				if p := f.latest(); p.Status != tc.status || p.ID != page.ID {
					t.Fatal("approval is still open", p)
				}
				switch tc.decision {
				case domain.CallApproved:
					must(t, f.db.ApproveToolCall(f.ctx, c.ID, f.u.ID))
				case domain.CallRejected:
					must(t, f.db.RejectToolCall(f.ctx, c.ID, f.u.ID))
				default:
					must(t, f.db.DropToolCall(f.ctx, c.ID, tc.decision, ""))
				}
				sent := f.out.count()
				if tc.status == domain.PageHeld {
					f.clk.Set(*page.NextAt)
				} else {
					f.clk.Advance(30 * time.Minute)
				}
				for range 2 {
					f.restart()
					f.tick()
				}
				p := f.latest()
				if p.ID != page.ID || p.Status != domain.PageCancelled || p.EndedAt == nil || p.NextAt != nil || f.out.count() != sent {
					t.Fatal("settled requests were escalated", p)
				}
				if notes := f.notes("Page cancelled"); len(notes) != 1 || !strings.Contains(notes[0].Body, "requests") || !strings.Contains(string(notes[0].Data), p.ID) {
					t.Fatal(notes)
				}
			})
		})
	}
}

func TestAnsweredQuestionDropsRetry(t *testing.T) {
	each(t, func(f *fixture) {
		f.email(f.u)
		f.out.fail = true
		q := f.askQuestion()
		f.tick()
		must(f.t, f.db.AnswerQuestion(f.ctx, q.ID, "Yes", f.u.ID))
		f.out.fail = false
		f.clk.Advance(5 * time.Second)
		f.restart()
		f.tick()
		if p := f.latest(); p.Status != domain.PageCancelled || p.Deliveries[0].Status != domain.DeliveryDropped || f.out.count() != 1 {
			f.t.Fatal(p)
		}
	})
}

func TestOtherReasonsKeepPage(t *testing.T) {
	for _, kind := range []domain.PageReasonKind{domain.ReasonSeverity, domain.ReasonRequested, domain.ReasonHandover, domain.ReasonUnavailable, domain.ReasonUnresolved, domain.ReasonQuestion} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(f *fixture) {
				f.email(f.u)
				q := f.askQuestion()
				if kind == domain.ReasonQuestion {
					f.askQuestion()
				} else {
					_, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: f.i.ID, Kind: kind})
					must(f.t, err)
				}
				must(f.t, f.db.AnswerQuestion(f.ctx, q.ID, "Yes", f.u.ID))
				f.restart()
				f.tick()
				if p := f.latest(); p.Status != domain.PageActive || f.out.count() != 1 || len(f.notes("Page cancelled")) != 0 {
					f.t.Fatal(p)
				}
			})
		})
	}
}

func TestQuestionAnsweredAroundSend(t *testing.T) {
	for _, when := range []string{"before", "during"} {
		t.Run(when, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.email(f.u)
				q := f.askQuestion()
				p := f.latest()
				r, err := f.s.roster(f.ctx, f.clk.Now())
				must(t, err)
				must(t, f.db.Tx(f.ctx, func(ctx context.Context) error {
					_, err := f.s.advance(ctx, p, r, f.clk.Now())
					return err
				}))
				want := 0
				if when == "before" {
					must(t, f.db.AnswerQuestion(f.ctx, q.ID, "Yes", f.u.ID))
				} else {
					want = 1
					f.out.refuse = func(core.Mail) bool {
						if err := f.db.AnswerQuestion(f.ctx, q.ID, "Yes", f.u.ID); err != nil {
							t.Error(err)
						}
						return false
					}
				}
				must(t, f.s.sendDue(f.ctx))
				if got := f.latest(); got.Status != domain.PageCancelled || f.out.count() != want {
					t.Fatalf("page %s, sends %d, want cancelled and %d sends", got.Status, f.out.count(), want)
				}
				f.restart()
				f.tick()
				if len(f.notes("Page cancelled")) != 1 || f.out.count() != want {
					t.Fatal("repeated a cancellation or delivery")
				}
			})
		})
	}
}

func TestWithdrawnQuestionOnlyEndsItsOwnPage(t *testing.T) {
	each(t, func(f *fixture) {
		f.email(f.u)
		run := domain.Run{IncidentID: f.i.ID, Status: domain.RunWorking}
		must(f.t, f.db.CreateRun(f.ctx, &run))
		ask := func(body string) domain.Question {
			q := domain.Question{IncidentID: f.i.ID, RunID: &run.ID, Body: body}
			must(f.t, f.db.InsertQuestion(f.ctx, &q))
			_, err := f.s.Page(f.ctx, domain.AgentActor(run.ID), core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonQuestion, RefID: q.ID, Text: body})
			must(f.t, err)
			return q
		}
		first, second := ask("Is the disk new?"), ask("Can the host restart?")
		f.tick()
		page := f.latest()
		if len(page.Reasons) != 2 {
			f.t.Fatal(page)
		}
		for _, q := range []domain.Question{first, second} {
			_, err := f.db.WithdrawQuestion(f.ctx, f.i.ID, q.ID)
			must(f.t, err)
			f.tick()
			p := f.latest()
			if p.ID != page.ID || q.ID == first.ID && !p.Status.Live() || q.ID == second.ID && p.Status != domain.PageCancelled {
				f.t.Fatal(p)
			}
		}
	})
}
