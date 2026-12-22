package paging

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	_ "github.com/zackpollard/firstline/internal/providers"
)

func TestHeldUntilNine(t *testing.T) {
	for _, tc := range []struct {
		name, start, end string
		day              int
	}{
		{"Sunday", "2026-12-20T03:00:00Z", "2026-12-20T09:00:00Z", 0},
		{"spring", "2027-03-27T03:00:00Z", "2027-03-28T08:00:00Z", 0},
		{"autumn", "2027-10-30T02:00:00Z", "2027-10-31T09:00:00Z", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.clk.Set(instant(t, tc.start))
				f.i.ActiveSince = f.clk.Now()
				must(t, f.db.UpdateIncident(f.ctx, &f.i))
				f.u.Timezone = "Europe/London"
				f.u.Hours = []domain.HoursWindow{{Days: []int{tc.day}, Start: "09:00", End: "18:00"}}
				must(t, f.db.PutUser(f.ctx, &f.u))
				f.email(f.u)
				p := f.request(false)
				end := instant(t, tc.end)
				if p.Status != domain.PageHeld || !p.NextAt.Equal(end) {
					t.Fatalf("%+v", p)
				}
				f.tick()
				f.failing(false)
				f.clk.Set(end.Add(-time.Millisecond))
				f.tick()
				if f.out.count() != 0 {
					t.Fatal("sent early")
				}
				notes, err := f.db.Timeline(f.ctx, f.i.ID, 0, 100)
				must(t, err)
				if len(f.notes("Nobody is in hours")) != 1 || notes[0].Title != "Someone is needed" || notes[1].Title != "Nobody is in hours until 09:00 Europe/London, so this waits" {
					t.Fatal(notes)
				}
				f.clk.Set(end)
				f.restart()
				f.tick()
				f.tick()
				q := f.latest()
				if q.Status != domain.PageActive || q.ID != p.ID || len(q.Deliveries) != 1 || f.out.count() != 1 {
					t.Fatalf("%+v", q)
				}
			})
		})
	}
}

func TestSeverityRaisesHeldPageOnce(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "18:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.email(f.u)
		p := f.request(false)
		f.tick()
		if p.Status != domain.PageHeld || f.out.count() != 0 {
			t.Fatal(p)
		}
		f.i.Severity = domain.SeverityCritical
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		f.i.Severity = domain.SeverityMajor
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.restart()
		f.tick()
		got := f.latest()
		if got.ID != p.ID || got.Round != 1 || got.Urgency != domain.UrgencyUrgent || len(got.Reasons) != 2 || got.Reasons[1].Severity != domain.SeverityCritical || f.out.count() != 1 {
			t.Fatalf("%+v", got)
		}
		if !strings.Contains(f.out.mail[0].Text, "Check the host.") || !strings.Contains(f.out.mail[0].Text, "https://firstline.example/app/incidents/1") {
			t.Fatal(f.out.mail)
		}
	})
}

func TestAlwaysPageAndUrgencyReset(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		comp := domain.Component{Name: "Photos", Slug: "photos"}
		must(t, f.db.PutComponent(f.ctx, &comp))
		f.i.Components = []domain.IncidentComponent{{ComponentID: comp.ID, Impact: domain.ImpactDegraded, AddedAt: f.clk.Now()}}
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.email(f.u)
		f.out.fail = true
		f.request(false)
		f.tick()
		f.failing(true)
		comp.AlwaysPage = true
		must(t, f.db.PutComponent(f.ctx, &comp))
		f.out.fail = false
		f.tick()
		f.clk.Advance(time.Minute)
		f.tick()
		p := f.latest()
		if p.Urgency != domain.UrgencyUrgent || p.Round != 1 || p.RoundsLeft != 2 || len(p.Deliveries) != 2 || p.Deliveries[0].Status != domain.DeliveryDropped || f.out.count() != 2 {
			t.Fatalf("%+v", p)
		}
		f.failing(false)
	})
}

func TestDefaultPolicyAndExhaustion(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		f.email(f.user("Grace", domain.RoleAdmin))
		f.email(f.user("Linus", domain.RoleResponder))
		f.request(false)
		f.tick()
		first := f.latest()
		if first.PolicyID != nil || first.RoundsLeft != 2 || len(first.Deliveries) != 2 || first.NextAt.Sub(f.clk.Now()) != 5*time.Minute {
			t.Fatal(first)
		}
		f.clk.Advance(5 * time.Minute)
		f.tick()
		f.clk.Advance(5 * time.Minute)
		f.tick()
		p := f.latest()
		if p.Status != domain.PageExhausted || p.Round != 1 || p.RoundsLeft != 0 || f.out.count() != 4 {
			t.Fatalf("%+v", p)
		}
		f.clk.Advance(30*time.Minute - time.Millisecond)
		f.tick()
		if f.latest().ID != p.ID {
			t.Fatal("retried early")
		}
		f.clk.Advance(time.Millisecond)
		f.restart()
		f.tick()
		f.tick()
		q := f.latest()
		if q.ID == p.ID || len(q.Reasons) != 1 || q.Reasons[0] != p.Reasons[0] || q.Urgency != p.Urgency || f.out.count() != 6 {
			t.Fatal(q)
		}
	})
}

func TestAllChannelsFail(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		f.email(f.u)
		f.out.fail = true
		f.request(false)
		f.tick()
		for n, delay := range []time.Duration{5, 10, 20} {
			f.clk.Advance(delay*time.Second - time.Millisecond)
			f.tick()
			if f.out.count() != 2*(n+1) {
				t.Fatal("early retry")
			}
			f.clk.Advance(time.Millisecond)
			f.restart()
			f.tick()
		}
		p := f.latest()
		if p.Round != 1 || p.RoundsLeft != 2 || p.NextAt.Sub(f.clk.Now()) != 2*time.Minute || f.out.count() != 8 {
			t.Fatalf("%+v", p)
		}
		for _, d := range p.Deliveries {
			if d.Status != domain.DeliveryFailed || strings.Contains(d.Error, "credentials") || d.Attempts != 4 {
				t.Fatal(d)
			}
		}
		f.failing(true)
		f.out.fail = false
		f.clk.Advance(2*time.Minute - time.Millisecond)
		f.tick()
		if f.out.count() != 8 {
			t.Fatal("failed round retried too soon")
		}
		f.clk.Advance(time.Millisecond)
		f.tick()
		f.failing(false)
		if f.out.count() != 10 {
			t.Fatal("no recovery")
		}
	})
}

func TestUnreachablePolicy(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		grace := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.email(grace)
		f.policy(1, f.u, grace)
		f.u.Disabled = true
		must(t, f.db.PutUser(f.ctx, &f.u))
		must(t, f.db.DeleteUser(f.ctx, grace.ID))
		f.request(false)
		f.tick()
		f.tick()
		p := f.latest()
		if len(p.Deliveries) != 0 || p.Round != 1 || p.RoundsLeft != 1 || p.Status != domain.PageActive {
			t.Fatal(p)
		}
		f.failing(true)
	})
}

func TestCrashRecovery(t *testing.T) {
	for _, point := range []string{"claim", "send", "record"} {
		t.Run(point, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				ch := f.email(f.u)
				p := f.request(false)
				r, err := f.s.roster(f.ctx, f.clk.Now())
				must(t, err)
				must(t, f.db.Tx(f.ctx, func(ctx context.Context) error { _, err := f.s.advance(ctx, *p, r, f.clk.Now()); return err }))
				d := f.latest().Deliveries[0]
				if point == "record" {
					must(t, f.s.deliver(f.ctx, d))
					if q := f.latest(); q.NextAt != nil || q.Deliveries[0].SentAt == nil {
						t.Fatal("expected a recorded delivery before step reconciliation")
					}
				} else {
					claimed, err := f.db.ClaimPageDelivery(f.ctx, d, f.clk.Now())
					must(t, err)
					if !claimed {
						t.Fatal("not claimed")
					}
					if point == "send" {
						stored, err := f.db.Channel(f.ctx, ch.ID)
						must(t, err)
						provider, err := f.s.provider(f.ctx, stored, "")
						must(t, err)
						_, err = provider.Send(f.ctx, channels.Message{Title: p.Title, AckURL: f.s.token(d.ID)})
						must(t, err)
					}
				}
				count := f.out.count()
				f.restart()
				f.clk.Advance(2*time.Minute - time.Millisecond)
				f.tick()
				if f.out.count() != count {
					t.Fatal("lease lost")
				}
				f.clk.Advance(time.Millisecond)
				f.tick()
				f.tick()
				if point != "record" {
					count++
				}
				if f.out.count() != count || len(f.latest().Deliveries) != 1 || f.latest().Deliveries[0].Status != domain.DeliverySent {
					t.Fatal(f.latest())
				}
				if point == "send" && !strings.Contains(f.out.mail[1].Text, f.s.token(d.ID)) {
					t.Fatal("retry changed the link")
				}
			})
		})
	}
}

func TestAtomicRequestsAndAck(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		rollback := errors.New("rollback")
		req := core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonRequested, Text: "Get help."}
		err := f.db.Tx(f.ctx, func(ctx context.Context) error {
			if _, err := f.s.Page(ctx, domain.System, req); err != nil {
				return err
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		pages, err := f.db.IncidentPages(f.ctx, f.i.ID)
		must(t, err)
		if len(pages) != 0 {
			t.Fatal("page escaped transaction")
		}
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if _, err := f.s.Page(f.ctx, domain.System, req); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		p := f.latest()
		if len(p.Reasons) != 4 {
			t.Fatal("lost reason", p)
		}
		f.room.fail = true
		if _, err = f.s.Ack(f.ctx, p.ID, f.u.ID, "console"); err == nil || f.latest().Status != domain.PageActive {
			t.Fatal("partial acknowledgement")
		}
		f.room.fail = false
		f.ack(p, f.u)
		f.ack(p, f.u)
		messages, err := f.db.Messages(f.ctx, f.i.ID, 0, 100)
		must(t, err)
		if len(messages) != 1 || messages[0].AuthorID != f.u.ID || messages[0].Kind != domain.MessageAck || messages[0].Body != "Ada acknowledged the page." {
			t.Fatal(messages)
		}
	})
}

func TestPageTimeline(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		runner := domain.Runner{Name: "atlas", PublicKey: "key"}
		must(t, f.db.CreateRunner(f.ctx, &runner))
		c := domain.ToolCall{Actor: domain.AgentActor("run"), Tool: "docker_stop", Class: domain.ClassWrite, RunnerID: &runner.ID, IncidentID: &f.i.ID, Status: domain.CallPendingApproval, Args: []byte(`{"container":"photos"}`), Reason: "a claim"}
		must(t, f.db.InsertToolCall(f.ctx, &c))
		f.policy(1, f.u)
		f.email(f.u)
		other := f.email(f.u)
		other.Name = "Email"
		other.Position = 1
		_, err := f.s.Channels().Update(f.ctx, domain.System, other, nil)
		must(t, err)
		p, err := f.s.Page(f.ctx, c.Actor, core.PageRequest{IncidentID: f.i.ID, RefID: c.ID, Kind: domain.ReasonApproval, Text: "invented"})
		must(t, err)
		f.tick()
		f.restart()
		f.tick()
		f.clk.Advance(time.Minute)
		f.tick()
		f.tick()
		f.ack(f.latest(), f.u)
		notes := f.notes("")
		if len(notes) != 4 || notes[3].Title != "Ada saw the page, from the console" || notes[0].Title != "Someone is needed: approval for docker_stop on atlas" || notes[0].Body != c.ApprovalText("atlas") || notes[1].Title != "Paged Ada (Phone, Email)" || notes[2].Title != "Nobody answered" || p.Reasons[0].Text != "Stop photos on atlas\nThe responder's claim, not checked: a claim" {
			t.Fatal(notes)
		}
	})
}

// A page only names the script and says what came of it before. The timeline keeps all of it.
func TestAPageForACommandThatWasTriedBefore(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		runner, app := domain.Runner{Name: "atlas", PublicKey: "key"}, domain.Component{Slug: "photos", Name: "Photos"}
		must(t, f.db.CreateRunner(f.ctx, &runner))
		must(t, f.db.PutComponent(f.ctx, &app))
		args, err := json.Marshal(map[string]any{"command": strings.Repeat("echo waiting >> /srv/app.log\n", 40) + "echo end", "expected": "end", "seconds": 5})
		must(t, err)
		call := func(status domain.IncidentStatus, c domain.ToolCall) domain.ToolCall {
			i := domain.Incident{Title: "Photos is down", Status: status, Severity: domain.SeverityMajor, Components: []domain.IncidentComponent{{ComponentID: app.ID, Impact: domain.ImpactOutage, AddedAt: f.clk.Now()}}}
			must(t, f.db.CreateIncident(f.ctx, &i))
			c.Tool, c.Class, c.RunnerID, c.Args, c.Actor, c.IncidentID = "run_command", domain.ClassDangerous, &runner.ID, args, domain.AgentActor("run"), &i.ID
			must(t, f.db.InsertToolCall(f.ctx, &c))
			f.clk.Advance(time.Hour)
			return c
		}
		now := f.clk.Now()
		call(domain.IncidentResolved, domain.ToolCall{Status: domain.CallSucceeded, StartedAt: &now, FinishedAt: &now})
		c := call(domain.IncidentInvestigating, domain.ToolCall{Status: domain.CallPendingApproval, Reason: "it may be stuck"})
		p, err := f.s.Page(f.ctx, c.Actor, core.PageRequest{IncidentID: *c.IncidentID, RefID: c.ID, Kind: domain.ReasonApproval})
		must(t, err)
		const before = "\nTried before: "
		words, history, _ := strings.Cut(p.Reasons[0].Text, before)
		if words != "Run a script on atlas\nThe responder's claim, not checked: it may be stuck" || !strings.Contains(history, " UTC, unclear (#") || strings.Contains(history, "echo") {
			t.Error(p.Reasons[0].Text)
		}
		f.i.ID = *c.IncidentID
		notes := f.notes("Someone is needed")
		if len(notes) != 1 {
			t.Fatal(notes)
		}
		request, kept, _ := strings.Cut(notes[0].Body, before)
		if request != c.ApprovalText("atlas") || strings.Count(request, "│ echo waiting") != 40 || !strings.Contains(request, "│ echo end\n") || kept != history {
			t.Error(request, kept)
		}
	})
}

func TestPageTimelineWithRetry(t *testing.T) {
	each(t, func(f *fixture) {
		f.email(f.u)
		f.channel(f.u, "email", `{"to":"broken@example.org"}`)
		f.out.refuse = func(m core.Mail) bool { return m.To == "broken@example.org" }
		p := f.request(false)
		f.tick()
		if notes := f.notes("Paged"); len(notes) != 1 || notes[0].Title != "Paged Ada (Phone)" {
			f.t.Fatal(notes)
		}
		f.clk.Advance(5 * time.Second)
		f.tick()
		f.ack(*p, f.u)
		if notes := f.notes("Paged"); len(notes) != 1 {
			f.t.Fatal(notes)
		}
	})
}
