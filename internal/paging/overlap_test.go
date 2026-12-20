package paging

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// during runs something once in the middle of the next tick, after it has read the
// clock and before it looks at any incident.
func (f *fixture) during(change func()) {
	done := false
	f.s.d.ResponderReady = func(context.Context) bool {
		if !done {
			done = true
			f.clk.Advance(time.Second)
			change()
		}
		return true
	}
}

// While a tick is under way, someone asks for help, someone else answers, and then
// it turns critical. The tick's own page must still count as the newest, or it's
// never cancelled and blocks every page after it.
func TestPageRaisedByAnOlderTick(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		f.during(func() {
			f.ack(*f.request(false), f.u)
			f.i.Severity = domain.SeverityCritical
			must(t, f.db.UpdateIncident(f.ctx, &f.i))
		})
		f.tick()
		f.tick()
		if q := f.latest(); q.Status != domain.PageActive || f.out.count() != 1 {
			t.Fatalf("the critical page is hidden behind an answered one: %+v", q)
		}
		f.i.Status = domain.IncidentResolved
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		f.clk.Advance(time.Minute)
		f.i.Status, f.i.ActiveSince = domain.IncidentInvestigating, f.clk.Now()
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		if q := f.latest(); q.Status != domain.PageActive || f.out.count() != 2 {
			t.Fatalf("nobody was told after the reopen: %+v", q)
		}
	})
}

// An incident that opens while a tick is under way gets one page, not one that the
// next tick takes for a leftover.
func TestIncidentOpensDuringTick(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.email(f.u)
		f.during(func() {
			f.i.Severity, f.i.ActiveSince = domain.SeverityCritical, f.clk.Now()
			must(t, f.db.UpdateIncident(f.ctx, &f.i))
		})
		f.tick()
		f.tick()
		pages, err := f.db.IncidentPages(f.ctx, f.i.ID)
		must(t, err)
		if len(pages) != 1 || f.out.count() != 1 || len(f.notes("Page cancelled")) != 0 {
			t.Fatal("cancelled the page for an incident that had just opened", len(pages), f.out.count())
		}
	})
}

// A leader dies after Ada's first message and before it tries her second. The wait
// is over when the next one starts, and her second channel is still owed a try.
func TestUntriedChannelIsNotSkipped(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.channel(f.u, domain.ChannelEmail, `{"to":"second@example.org"}`)
		f.email(b)
		f.policy(1, f.u, b)
		p := f.request(false)
		r, err := f.s.roster(f.ctx, f.clk.Now())
		must(t, err)
		must(t, f.db.Tx(f.ctx, func(ctx context.Context) error { _, err := f.s.advance(ctx, *p, r, f.clk.Now()); return err }))
		must(t, f.s.deliver(f.ctx, f.latest().Deliveries[0]))
		f.restart()
		f.clk.Advance(2 * time.Minute)
		f.tick()
		if f.out.count() != 3 || f.out.mail[1].To != "second@example.org" || f.out.mail[2].To != b.Email {
			t.Fatal("want Ada's second channel, then Grace", f.out.mail)
		}
	})
}

// Telegram hangs. Ada's acknowledgement in Pushover is still seen on time.
func TestHangingPollDoesNotDelayOthers(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.s.patience = 200 * time.Millisecond
		f.channel(f.u, domain.ChannelPushover, `{"token":"app","user":"key"}`)
		f.channel(f.u, domain.ChannelTelegram, `{"botToken":"123:bot","chatId":"12"}`)
		release := make(chan struct{})
		var polls atomic.Int32
		var pressed atomic.Bool
		f.route(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/getUpdates"):
				<-release
				fmt.Fprint(w, `{"ok":true,"result":[]}`)
			case strings.HasPrefix(r.URL.Path, "/bot"):
				fmt.Fprint(w, `{"ok":true,"result":{"message_id":7}}`)
			case r.URL.Path == "/1/receipts/rcpt.json":
				polls.Add(1)
				if pressed.Load() {
					fmt.Fprint(w, `{"status":1,"acknowledged":1}`)
					return
				}
				fallthrough
			default:
				fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
			}
		})
		defer close(release)
		f.request(false)
		f.tick()
		f.clk.Advance(10 * time.Second)
		f.tick()
		pressed.Store(true)
		f.clk.Advance(10 * time.Second)
		f.tick()
		for deadline := time.Now().Add(5 * time.Second); f.latest().Status != domain.PageAcked; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("Pushover was asked only", polls.Load(), "times because Telegram hung")
			}
		}
	})
}

// Pushover stops offering the button after an hour. A page held until morning
// must not go on asking about it all night.
func TestExpiredReceiptIsNotPolled(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		f.clk.Set(instant(t, "2026-12-20T17:59:30Z"))
		f.u.Hours = []domain.HoursWindow{{Days: []int{0, 1}, Start: "09:00", End: "18:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.channel(f.u, domain.ChannelPushover, `{"token":"app","user":"key"}`)
		f.policy(2, f.u)
		var polls atomic.Int32
		f.route(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/1/receipts/rcpt.json" {
				polls.Add(1)
			}
			fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
		})
		f.request(false)
		f.tick()
		f.clk.Advance(61 * time.Minute)
		f.tick()
		if f.latest().Status != domain.PageHeld || polls.Load() != 1 {
			t.Fatal("want one last look", f.latest(), polls.Load())
		}
		f.clk.Advance(10 * time.Second)
		if next := f.tick(); polls.Load() != 1 || next.Sub(f.clk.Now()) < time.Hour {
			t.Fatal("still asking about an expired receipt", polls.Load(), next)
		}
	})
}
