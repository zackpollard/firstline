package paging

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestAutomatic(t *testing.T) {
	now := storetest.Start
	i := domain.Incident{ActiveSince: now.Add(-time.Hour), Severity: domain.SeverityMajor}
	for _, tc := range []struct {
		name, threshold string
		ready           bool
		minutes         int64
		history         []domain.PageReason
		want            []domain.PageReasonKind
	}{
		{"disabled", "never", false, 0, nil, nil},
		{"explicit minor", "minor", true, 0, nil, []domain.PageReasonKind{domain.ReasonSeverity}},
		{"both", "major", true, 60, nil, []domain.PageReasonKind{domain.ReasonSeverity, domain.ReasonUnresolved}},
		{"not due", "critical", true, 61, nil, nil},
		{"already higher", "major", true, 60, []domain.PageReason{{At: i.ActiveSince, Kind: domain.ReasonSeverity, Severity: domain.SeverityCritical}, {At: now, Kind: domain.ReasonUnresolved}}, nil},
		{"lower", "major", true, 0, []domain.PageReason{{At: now, Kind: domain.ReasonSeverity, Severity: domain.SeverityMinor}}, []domain.PageReasonKind{domain.ReasonSeverity}},
		{"explicit critical", "critical", false, 0, nil, nil},
		{"auto ready", "auto", true, 0, nil, nil},
		{"before reopen", "auto", false, 60, []domain.PageReason{{At: i.ActiveSince.Add(-time.Millisecond), Kind: domain.ReasonSeverity, Severity: domain.SeverityMajor}, {At: i.ActiveSince.Add(-time.Millisecond), Kind: domain.ReasonUnresolved}}, []domain.PageReasonKind{domain.ReasonSeverity, domain.ReasonUnresolved}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reasons, due := automatic(i, []domain.Page{{Reasons: tc.history}}, domain.PagingSettings{OnOpenSeverity: tc.threshold, UnresolvedMinutes: tc.minutes}, tc.ready, time.Time{}, now)
			var got []domain.PageReasonKind
			for _, r := range reasons {
				got = append(got, r.Kind)
			}
			if !slices.Equal(got, tc.want) || tc.minutes == 61 && !due.Equal(now.Add(time.Minute)) {
				t.Fatal(reasons, due)
			}
		})
	}
}

func TestFailedStepImmediate(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.policy(1, f.u, b)
		f.email(f.u)
		f.email(b)
		f.out.fail = true
		f.request(false)
		f.tick()
		for _, backoff := range []time.Duration{5, 10, 20} {
			f.clk.Advance(backoff * time.Second)
			f.restart()
			f.tick()
		}
		p := f.latest()
		if p.Step != 1 || len(p.Deliveries) != 2 || p.Deliveries[0].Attempts != 4 || p.Deliveries[1].Attempts != 1 || f.out.count() != 5 {
			t.Fatal(p)
		}
	})
}

func TestConcurrentTicksAndStaleStep(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		p := f.request(false)
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				if _, err := New(f.s.d).Tick(f.ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if f.out.count() != 1 {
			t.Fatal("duplicate send")
		}
		f.ack(*p, f.u)
		stale := *p
		stale.Step++
		if err := f.db.SavePage(f.ctx, *p, stale); !errors.Is(err, domain.ErrConflict) {
			t.Fatal("stale step overwrote ack", err)
		}
		if f.latest().Status != domain.PageAcked {
			t.Fatal(f.latest())
		}
	})
}

func TestDeletedAndOffDutyLead(t *testing.T) {
	for _, mode := range []string{"deleted", "off duty"} {
		t.Run(mode, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				b := f.user("Grace", domain.RoleResponder)
				f.email(f.u)
				f.email(b)
				p := f.request(false)
				f.ack(*p, b)
				q := f.request(false)
				if q.Step != -1 {
					t.Fatal(q)
				}
				if mode == "deleted" {
					must(t, f.db.DeleteUser(f.ctx, b.ID))
				} else {
					b.Hours = []domain.HoursWindow{{Days: []int{2}, Start: "10:00", End: "11:00"}}
					must(t, f.db.PutUser(f.ctx, &b))
				}
				f.restart()
				f.tick()
				v := f.latest()
				if v.Step != 0 || len(v.Deliveries) != 1 || v.Deliveries[0].UserID != f.u.ID {
					t.Fatal(v)
				}
			})
		})
	}
}

func TestUrgentRequestAndManagedPolicy(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		ch := f.email(f.u)
		ch.UrgentOnly = true
		_, err := f.s.Channels().Update(f.ctx, domain.System, ch, nil)
		must(t, err)
		other := f.email(f.u)
		other.Enabled = false
		_, err = f.s.Channels().Update(f.ctx, domain.System, other, nil)
		must(t, err)
		p := f.policy(2, f.u)
		p.Managed = true
		must(t, f.db.PutEscalationPolicy(f.ctx, &p))
		if err = f.s.DeletePolicy(f.ctx, domain.System, p.ID); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		if _, err = f.s.PutPolicy(f.ctx, domain.System, p); !errors.Is(err, domain.ErrManaged) {
			t.Fatal(err)
		}
		f.request(false)
		f.tick()
		if f.out.count() != 0 {
			t.Fatal("sent to an urgent-only or disabled channel")
		}
		req := core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonRequested, Urgent: true}
		by := domain.AgentActor("run")
		if _, err = f.s.Page(f.ctx, by, req); err == nil {
			t.Fatal("accepted urgency without a reason")
		}
		req.Text = "The backup is failing."
		_, err = f.s.Page(f.ctx, by, req)
		must(t, err)
		f.tick()
		v := f.latest()
		if len(v.Deliveries) != 1 || *v.Deliveries[0].ChannelID != ch.ID || v.Round != 2 {
			t.Fatal(v)
		}
		notes, err := f.db.Timeline(f.ctx, f.i.ID, 0, 50)
		must(t, err)
		if !slices.ContainsFunc(notes, func(n domain.TimelineEntry) bool {
			return n.Actor == by && strings.Contains(n.Title, "urgent") && n.Body == req.Text
		}) {
			t.Fatal(notes)
		}
	})
}

func TestRotaHandoverDuringHold(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.email(f.u)
		f.email(b)
		rota := domain.Rota{Name: "Primary", Slug: "primary", Timezone: "UTC", Members: []string{f.u.ID, b.ID}, StartsAt: f.clk.Now().Add(-23 * time.Hour), ShiftDays: 1}
		must(t, f.db.PutRota(f.ctx, &rota))
		p := domain.EscalationPolicy{IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "rota", ID: rota.ID}}, WaitMinutes: 1}}}
		must(t, f.db.PutEscalationPolicy(f.ctx, &p))
		page := f.request(false)
		if page.Status != domain.PageHeld || page.NextAt.Sub(f.clk.Now()) != time.Hour {
			t.Fatal(page)
		}
		f.clk.Advance(time.Hour)
		f.restart()
		f.tick()
		if got := f.latest(); len(got.Deliveries) != 1 || got.Deliveries[0].UserID != b.ID {
			t.Fatal(got)
		}
	})
}

func TestResolutionBeforeSend(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		p := f.request(true)
		r, err := f.s.roster(f.ctx, f.clk.Now())
		must(t, err)
		must(t, f.db.Tx(f.ctx, func(ctx context.Context) error { _, err := f.s.advance(ctx, *p, r, f.clk.Now()); return err }))
		d := f.latest().Deliveries[0]
		f.i.Status = domain.IncidentResolved
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		must(t, f.s.deliver(f.ctx, d))
		f.restart()
		f.tick()
		f.clk.Advance(2 * time.Hour)
		f.tick()
		if q := f.latest(); q.Status != domain.PageCancelled || q.Deliveries[0].Status != domain.DeliveryDropped || f.out.count() != 0 {
			t.Fatal(q)
		}
	})
}
