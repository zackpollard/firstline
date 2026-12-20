package paging

import (
	"flag"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Go further after a change to escalation: go test ./internal/paging -run LongNights -nights 100
var nights = flag.Int("nights", 2, "how many random nights to simulate on each database")

// night is a world around one incident. It decides for itself who should have
// heard by now, without asking the code under test.
type night struct {
	*fixture
	rng    *rand.Rand
	users  []domain.User
	policy domain.EscalationPolicy
	rota   domain.Rota

	mu        sync.Mutex           // providers are called from several goroutines
	down      map[string]time.Time // an address, and when it works again
	crash     bool                 // the next accepted message is never recorded
	crashes   int
	accepted  map[string]int // by acknowledgement link
	receipts  map[string]receiptState
	late      time.Duration // how long an acknowledgement on a phone went unseen
	heard     time.Time     // when anyone last heard
	told      time.Time     // the same, or when the need for them began
	reachable time.Time     // since when someone could have been told without a break
	log       []string
	checked   time.Time
	active    string // the page that was active at the last check
	seq       int64
}

type receiptState struct {
	user  string
	acked time.Time
}

func (n *night) say(format string, args ...any) {
	n.log = append(n.log, n.clk.Now().Format("Mon 15:04:05 ")+fmt.Sprintf(format, args...))
}

func (n *night) fail(format string, args ...any) {
	n.t.Helper()
	n.t.Fatalf("%s\n%s\n%+v", fmt.Sprintf(format, args...), strings.Join(n.log[max(0, len(n.log)-40):], "\n"), n.latest())
}

func (n *night) works(address string) bool { return !n.clk.Now().Before(n.down[address]) }

func (n *night) hear(who, token string) {
	n.accepted[token]++
	n.told, n.heard = n.clk.Now(), n.clk.Now()
	n.say("%s hears", who)
}

func newNight(f *fixture, seed uint64) *night {
	n := &night{fixture: f, rng: rand.New(rand.NewPCG(seed, 7)), down: map[string]time.Time{}, accepted: map[string]int{}, receipts: map[string]receiptState{}}
	f.clk.Set(instant(f.t, "2026-12-20T15:00:00Z").Add(time.Duration(n.rng.IntN(7*24)) * time.Hour))
	f.i.ActiveSince = f.clk.Now()
	must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
	f.s.d.Log = slog.New(slog.DiscardHandler)
	f.out.refuse = func(m core.Mail) bool {
		n.mu.Lock()
		defer n.mu.Unlock()
		if !n.works(m.To) {
			return true
		}
		_, token, _ := strings.Cut(m.Text, "/ack/")
		n.hear(m.To, token)
		if n.crash {
			n.crash = false
			n.crashes++
			panic("the leader died before it could record this")
		}
		return false
	}
	n.users = []domain.User{f.u, f.user("Grace", domain.RoleResponder), f.user("Linus", domain.RoleResponder)}
	for at := range n.users {
		u := &n.users[at]
		switch n.rng.IntN(4) {
		case 0:
		case 1:
			u.Hours = []domain.HoursWindow{{Days: []int{0, 1, 2, 3, 4, 5, 6}, Start: "22:00", End: "06:00"}}
		default:
			u.Hours = []domain.HoursWindow{{Days: []int{1, 2, 3, 4, 5}, Start: []string{"07:00", "09:00", "10:30"}[n.rng.IntN(3)], End: "17:30"}, {Days: []int{0, 6}, Start: "11:00", End: "15:00"}}
		}
		u.Timezone = "Europe/London"
		must(f.t, f.db.PutUser(f.ctx, u))
		f.email(*u)
		if n.rng.IntN(2) == 0 {
			f.channel(*u, domain.ChannelPushover, `{"token":"app","user":"`+u.ID+`"}`)
		}
		if n.rng.IntN(3) == 0 {
			f.channel(*u, domain.ChannelEmail, `{"to":"second-`+u.Email+`"}`)
		}
	}
	n.rota = domain.Rota{Name: "Primary", Slug: "primary", Timezone: "Europe/London", ShiftDays: 1, StartsAt: f.clk.Now().AddDate(0, 0, -5).Add(-7 * time.Hour)}
	for _, at := range n.rng.Perm(3) {
		n.rota.Members = append(n.rota.Members, n.users[at].ID)
	}
	must(f.t, f.db.PutRota(f.ctx, &n.rota))
	n.policy = domain.EscalationPolicy{Slug: "main", Name: "Main", IsDefault: true, Repeat: 1 + n.rng.IntN(3)}
	for range 1 + n.rng.IntN(3) {
		target := domain.PageTarget{Kind: "user", ID: n.users[n.rng.IntN(3)].ID}
		if n.rng.IntN(2) == 0 {
			target = domain.PageTarget{Kind: "rota", ID: n.rota.ID}
		}
		n.policy.Steps = append(n.policy.Steps, domain.EscalationStep{WaitMinutes: []int{1, 1, 2, 5, 12}[n.rng.IntN(5)], Targets: []domain.PageTarget{target}})
	}
	must(f.t, f.db.PutEscalationPolicy(f.ctx, &n.policy))
	f.route(n.pushover)
	f.s.patience = time.Minute // the clock only moves between ticks
	n.say("steps %+v repeat %d", n.policy.Steps, n.policy.Repeat)
	return n
}

func (n *night) pushover(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.works("pushover") {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_ = r.ParseForm()
	ref, _, _ := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/1/receipts/"), ".json"), "/")
	switch {
	case r.URL.Path == "/1/messages.json":
		ref = fmt.Sprint("receipt", len(n.accepted))
		n.receipts[ref] = receiptState{user: r.PostForm.Get("user")}
		_, token, _ := strings.Cut(r.PostForm.Get("url"), "/ack/")
		n.hear(r.PostForm.Get("user")+" by Pushover", token)
		fmt.Fprintf(w, `{"status":1,"receipt":%q}`, ref)
	case strings.HasSuffix(r.URL.Path, "/cancel.json"):
		delete(n.receipts, ref)
		fmt.Fprint(w, `{"status":1}`)
	case !n.receipts[ref].acked.IsZero():
		n.late = max(n.late, n.clk.Now().Sub(n.receipts[ref].acked))
		fmt.Fprint(w, `{"status":1,"acknowledged":1}`)
	default:
		fmt.Fprint(w, `{"status":1,"acknowledged":0}`)
	}
}

func (n *night) save() { must(n.t, n.db.UpdateIncident(n.ctx, &n.i)) }

// happen changes the world, and reports whether Firstline would notice by itself.
// It has to find out about a phone or a provider by asking.
func (n *night) happen() bool {
	i, err := n.db.Incident(n.ctx, n.i.ID)
	must(n.t, err)
	n.i = i
	ask := func(kind domain.PageReasonKind, ref string, urgent bool) {
		n.say("asked for a person: %s, urgent %v", kind, urgent)
		_, err := n.s.Page(n.ctx, domain.AgentActor("run"), core.PageRequest{IncidentID: n.i.ID, Kind: kind, RefID: ref, Text: "Please look.", Urgent: urgent})
		must(n.t, err)
	}
	if !n.i.Status.Open() {
		if n.rng.IntN(2) == 0 {
			n.say("reopened")
			n.i.Status, n.i.ActiveSince, n.told = domain.IncidentInvestigating, n.clk.Now(), n.clk.Now()
			n.save()
		}
		return true
	}
	noticed := true
	switch n.rng.IntN(16) {
	case 0, 1:
		ask(domain.ReasonRequested, "", false)
	case 2:
		ask(domain.ReasonRequested, "", true)
	case 3:
		q := domain.Question{IncidentID: n.i.ID, Body: "Can the host restart?"}
		must(n.t, n.db.InsertQuestion(n.ctx, &q))
		ask(domain.ReasonQuestion, q.ID, false)
	case 4:
		n.i.Severity = []domain.Severity{domain.SeverityMinor, domain.SeverityMajor, domain.SeverityCritical}[n.rng.IntN(3)]
		n.say("severity %s", n.i.Severity)
		n.save()
	case 5, 6, 7:
		noticed = false
		for ref, r := range n.receipts {
			if r.acked.IsZero() && n.rng.IntN(2) == 0 {
				r.acked = n.clk.Now()
				if until := n.down["pushover"]; until.After(r.acked) {
					r.acked = until
				}
				n.receipts[ref] = r
				n.say("%s acknowledges %s on the phone", r.user, ref)
			}
		}
	case 8, 9:
		if pages, err := n.db.IncidentPages(n.ctx, n.i.ID); err != nil || len(pages) > 0 {
			must(n.t, err)
			u := n.users[n.rng.IntN(3)]
			if _, err := n.s.Ack(n.ctx, pages[0].ID, u.ID, "console"); err != nil && !obsolete(err) {
				n.t.Fatal(err)
			}
			n.say("%s acknowledges in the console", u.Name)
		}
	case 10:
		must(n.t, n.db.AppendTimeline(n.ctx, &domain.TimelineEntry{IncidentID: n.i.ID, Kind: domain.TimelineNote, Actor: domain.UserActor(n.users[0].ID), Title: "Looking"}))
		n.say("a person writes a note")
	case 11, 12:
		noticed = false
		address := []string{"pushover", n.users[0].Email, n.users[1].Email, n.users[2].Email, "second-" + n.users[0].Email}[n.rng.IntN(5)]
		n.down[address] = n.clk.Now().Add(time.Duration(n.rng.IntN(40*60)) * time.Second)
		n.say("%s is down until %s", address, n.down[address].Format("15:04:05"))
	case 13:
		n.crash, noticed = true, false
	case 14:
		if n.i.Status = domain.IncidentMonitoring; n.rng.IntN(2) == 0 {
			n.i.Status = domain.IncidentInvestigating
		}
		n.say("%s", n.i.Status)
		n.save()
	case 15:
		if n.rng.IntN(3) == 0 {
			n.say("resolved")
			n.i.Status = domain.IncidentResolved
			n.save()
		}
	}
	if n.rng.IntN(4) == 0 {
		n.say("a new leader")
		client := n.s.admin
		n.restart()
		n.s.admin, n.s.public, n.s.patience = client, client, time.Minute
		noticed = true
	}
	return noticed
}

// targets is everyone the page could go to now.
func (n *night) targets(p domain.Page) []domain.User {
	out := n.after(-1)
	if p.LeadUserID != nil {
		out = append(out, n.person(*p.LeadUserID))
	}
	return out
}

// after is everyone in the steps that follow one.
func (n *night) after(step int) []domain.User {
	var ids []string
	for _, step := range n.policy.Steps[step+1:] {
		for _, t := range step.Targets {
			if t.Kind == "rota" {
				ids = append(ids, onRota(n.rota, nil, n.clk.Now()))
			} else {
				ids = append(ids, t.ID)
			}
		}
	}
	var out []domain.User
	for _, u := range n.users {
		for _, id := range ids {
			if id == u.ID {
				out = append(out, u)
				break
			}
		}
	}
	return out
}

func (n *night) check() {
	t, now := n.t, n.clk.Now()
	seq, err := n.db.LastEventSeq(n.ctx)
	must(t, err)
	if seq == n.seq && now.Sub(n.checked) < time.Minute {
		return // only polls since the last look
	}
	n.seq, n.checked = seq, now
	i, err := n.db.Incident(n.ctx, n.i.ID)
	must(t, err)
	pages, err := n.db.IncidentPages(n.ctx, i.ID)
	must(t, err)
	repeats := 0
	for at, p := range pages {
		if p.Status.Live() && (at > 0 || !i.Status.Open()) {
			n.fail("page %s is live behind a newer one or a resolved incident", p.ID)
		}
		for _, d := range p.Deliveries {
			if d.ProviderRef != "" && (at > 0 || !p.Status.Live() && p.Status != domain.PageExhausted) && now.Sub(*d.SentAt) < time.Hour {
				repeats++
			}
		}
	}
	if n.late > 10*time.Second {
		n.fail("an acknowledgement on a phone went unseen for %s", n.late)
	}
	for token, times := range n.accepted {
		if times > 1 {
			if n.crashes -= times - 1; n.crashes < 0 {
				n.fail("someone was told %d times for one step", times)
			}
			n.accepted[token] = 1
		}
	}
	if repeats > 0 && n.works("pushover") {
		n.fail("a phone keeps repeating a page that's over")
	}
	if !i.Status.Open() {
		return
	}
	critical, asked := false, map[string]int{}
	for at, p := range pages {
		if p.CreatedAt.Before(i.ActiveSince) {
			continue
		}
		if at > 0 && p.Status == domain.PageExhausted && p.Urgency == domain.UrgencyUrgent && pages[at-1].Urgency != domain.UrgencyUrgent {
			n.fail("nobody answered urgent page %s, and the next one isn't urgent", p.ID)
		}
		for _, r := range p.Reasons {
			critical = critical || r.Kind == domain.ReasonSeverity && r.Severity == domain.SeverityCritical
		}
		if p.Status != domain.PageAcked {
			continue
		}
		quiet := *p.AckedAt
		if last, err := n.db.LastPagingActivity(n.ctx, i.ID); err != nil || last.After(quiet) {
			must(t, err)
			quiet = last
		}
		if p.Urgency == domain.UrgencyUrgent && p.RemindedAt == nil && i.Status != domain.IncidentMonitoring && now.Sub(quiet) >= 30*time.Minute {
			n.fail("the acknowledgement of urgent page %s lapsed and nobody was reminded", p.ID)
		}
		for _, r := range p.Reasons {
			if r.Kind == domain.ReasonQuestion && now.Sub(quiet) >= 30*time.Minute {
				asked[r.RefID]++
			}
		}
	}
	if i.Severity == domain.SeverityCritical && !critical {
		n.fail("critical, and no page says so")
	}
	if len(pages) == 0 || pages[0].CreatedAt.Before(i.ActiveSince) {
		return
	}
	for id, times := range asked {
		if times == 1 && !strings.Contains(fmt.Sprint(pages[0].Reasons), id) && !strings.Contains(fmt.Sprint(pages), "RemindedAt:0x") {
			n.fail("question %s was acknowledged, left open and never raised again", id)
		}
	}
	p := pages[0]
	if p.Status.Live() && i.Severity == domain.SeverityCritical && p.Urgency != domain.UrgencyUrgent {
		n.fail("critical but not urgent")
	}
	someone, working := false, false
	for _, u := range n.targets(p) {
		if p.Urgency == domain.UrgencyUrgent || onDuty(u, now) {
			someone = true
			working = working || n.works(u.Email)
		}
	}
	if !working || !p.Status.Live() {
		n.reachable = now
	}
	if p.Status != domain.PageActive {
		n.active = ""
	} else if n.active != p.ID {
		n.active, n.told = p.ID, now
	}
	wait := 0
	for _, s := range n.policy.Steps {
		wait = max(wait, s.WaitMinutes)
	}
	switch p.Status {
	case domain.PageHeld:
		if !p.NextAt.After(now) {
			n.fail("held past its time")
		}
		if someone || p.Urgency == domain.UrgencyUrgent {
			n.fail("held while someone is in hours")
		}
		if len(n.notes("Nobody is in hours")) == 0 {
			n.fail("held without saying so")
		}
	case domain.PageExhausted:
		if now.Sub(*p.EndedAt) >= 30*time.Minute || len(n.notes("Nobody answered")) == 0 {
			n.fail("exhausted and forgotten")
		}
		if quiet := p.EndedAt.Sub(n.heard); quiet > time.Duration(wait+4)*time.Minute && p.EndedAt.Equal(now) {
			n.fail("gave up %s after anyone last heard", quiet)
		}
	case domain.PageActive:
		first, retrying := time.Time{}, false
		for _, d := range p.Deliveries {
			if d.Round == p.Round && d.Step == p.Step {
				if d.SentAt != nil {
					first = earlier(first, *d.SentAt)
				}
				retrying = retrying || d.Status == domain.DeliveryPending || d.Status == domain.DeliverySending
				if u := n.person(d.UserID); p.Urgency == domain.UrgencyNormal && !onDuty(u, d.CreatedAt) {
					n.fail("%s was paged out of hours", u.Name)
				}
			}
		}
		// The longest wait, a round that failed, its retries, and a claim a dead leader left.
		since := n.told
		if n.reachable.After(since) {
			since = n.reachable
		}
		if quiet := now.Sub(since); quiet > time.Duration(wait+2+2)*time.Minute+time.Duration(1+len(n.policy.Steps))*35*time.Second {
			n.fail("someone could be told, and nobody was for %s", quiet)
		}
		// Retries may overrun the wait only while nobody else is left to tell.
		last := retrying && p.RoundsLeft == 1 && !slices.ContainsFunc(n.after(p.Step), func(u domain.User) bool {
			return p.Urgency == domain.UrgencyUrgent || onDuty(u, now)
		})
		if due := first.Add(time.Duration(n.policy.Steps[max(p.Step, 0)].WaitMinutes) * time.Minute); !first.IsZero() && !last && !now.Before(due) {
			n.fail("step %d should have ended at %s", p.Step, due.Format("15:04:05"))
		}
	}
}

func (n *night) person(id string) domain.User {
	for _, u := range n.users {
		if u.ID == id {
			return u
		}
	}
	n.fail("paged a stranger")
	return domain.User{}
}

func TestLongNights(t *testing.T) {
	for seed := range uint64(*nights) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			each(t, func(f *fixture) {
				n := newNight(f, seed)
				end := f.clk.Now().Add(10 * time.Hour)
				event := f.clk.Now()
				var next time.Time
				stuck := 0
				for f.clk.Now().Before(end) {
					if !f.clk.Now().Before(event) {
						noticed := n.happen()
						event = event.Add(time.Duration(1+n.rng.IntN(1+n.rng.IntN(60*60))) * time.Second)
						if !noticed && next.After(f.clk.Now()) {
							f.clk.Set(earlier(next, event))
							continue
						}
					}
					var err error
					next, err = n.s.Tick(f.ctx)
					if err != nil && !strings.Contains(err.Error(), "the leader died") {
						n.fail("%v", err)
					}
					if err == nil {
						n.check()
					}
					if stuck++; next.IsZero() || next.After(f.clk.Now()) {
						stuck = 0
						f.clk.Set(earlier(event, next))
					} else if stuck > 5 {
						n.fail("the loop spins without waiting, next %s", next)
					}
				}
			})
		})
	}
}
