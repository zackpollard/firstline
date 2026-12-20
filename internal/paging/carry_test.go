package paging

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Ada acknowledges an urgent page at two and falls asleep again. A routine
// question arrives for the morning. It must not swallow the urgent reminder.
func TestUrgentReminderReachesPastHeldPage(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.i.ActiveSince = f.clk.Now()
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.email(f.u)
		f.request(true)
		f.tick()
		urgent := f.latest()
		f.ack(urgent, f.u)
		f.clk.Advance(10 * time.Minute)
		f.request(false)
		f.tick()
		if q := f.latest(); q.Status != domain.PageHeld || f.out.count() != 1 {
			t.Fatal(q)
		}
		f.clk.Advance(20 * time.Minute)
		f.tick()
		f.tick()
		q := f.latest()
		old, err := f.db.Page(f.ctx, urgent.ID)
		must(t, err)
		if q.Status != domain.PageActive || q.Urgency != domain.UrgencyUrgent || f.out.count() != 2 || old.RemindedAt == nil {
			t.Fatalf("an urgent incident went quiet until morning: %+v", q)
		}
	})
}

// Nobody answered an urgent page. A routine request before the half hour is up
// replaces it, and has to carry what was never acknowledged.
func TestNewPageCarriesExhaustedOne(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.i.ActiveSince = f.clk.Now()
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.email(f.u)
		f.policy(1, f.u)
		question := domain.Question{IncidentID: f.i.ID, Body: "Can the host restart?"}
		must(t, f.db.InsertQuestion(f.ctx, &question))
		_, err := f.s.Page(f.ctx, domain.System, core.PageRequest{Kind: domain.ReasonQuestion, IncidentID: f.i.ID, RefID: question.ID, Text: question.Body, Urgent: true})
		must(t, err)
		f.tick()
		f.clk.Advance(time.Minute)
		f.tick()
		if q := f.latest(); q.Status != domain.PageExhausted {
			t.Fatal(q)
		}
		f.clk.Advance(5 * time.Minute)
		f.request(false)
		f.tick()
		q := f.latest()
		if q.Status != domain.PageActive || q.Urgency != domain.UrgencyUrgent || len(q.Reasons) != 2 || q.Reasons[0].RefID != question.ID || f.out.count() != 2 {
			t.Fatalf("lost an urgent page nobody answered: %+v", q)
		}
	})
}

// A weekend of unanswered pages is history. Resolving ends only the last of them.
func TestResolvingLeavesOldPagesAlone(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		f.policy(1, f.u)
		f.request(false)
		for range 4 {
			f.tick()
			f.clk.Advance(time.Minute)
			f.tick()
			f.clk.Advance(30 * time.Minute)
		}
		f.i.Status = domain.IncidentResolved
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		f.tick()
		pages, err := f.db.IncidentPages(f.ctx, f.i.ID)
		must(t, err)
		if len(pages) != 4 || pages[0].Status != domain.PageCancelled || pages[1].Status != domain.PageExhausted || len(f.notes("Page cancelled")) != 1 {
			t.Fatal("rewrote pages nobody answered", len(pages), f.notes("Page cancelled"))
		}
		ids, err := f.db.PagingIncidents(f.ctx)
		must(t, err)
		if len(ids) != 0 {
			t.Fatal("a resolved incident is looked at forever")
		}
	})
}
