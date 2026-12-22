package paging

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func (f *fixture) notes(title string) []domain.TimelineEntry {
	f.t.Helper()
	list, err := f.db.Timeline(f.ctx, f.i.ID, 0, 500)
	must(f.t, err)
	return slices.DeleteFunc(list, func(e domain.TimelineEntry) bool { return !strings.Contains(e.Title, title) })
}

// Ada hears at 17:58 and her day ends before Grace's turn, which is never in hours
// on a Monday. Someone has to hear when the hold ends at nine.
func TestHoldMidRoundTellsWhoeverIsInFirst(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.clk.Set(instant(t, "2026-12-20T17:58:00Z"))
		f.u.Hours = []domain.HoursWindow{{Days: []int{0, 1}, Start: "09:00", End: "18:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		b := f.user("Grace", domain.RoleResponder)
		b.Hours = []domain.HoursWindow{{Days: []int{3}, Start: "09:00", End: "18:00"}}
		must(t, f.db.PutUser(f.ctx, &b))
		f.email(f.u)
		f.email(b)
		p := f.policy(1, f.u, b)
		p.Steps[0].WaitMinutes = 5
		must(t, f.db.PutEscalationPolicy(f.ctx, &p))
		f.request(false)
		f.tick()
		f.clk.Advance(5 * time.Minute)
		f.tick()
		morning := instant(t, "2026-12-21T09:00:00Z")
		if q := f.latest(); q.Status != domain.PageHeld || !q.NextAt.Equal(morning) || f.out.count() != 1 {
			t.Fatalf("%+v", q)
		}
		f.clk.Set(morning)
		f.restart()
		f.tick()
		if q := f.latest(); q.Status != domain.PageActive || q.RoundsLeft != 1 || f.out.count() != 2 || f.out.mail[1].To != f.u.Email {
			t.Fatalf("nobody was told when the hold ended: %+v", q)
		}
	})
}

func TestPushoverAckWhileHeld(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.clk.Set(instant(t, "2026-12-20T17:59:30Z"))
		f.u.Hours = []domain.HoursWindow{{Days: []int{0, 1}, Start: "09:00", End: "18:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		f.policy(2, f.u)
		var acked, cancelled atomic.Bool
		f.route(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.URL.Path == "/1/receipts/rcpt.json" && acked.Load():
				fmt.Fprint(w, `{"status":1,"acknowledged":1}`)
			case r.URL.Path == "/1/receipts/rcpt/cancel.json":
				cancelled.Store(true)
				fmt.Fprint(w, `{"status":1}`)
			default:
				fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
			}
		})
		f.request(false)
		f.tick()
		f.clk.Advance(time.Minute)
		next := f.tick()
		if q := f.latest(); q.Status != domain.PageHeld || next.After(f.clk.Now().Add(10*time.Second)) {
			t.Fatal("won't look for an acknowledgement until", next, q)
		}
		acked.Store(true)
		f.clk.Set(next)
		f.tick()
		if q := f.latest(); q.Status != domain.PageAcked || !cancelled.Load() {
			t.Fatal("ignored an acknowledgement because the page is held", q)
		}
	})
}

// A's hours open at nine, but B has the rota by then and starts at noon.
func TestHoldIgnoresHoursAfterShiftEnds(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.clk.Set(instant(t, "2026-12-21T03:00:00Z"))
		b := f.user("Grace", domain.RoleResponder)
		f.u.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}
		b.Hours = []domain.HoursWindow{{Days: []int{1}, Start: "12:00", End: "17:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		must(t, f.db.PutUser(f.ctx, &b))
		f.email(f.u)
		f.email(b)
		rota := domain.Rota{Name: "Primary", Slug: "primary", Timezone: "UTC", Members: []string{f.u.ID, b.ID}, StartsAt: instant(t, "2026-12-20T08:00:00Z"), ShiftDays: 1}
		must(t, f.db.PutRota(f.ctx, &rota))
		p := domain.EscalationPolicy{IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "rota", ID: rota.ID}}, WaitMinutes: 1}}}
		must(t, f.db.PutEscalationPolicy(f.ctx, &p))
		if page := f.request(false); page.Status != domain.PageHeld || !page.NextAt.Equal(instant(t, "2026-12-21T12:00:00Z")) {
			t.Fatalf("held until %v", page.NextAt)
		}
	})
}

// Ada's first channel gets through at once. Her second is stuck, claimed by a
// leader that died. Grace still hears after Ada's minute.
func TestStuckChannelDoesNotDelayNextStep(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.channel(f.u, "email", `{"to":"stuck@example.org"}`)
		f.email(b)
		f.policy(1, f.u, b)
		p := f.request(false)
		r, err := f.s.roster(f.ctx, f.clk.Now())
		must(t, err)
		must(t, f.db.Tx(f.ctx, func(ctx context.Context) error { _, err := f.s.advance(ctx, *p, r, f.clk.Now()); return err }))
		claimed, err := f.db.ClaimPageDelivery(f.ctx, f.latest().Deliveries[1], f.clk.Now())
		must(t, err)
		if !claimed {
			t.Fatal("not claimed")
		}
		f.restart()
		f.tick()
		f.clk.Advance(time.Minute)
		f.tick()
		q := f.latest()
		if q.Step != 1 || f.out.count() != 2 || f.out.mail[1].To != b.Email {
			t.Fatalf("the next person waited for a stuck channel: %+v", q)
		}
		f.clk.Advance(time.Minute)
		if next := f.tick(); !next.After(f.clk.Now()) {
			t.Fatal("the abandoned delivery keeps the loop spinning", next)
		}
	})
}

// A retry is worth waiting for while nobody else is left to tell: at the last step,
// when the steps after it reach nobody, and when everyone has gone home.
func TestLastPersonGetsTheirRetries(t *testing.T) {
	for _, rest := range []string{"last step", "nobody reachable", "nobody in hours"} {
		t.Run(rest, func(t *testing.T) {
			each(t, func(f *fixture) {
				t := f.t
				f.email(f.u)
				f.channel(f.u, "email", `{"to":"stuck@example.org"}`)
				people := []domain.User{f.u}
				if rest != "last step" {
					people = append(people, f.user("Grace", domain.RoleResponder))
				}
				f.policy(1, people...)
				if rest == "nobody in hours" {
					f.email(people[1])
					for _, u := range people {
						u.Hours = []domain.HoursWindow{{Days: []int{0}, Start: "09:00", End: "12:01"}}
						must(t, f.db.PutUser(f.ctx, &u))
					}
				}
				p := f.request(false)
				r, err := f.s.roster(f.ctx, f.clk.Now())
				must(t, err)
				must(t, f.db.Tx(f.ctx, func(ctx context.Context) error { _, err := f.s.advance(ctx, *p, r, f.clk.Now()); return err }))
				_, err = f.db.ClaimPageDelivery(f.ctx, f.latest().Deliveries[1], f.clk.Now())
				must(t, err)
				f.restart()
				f.tick()
				f.clk.Advance(time.Minute)
				if next := f.tick(); f.latest().Status != domain.PageActive || !next.After(f.clk.Now()) {
					t.Fatal(f.latest().Status, next)
				}
				f.clk.Advance(time.Minute)
				f.tick()
				if f.out.count() != 2 || f.out.mail[1].To != "stuck@example.org" {
					t.Fatal("gave up on a channel with nobody left to ask", f.out.mail)
				}
				want := domain.PageExhausted
				if rest == "nobody in hours" {
					want = domain.PageHeld
				}
				if q := f.latest(); q.Status != want {
					t.Fatal(q.Status)
				}
			})
		})
	}
}

func TestUnreachableRoundIsRecordedOnce(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.request(false)
		for range 4 {
			f.tick()
			f.clk.Advance(2 * time.Minute)
		}
		notes := f.notes("Nobody could be paged")
		if len(notes) != 1 {
			t.Fatal("silence without one recorded reason", notes)
		}
		f.email(f.u)
		f.tick()
		if f.out.count() != 1 {
			t.Fatal("not told once reachable")
		}
	})
}

// One provider hangs. The tick moves on, the other person hears, and the page is
// cancelled meanwhile. When the provider answers at last, its repeats are stopped.
func TestHangingProvider(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.s.patience = 20 * time.Millisecond
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		f.email(f.u)
		answer, cancelled := make(chan struct{}), make(chan struct{})
		f.route(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/cancel.json") {
				close(cancelled)
			} else {
				<-answer
			}
			fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
		})
		release := sync.OnceFunc(func() { close(answer) })
		t.Cleanup(release) // the server only closes once every request has its answer
		p := f.request(false)
		next := f.tick()
		if next.After(f.clk.Now().Add(5*time.Second)) || next.Equal(f.clk.Now()) {
			t.Fatal("won't come back until", next)
		}
		for deadline := time.Now().Add(10 * time.Second); f.out.count() == 0 && time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			f.tick()
		}
		for range 3 {
			f.tick()
		}
		if f.out.count() != 1 {
			t.Fatal("a hanging provider held up another, or overlapping ticks repeated it", f.out.count())
		}
		must(t, f.s.CancelForIncident(f.ctx, f.i.ID, "No longer needed"))
		f.tick()
		release()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			f.tick()
			q, err := f.db.Page(f.ctx, p.ID)
			must(t, err)
			select {
			case <-cancelled:
				if q.Deliveries[0].ProviderRef == "" && q.Status == domain.PageCancelled {
					return
				}
			default:
			}
			if time.Now().After(deadline) {
				t.Fatal("left the phone repeating a cancelled page", q)
			}
		}
	})
}
