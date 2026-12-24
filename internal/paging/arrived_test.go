package paging

import (
	"math/rand/v2"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// steps pages one person after the other, and waits five minutes for each.
func (f *fixture) steps(repeat int, users ...domain.User) {
	p := f.policy(repeat, users...)
	for n := range p.Steps {
		p.Steps[n].WaitMinutes = 5
	}
	must(f.t, f.db.PutEscalationPolicy(f.ctx, &p))
}

// reporting is a paired phone that has said before that something arrived.
func (f *fixture) reporting(u domain.User) *phone {
	p := f.phone()
	p.pair(u)
	p.ask("POST", "/device/test", "", 200)
	p.says(p.last()["arrivedUrl"], 204)
	return p
}

func TestNextStepComesEarlyWhenAPhoneIsSilent(t *testing.T) {
	each(t, func(f *fixture) {
		t, grace := f.t, f.user("Grace", domain.RoleAdmin)
		p := f.reporting(f.u)
		f.email(grace)
		f.email(f.u) // which can't say whether anybody saw it
		f.steps(2, f.u, grace)
		f.request(false)
		if next := f.tick(); !next.Equal(f.clk.Now().Add(time.Minute)) {
			t.Fatal("nobody looks again in a minute:", next.Sub(f.clk.Now()))
		}
		f.clk.Advance(time.Minute - time.Millisecond)
		f.tick()
		if f.out.count() != 1 {
			t.Fatal("too early")
		}
		f.clk.Advance(time.Millisecond)
		f.tick()
		if f.out.count() != 2 || f.latest().Step != 1 {
			t.Fatal("Grace doesn't hear any sooner")
		}
		if len(f.notes("No sign that the page reached Ada")) != 1 {
			t.Fatal("nobody can tell why Grace was paged so soon", f.notes(""))
		}
		// Now the phone is back, which changes nothing about who has been paged.
		p.says(p.last()["arrivedUrl"], 204)
		f.tick()
		if now := f.latest(); now.Step != 1 || now.Deliveries[0].ArrivedAt == nil && now.Deliveries[1].ArrivedAt == nil {
			t.Fatal(now)
		}
	})
}

func TestNextStepWaitsForAPhoneThatGotThePage(t *testing.T) {
	each(t, func(f *fixture) {
		t, grace := f.t, f.user("Grace", domain.RoleAdmin)
		p := f.reporting(f.u)
		f.email(grace)
		f.steps(2, f.u, grace)
		start := f.clk.Now()
		f.request(false)
		f.tick()
		f.clk.Advance(20 * time.Second)
		for range 2 {
			p.says(p.last()["arrivedUrl"], 204)
		}
		if next := f.tick(); !next.Equal(start.Add(5 * time.Minute)) {
			t.Fatal("the wait isn't as long as the policy says:", next.Sub(start))
		}
		f.clk.Set(start.Add(5*time.Minute - time.Second))
		f.tick()
		if f.out.count() != 0 {
			t.Fatal("the phone got the page, and Grace is paged all the same")
		}
		f.clk.Advance(time.Second)
		f.tick()
		if f.out.count() != 1 || len(f.notes("No sign")) != 0 {
			t.Fatal(f.out.count(), f.notes(""))
		}
	})
}

// Not every phone can reach the server from outside.
func TestPhoneThatNeverReports(t *testing.T) {
	each(t, func(f *fixture) {
		t, grace := f.t, f.user("Grace", domain.RoleAdmin)
		p := f.phone()
		p.pair(f.u)
		f.email(grace)
		f.steps(2, f.u, grace)
		f.request(false)
		f.tick()
		f.clk.Advance(4 * time.Minute)
		f.tick()
		if p.count() != 1 || f.out.count() != 0 {
			t.Fatal("its silence means nothing")
		}
	})
}

// A computer reports by day and is off at night, so its silence can't wake the next person sooner.
// The same page in a browser on a phone is as good as an app.
func TestOnlyThePhoneInYourPocketCanBeSilent(t *testing.T) {
	each(t, func(f *fixture) {
		t, grace := f.t, f.user("Grace", domain.RoleAdmin)
		f.email(grace)
		f.steps(5, f.u, grace)
		p := f.phone()
		ch, err := f.s.Channels().Create(f.ctx, domain.UserActor(f.u.ID), domain.Channel{UserID: f.u.ID, Kind: kindPush, Name: "Browser", Enabled: true}, p.subscription("/browser"))
		must(t, err)
		for browser, wait := range map[string]time.Duration{
			"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/146.0.0.0 Safari/537.36":                                   5 * time.Minute,
			"Mozilla/5.0 (iPhone; CPU iPhone OS 26_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.2 Mobile/15E148 Safari/604.1": time.Minute,
		} {
			must(t, f.db.ForgetDevice(f.ctx, ch.ID))
			must(t, f.s.Channels().Test(f.ctx, ch.ID))
			r := httptest.NewRequest("POST", strings.TrimPrefix(p.last()["arrivedUrl"].(string), "https://firstline.example"), nil)
			r.Header.Set("User-Agent", browser)
			w := httptest.NewRecorder()
			f.s.AckHandler().ServeHTTP(w, r)
			if d, err := f.db.Device(f.ctx, ch.ID); w.Code != 204 || err != nil || d.ArrivedAt == nil {
				t.Fatal(w.Code, d, err)
			}
			f.request(true)
			if next := f.tick(); !next.Equal(f.clk.Now().Add(wait)) {
				t.Error(browser, "has", next.Sub(f.clk.Now()))
			}
			f.ack(f.latest(), f.u)
		}
	})
}

// With nobody else to page, coming early would only use up the rounds.
func TestSilentPhoneOfTheLastPerson(t *testing.T) {
	each(t, func(f *fixture) {
		t, grace := f.t, f.user("Grace", domain.RoleAdmin) // who has no channel
		p := f.reporting(f.u)
		f.steps(2, f.u, grace)
		start := f.clk.Now()
		f.request(false)
		if next := f.tick(); !next.Equal(start.Add(5 * time.Minute)) {
			t.Fatal(next.Sub(start))
		}
		f.clk.Advance(4 * time.Minute)
		f.tick()
		if p.count() != 2 { // the test, and the page
			t.Fatal("the page repeats early", p.count())
		}
	})
}

// Whatever is still being tried can be on the same phone, and moving on would stop it.
func TestSilentPhoneWhileAnotherChannelTries(t *testing.T) {
	now := storetest.Start
	sent, by := now.Add(-2*time.Minute), now.Add(-time.Minute)
	r := roster{users: map[string]domain.User{"a": {ID: "a"}, "b": {ID: "b"}}, channels: map[string][]domain.Channel{"b": {{ID: "3"}}}}
	policy := domain.EscalationPolicy{Repeat: 2, Steps: []domain.EscalationStep{
		{Targets: []domain.PageTarget{{Kind: "user", ID: "a"}}, WaitMinutes: 5}, {Targets: []domain.PageTarget{{Kind: "user", ID: "b"}}, WaitMinutes: 5},
	}}
	silent := domain.PageDelivery{Status: domain.DeliverySent, SentAt: &sent, ArriveBy: &by}
	for status, step := range map[domain.DeliveryStatus]int{domain.DeliveryPending: 0, domain.DeliverySending: 0, domain.DeliveryFailed: 1, domain.DeliverySent: 1} {
		p, _ := escalate(domain.Page{Status: domain.PageActive, RoundsLeft: 2, Deliveries: []domain.PageDelivery{silent, {Status: status, Attempts: 1}}}, policy, r, now)
		if p.Step != step {
			t.Error("beside one that's", status, "the page is at step", p.Step)
		}
	}
}

// A phone that only got the page at the third try has its minute, and the next person isn't kept waiting for it.
func TestSilentPhoneThatGotThePageLate(t *testing.T) {
	now := storetest.Start
	first, late := now.Add(-time.Minute), now.Add(-30*time.Second)
	by := late.Add(arrival)
	r := roster{users: map[string]domain.User{"a": {ID: "a"}, "b": {ID: "b"}}, channels: map[string][]domain.Channel{"b": {{ID: "3"}}}}
	policy := domain.EscalationPolicy{Repeat: 1, Steps: []domain.EscalationStep{
		{Targets: []domain.PageTarget{{Kind: "user", ID: "a"}}, WaitMinutes: 1}, {Targets: []domain.PageTarget{{Kind: "user", ID: "b"}}, WaitMinutes: 1},
	}}
	p, _ := escalate(domain.Page{Status: domain.PageActive, RoundsLeft: 1, Deliveries: []domain.PageDelivery{
		{Status: domain.DeliverySent, SentAt: &first}, {Status: domain.DeliverySent, SentAt: &late, ArriveBy: &by},
	}}, policy, r, now)
	if p.Step != 1 {
		t.Error("the step takes longer than its wait")
	}
}

// history plays a page to its end and returns when each delivery left. Phones say that they got it
// after some of the time in arrives, or never.
func history(policy domain.EscalationPolicy, r roster, reports func(domain.PageDelivery) (known bool, arrives time.Duration)) (sent []time.Time) {
	now := storetest.Start
	p := domain.Page{Status: domain.PageActive, Urgency: domain.UrgencyUrgent, RoundsLeft: policy.Repeat}
	for range 100_000 {
		for n, d := range p.Deliveries {
			if d.ArriveBy == nil || d.ArrivedAt != nil {
				continue
			}
			if _, after := reports(d); after > 0 && !now.Before(d.SentAt.Add(after)) {
				at := now
				p.Deliveries[n].ArrivedAt = &at
				if current(p, d) {
					p.NextAt = nil
				}
			}
		}
		next, queue := escalate(p, policy, r, now)
		if !next.Status.Live() {
			return sent
		}
		for _, d := range queue {
			at := now
			d.Status, d.SentAt = domain.DeliverySent, &at
			if known, _ := reports(d); known {
				by := now.Add(arrival)
				d.ArriveBy = &by
			}
			next.Deliveries = append(next.Deliveries, d)
			sent = append(sent, now)
		}
		p = next
		now = now.Add(5 * time.Second)
	}
	panic("the page never ends")
}

// The rule in docs/apps.md: a report can only make Firstline louder, never slower.
func TestReportsNeverSlowAPageDown(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // the same cases every time
	for range 300 {
		r := roster{users: map[string]domain.User{}, channels: map[string][]domain.Channel{}}
		policy := domain.EscalationPolicy{Repeat: 1 + random.IntN(3)}
		reports := map[string]struct {
			known   bool
			arrives time.Duration
		}{}
		for step := range 1 + random.IntN(4) {
			user := string(rune('a' + step))
			r.users[user] = domain.User{ID: user}
			for n := range random.IntN(3) {
				channel := user + string(rune('0'+n))
				r.channels[user] = append(r.channels[user], domain.Channel{ID: channel})
				reports[channel] = struct {
					known   bool
					arrives time.Duration
				}{random.IntN(3) > 0, time.Duration(random.IntN(100)-20) * time.Second}
			}
			policy.Steps = append(policy.Steps, domain.EscalationStep{WaitMinutes: 1 + random.IntN(5), Targets: []domain.PageTarget{{Kind: "user", ID: user}}})
		}
		if len(reports) == 0 {
			continue
		}
		today := history(policy, r, func(domain.PageDelivery) (bool, time.Duration) { return false, 0 })
		with := history(policy, r, func(d domain.PageDelivery) (bool, time.Duration) {
			v := reports[*d.ChannelID]
			return v.known, v.arrives
		})
		if len(today) != len(with) {
			t.Fatalf("%d messages instead of %d: %+v %+v", len(with), len(today), policy, reports)
		}
		for n := range today {
			if with[n].After(today[n]) {
				t.Fatalf("message %d leaves %s later: %+v %+v", n, with[n].Sub(today[n]), policy, reports)
			}
		}
	}
}
