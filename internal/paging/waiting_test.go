package paging

import (
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

const wait = 2 * time.Minute

// calm sets up Ada, whom only requests page, others after her and a check that fails.
func (f *fixture) calm(others ...domain.User) domain.Check {
	f.t.Helper()
	must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "never", RemindMinutes: 30}, false))
	f.email(f.u)
	f.policy(1, append([]domain.User{f.u}, others...)...)
	return f.failingCheck()
}

func (f *fixture) failingCheck() domain.Check {
	f.t.Helper()
	source := domain.Source{Kind: "kuma", Name: "Monitoring", Enabled: true}
	must(f.t, f.db.CreateSource(f.ctx, &source, "hash"))
	c := domain.Check{SourceID: source.ID, ExternalKey: "photos", Name: "Photos", State: domain.CheckFiring}
	must(f.t, f.db.CreateCheck(f.ctx, &c))
	must(f.t, f.db.LinkCheck(f.ctx, c.ID, f.i.ID))
	must(f.t, f.db.JoinIncidentCheck(f.ctx, f.i.ID, c.ID))
	return c
}

func (f *fixture) works(u *domain.User, start, end string) {
	f.t.Helper()
	u.Hours = []domain.HoursWindow{{Days: []int{1, 2, 3, 4, 5}, Start: start, End: end}}
	must(f.t, f.db.PutUser(f.ctx, u))
}

func (f *fixture) turns(c domain.Check, state domain.CheckState) {
	f.t.Helper()
	c.State, c.StateSince = state, f.clk.Now()
	must(f.t, f.db.ObserveCheck(f.ctx, &c))
}

// settling asks something in the middle of a fix that gets a while to work.
func (f *fixture) settling(urgent bool) domain.Question { return f.settlingFor(wait, urgent) }

func (f *fixture) settlingFor(d time.Duration, urgent bool) domain.Question {
	f.t.Helper()
	q := domain.Question{IncidentID: f.i.ID, Body: "Was this a test?"}
	must(f.t, f.db.InsertQuestion(f.ctx, &q))
	p, err := f.s.Page(f.ctx, domain.System, core.PageRequest{IncidentID: f.i.ID, Kind: domain.ReasonQuestion, RefID: q.ID, Text: q.Body, Urgent: urgent, NotBefore: f.clk.Now().Add(d)})
	must(f.t, err)
	if waits := f.question(q).PageAt != nil; waits != (p == nil) {
		f.t.Fatalf("waits: %v, page: %+v", waits, p)
	}
	return q
}

func (f *fixture) question(q domain.Question) domain.Question {
	f.t.Helper()
	q, err := f.db.Question(f.ctx, q.ID)
	must(f.t, err)
	return q
}

func (f *fixture) quiet(q domain.Question, want bool) {
	f.t.Helper()
	if got := f.question(q); got.Quiet != want || got.Status != domain.QuestionOpen || got.PageAt != nil && want {
		f.t.Fatalf("%+v", got)
	}
}

// after lets time pass, and says how many messages there should have been by then.
func (f *fixture) after(d time.Duration, want int, when string) {
	f.t.Helper()
	f.clk.Advance(d)
	next := f.tick()
	if !next.IsZero() && !next.After(f.clk.Now()) {
		f.t.Fatalf("%s: it wants to look again at %v, and it's %v", when, next, f.clk.Now())
	}
	f.s.Wait()
	if n := f.out.count(); n != want {
		f.t.Fatalf("%s: %d messages, want %d", when, n, want)
	}
}

func TestAQuestionWaitsToSeeWhetherAFixWorked(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		check := f.calm()

		// It works.
		q := f.settling(false)
		if next := f.tick(); !next.Equal(f.clk.Now().Add(wait)) {
			t.Fatal("it looks again at", next)
		}
		f.turns(check, domain.CheckOK)
		f.after(wait-time.Second, 0, "just before the look")
		f.quiet(q, false) // it can still fail again
		f.after(time.Second, 0, "everything recovered")
		f.quiet(q, true)
		if pages, err := f.db.IncidentPages(f.ctx, f.i.ID); err != nil || len(pages) != 0 {
			t.Fatal(pages, err)
		}

		// It doesn't, or not for long. What recovers later doesn't take back what somebody was told.
		q = f.settling(false)
		f.after(wait/2, 0, "still fine")
		f.turns(check, domain.CheckFiring)
		f.after(wait/2, 1, "down again")
		if p := f.latest(); len(p.Reasons) != 1 || p.Reasons[0].RefID != q.ID || p.Reasons[0].Text != q.Body || len(f.notes("Someone is needed")) != 1 {
			t.Fatalf("%+v", p)
		}
		f.turns(check, domain.CheckOK)
		f.restart()
		f.after(30*time.Second, 1, "back after somebody was told")
		f.quiet(q, false)
		if p := f.latest(); p.Status != domain.PageActive || f.question(q).PageAt != nil {
			t.Fatal(p.Status)
		}
	})
}

func TestWhatCannotWaitForAFix(t *testing.T) {
	always := func(f *fixture, severity domain.Severity) {
		must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: string(severity)}, false))
	}
	worse := func(f *fixture) {
		f.i.Severity = domain.SeverityCritical
		must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
	}
	for name, ask := range map[string]func(*fixture){
		"an urgent question": func(f *fixture) { f.settling(true) },
		"an incident that always pages": func(f *fixture) {
			always(f, domain.SeverityMinor)
			if q := f.question(f.settling(false)); q.PageAt != nil {
				f.t.Fatal("it waits until", q.PageAt)
			}
		},
		"one that begins to": func(f *fixture) { always(f, domain.SeverityCritical); f.settling(false); f.tick(); worse(f) },
		"one that gets worse": func(f *fixture) {
			must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "critical", AlwaysSeverity: "never"}, false))
			f.settling(false)
			f.tick()
			worse(f)
		},
		"a request before it": func(f *fixture) { f.request(false); f.settling(false) },
		"a request after it":  func(f *fixture) { f.settling(false); f.tick(); f.request(false) },
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.calm()
				ask(f)
				f.after(0, 1, "at once")
				p := f.latest()
				var asked int
				for _, r := range p.Reasons {
					if r.Kind == domain.ReasonQuestion {
						asked++
					}
				}
				if asked != 1 {
					f.t.Fatalf("%+v", p.Reasons)
				}
				f.ack(p, f.u)
				f.after(wait, 1, "two minutes later")
			})
		})
	}
}

// Whoever can hear about it now has to be there at the end of the wait too, and a while after that.
func TestAQuestionDoesNotOutwaitWhoCanHearIt(t *testing.T) {
	at := func(s string) func(*fixture) {
		return func(f *fixture) { f.clk.Set(instant(f.t, s)); f.works(&f.u, "09:00", "17:00"); f.calm() }
	}
	// slow gives everybody nine minutes to answer.
	slow := func(f *fixture, rounds int, users ...domain.User) {
		p := domain.EscalationPolicy{Slug: "slow", IsDefault: true, Repeat: rounds}
		for _, u := range users {
			p.Steps = append(p.Steps, domain.EscalationStep{WaitMinutes: 9, Targets: []domain.PageTarget{{Kind: "user", ID: u.ID}}})
		}
		must(f.t, f.db.PutEscalationPolicy(f.ctx, &p))
	}
	for name, c := range map[string]struct {
		setup func(*fixture)
		waits bool
	}{
		"the weekend is near":  {at("2026-12-25T16:59:00Z"), false},
		"the look may be late": {at("2026-12-22T16:49:00Z"), false},
		"there's time":         {at("2026-12-22T16:46:00Z"), true},
		"the next person's turn is near the end": {func(f *fixture) {
			at("2026-12-22T16:40:00Z")(f)
			grace := f.user("Grace", domain.RoleResponder)
			f.works(&grace, "09:00", "17:00")
			slow(f, 1, f.u, grace)
		}, false},
		"the next round is":        {func(f *fixture) { at("2026-12-22T16:38:00Z")(f); slow(f, 2, f.u) }, false},
		"there's time for a round": {func(f *fixture) { at("2026-12-22T16:38:00Z")(f); slow(f, 1, f.u) }, true},
		"no end in sight": {func(f *fixture) {
			f.calm()
			must(f.t, f.db.PutEscalationPolicy(f.ctx, &domain.EscalationPolicy{Slug: "slow", IsDefault: true, Repeat: 10, Steps: []domain.EscalationStep{{WaitMinutes: math.MaxInt64 / int(time.Minute), Targets: []domain.PageTarget{{Kind: "user", ID: f.u.ID}}}}}))
		}, true},
		"but not for whoever took it as well": {func(f *fixture) {
			at("2026-12-22T16:38:00Z")(f)
			slow(f, 1, f.u)
			f.request(false)
			f.ack(f.latest(), f.user("Grace", domain.RoleAdmin))
		}, false},
		"somebody else stays, without a channel for it": {func(f *fixture) {
			f.clk.Set(instant(f.t, "2026-12-22T16:59:00Z"))
			f.works(&f.u, "09:00", "17:00")
			grace := f.user("Grace", domain.RoleResponder)
			_, err := f.s.Channels().Create(f.ctx, domain.UserActor(grace.ID), domain.Channel{UserID: grace.ID, Kind: "email", Name: "Loud", Enabled: true, UrgentOnly: true}, []byte(`{"to":"grace@example.org"}`))
			must(f.t, err)
			f.calm(grace)
		}, false},
		"somebody without a channel takes over": {func(f *fixture) {
			f.clk.Set(instant(f.t, "2026-12-22T16:59:00Z"))
			f.calm()
			rota := domain.Rota{Name: "Primary", Slug: "primary", Timezone: "UTC", Members: []string{f.user("Grace", domain.RoleResponder).ID}, StartsAt: instant(f.t, "2026-12-20T08:00:00Z"), ShiftDays: 1}
			must(f.t, f.db.PutRota(f.ctx, &rota))
			must(f.t, f.db.InsertRotaOverride(f.ctx, &domain.RotaOverride{RotaID: rota.ID, UserID: f.u.ID, StartsAt: instant(f.t, "2026-12-22T09:00:00Z"), EndsAt: instant(f.t, "2026-12-22T17:00:00Z")}))
			must(f.t, f.db.PutEscalationPolicy(f.ctx, &domain.EscalationPolicy{IsDefault: true, Repeat: 1, Steps: []domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "rota", ID: rota.ID}}, WaitMinutes: 1}}}))
		}, false},
		"a short break": {func(f *fixture) {
			f.clk.Set(instant(f.t, "2026-12-22T11:59:00Z"))
			f.u.Hours = []domain.HoursWindow{{Days: []int{2}, Start: "09:00", End: "12:00"}, {Days: []int{2}, Start: "12:10", End: "17:00"}}
			must(f.t, f.db.PutUser(f.ctx, &f.u))
			f.calm()
		}, false},
		"an upgrade is going on": {func(f *fixture) {
			f.calm()
			must(f.t, f.db.TouchReplica(f.ctx, "a", "1"))
			must(f.t, f.db.TouchReplica(f.ctx, "b", "2"))
		}, false},
		"the upgrade is over": {func(f *fixture) {
			f.calm()
			must(f.t, f.db.TouchReplica(f.ctx, "gone", "0"))
			f.clk.Advance(31 * time.Second)
			must(f.t, f.db.TouchReplica(f.ctx, "a", "1"))
			must(f.t, f.db.TouchReplica(f.ctx, "b", "2"))
			must(f.t, f.db.TouchReplica(f.ctx, "a", "2"))
		}, true},
		"whoever took it goes home": {func(f *fixture) {
			f.clk.Set(instant(f.t, "2026-12-22T16:59:00Z"))
			f.calm()
			grace := f.user("Grace", domain.RoleAdmin)
			f.works(&grace, "09:00", "17:00")
			f.request(false)
			f.ack(f.latest(), grace)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				c.setup(f)
				q := f.settling(false)
				if waits := f.question(q).PageAt != nil; waits != c.waits {
					f.t.Fatal("waits:", waits)
				}
				if !c.waits {
					return
				}
				f.after(0, 0, "it waits")
				f.restart()
				f.after(wait+lateness-time.Second, 1, "after a long restart")
			})
		})
	}
}

// Outside working hours it waits in the same way, and what's still open then is for the morning.
func TestAQuestionAtNight(t *testing.T) {
	for name, back := range map[string]bool{"it works": true, "it doesn't": false} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.clk.Set(instant(f.t, "2026-12-22T02:00:00Z"))
				f.works(&f.u, "09:00", "17:00")
				check := f.calm()
				q := f.settling(false)
				if back {
					f.turns(check, domain.CheckOK)
				}
				f.after(wait, 0, "at night")
				f.quiet(q, back)
				f.turns(check, domain.CheckOK) // too late to take it back
				f.after(time.Minute, 0, "later that night")
				f.turns(check, domain.CheckFiring)
				want := 1
				if back {
					want = 0
				}
				f.clk.Set(instant(f.t, "2026-12-22T09:00:00Z"))
				f.after(0, want, "in the morning")
			})
		})
	}
	each(t, func(f *fixture) {
		f.clk.Set(instant(f.t, "2026-12-22T08:59:00Z"))
		f.works(&f.u, "09:00", "17:00")
		f.calm()
		f.settling(false)
		f.after(0, 0, "just before work")
		f.after(time.Minute, 1, "work begins")
	})
}

// Whoever hears about a question that didn't wait hears about one that did, at most two minutes later.
// The hours, rotas and policies are random.
func TestNobodyMissesAQuestionThatWaited(t *testing.T) {
	var mu sync.Mutex // both databases at once
	waited := 0
	for seed := range uint64(*nights * 6) {
		heard := map[string]time.Time{} // without the wait
		for _, d := range []time.Duration{0, wait} {
			t.Run(fmt.Sprint(seed, " ", d), func(t *testing.T) {
				each(t, func(f *fixture) {
					n := newNight(f, seed)
					must(f.t, f.db.PutSetting(f.ctx, "paging", domain.PagingSettings{OnOpenSeverity: "never", AlwaysSeverity: "never"}, false))
					f.failingCheck()
					rounds := lasts(n.policy, nil)
					if seed%4 > 0 { // somebody's turn comes just before the end
						at := f.clk.Now().Truncate(24 * time.Hour).Add(17*time.Hour + 30*time.Minute - time.Duration(n.rng.Int64N(int64(wait))))
						for turn := range n.rng.IntN(len(n.policy.Steps) * n.policy.Repeat) {
							at = at.Add(-time.Duration(n.policy.Steps[turn%len(n.policy.Steps)].WaitMinutes) * time.Minute)
						}
						f.clk.Set(at)
					}
					start, first := f.clk.Now(), map[string]time.Time{}
					f.i.ActiveSince = start
					must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
					f.out.refuse = func(m core.Mail) bool {
						n.mu.Lock()
						defer n.mu.Unlock()
						if first[m.To].IsZero() {
							first[m.To] = f.clk.Now()
						}
						return false
					}
					waits := f.question(f.settlingFor(d, false)).PageAt != nil
					for until := start.Add(rounds + d); !f.clk.Now().After(until); {
						next := f.tick()
						f.s.Wait()
						step := time.Minute
						if !next.IsZero() {
							step = min(step, max(next.Sub(f.clk.Now()), time.Second))
						}
						f.clk.Advance(step)
					}
					mu.Lock()
					defer mu.Unlock()
					if waits {
						waited++
					}
					for _, u := range n.users {
						for _, who := range []string{u.Email, "second-" + u.Email} {
							at, now := heard[fmt.Sprint(f.db.Replicated(), who)], first[who]
							if d == 0 {
								heard[fmt.Sprint(f.db.Replicated(), who)] = now
							} else if !at.IsZero() && (now.IsZero() || now.Sub(at) > wait) {
								f.t.Errorf("asked %v: %s hears at %v, and without the wait at %v. %+v, %d rounds", start, who, now, at, n.policy.Steps, n.policy.Repeat)
							}
						}
					}
				})
			})
		}
	}
	if waited == 0 {
		t.Error("none of them waited")
	}
	t.Log(waited, "waited")
}

func TestEveryQuestionGetsItsOwnWait(t *testing.T) {
	each(t, func(f *fixture) {
		check := f.calm()
		first := f.settling(false)
		f.after(wait-5*time.Second, 0, "the first waits")
		second := f.settling(false)
		f.turns(check, domain.CheckOK)
		f.after(5*time.Second, 0, "it worked")
		f.quiet(first, true)
		f.quiet(second, false)
		f.turns(check, domain.CheckFiring)
		f.after(wait-6*time.Second, 0, "down again")
		f.after(time.Second, 1, "the second's time has come")
		f.quiet(first, true)
		f.ack(f.latest(), f.u)

		// One that's answered doesn't hurry the next.
		first = f.settling(false)
		f.after(wait-20*time.Second, 1, "the first waits")
		f.settling(false)
		must(f.t, f.db.AnswerQuestion(f.ctx, first.ID, "Yes", f.u.ID))
		f.after(20*time.Second, 1, "the first is answered")
		f.after(wait-20*time.Second, 2, "the second isn't")
		if p := f.latest(); len(p.Reasons) != 1 {
			f.t.Fatalf("%+v", p.Reasons)
		}
		f.ack(f.latest(), f.u)

		// Whoever hears about one hears about all of them.
		f.settling(false)
		f.after(wait-time.Second, 2, "two of them")
		f.settling(false)
		f.after(time.Second, 3, "together")
		f.ack(f.latest(), f.u)
		f.after(wait, 3, "and only once")
	})
}

// A question joins the page that nobody has answered, and is part of the next one after that.
func TestAQuestionBesideAnotherPage(t *testing.T) {
	each(t, func(f *fixture) {
		f.calm()
		f.settling(false)
		f.after(wait, 1, "the first page")
		f.after(time.Minute, 1, "nobody answers")
		if p := f.latest(); p.Status != domain.PageExhausted {
			f.t.Fatal(p.Status)
		}
		f.settling(false)
		f.after(0, 2, "what takes over goes out at once")
		f.ack(f.latest(), f.u)
		f.after(29*time.Minute, 2, "in hand")
		f.settling(false)
		f.after(time.Minute-time.Second, 2, "the new one waits")
		f.after(time.Second, 3, "the reminder takes it along")
		if p := f.latest(); len(p.Reasons) != 3 {
			f.t.Fatalf("%+v", p.Reasons)
		}
		f.ack(f.latest(), f.u)
		f.after(wait, 3, "and nothing after that")
	})
}

func TestAnIncidentEndsWhileAQuestionWaits(t *testing.T) {
	for name, reopened := range map[string]bool{"resolved": false, "reopened": true} {
		t.Run(name, func(t *testing.T) {
			for state, now := range map[string]domain.CheckState{"back": domain.CheckOK, "down": domain.CheckFiring} {
				t.Run(state, func(t *testing.T) {
					each(t, func(f *fixture) {
						check := f.calm()
						q := f.settling(false)
						f.after(time.Minute, 0, "it waits")
						at := f.clk.Now()
						if reopened {
							f.i.ActiveSince = at
						} else {
							f.i.Status, f.i.ResolvedAt = domain.IncidentResolved, &at
						}
						must(f.t, f.db.UpdateIncident(f.ctx, &f.i))
						f.turns(check, now)
						f.after(wait, 0, "it's over")
						f.failing(false)
						f.quiet(q, false) // so that it's withdrawn
					})
				})
			}
		})
	}
}

func TestTheWatchdogHearsOfAQuestionThatNobodyLooksAt(t *testing.T) {
	each(t, func(f *fixture) {
		f.calm()
		f.settling(false)
		f.after(wait-time.Second, 0, "it waits")
		f.failing(false)
		f.clk.Advance(time.Second)
		f.failing(true)
		f.after(0, 1, "it's out")
		f.failing(false)
	})
}

// Several replicas look at the same moment, while somebody asks for help too.
func TestReplicasLookTogether(t *testing.T) {
	for name, back := range map[string]bool{"it works": true, "it doesn't": false} {
		t.Run(name, func(t *testing.T) {
			each(t, func(f *fixture) {
				check := f.calm()
				for n := range 5 {
					q := f.settling(false)
					f.after(0, n, "it waits")
					if back {
						f.turns(check, domain.CheckOK)
					}
					f.clk.Advance(wait)
					other := New(f.s.d)
					var wg sync.WaitGroup
					for _, s := range []*Service{f.s, other, f.s, other} {
						wg.Go(func() { _, _ = s.Tick(f.ctx) })
					}
					wg.Go(func() {
						if _, err := f.s.Page(f.ctx, domain.System, core.PageRequest{Kind: domain.ReasonRequested, IncidentID: f.i.ID, Text: "Help."}); err != nil {
							f.t.Error(err)
						}
					})
					wg.Wait()
					other.Wait()
					f.after(0, n+1, "one message")
					if p := f.latest(); f.question(q).PageAt != nil || p.Status != domain.PageActive || !back && len(p.Reasons) != 2 {
						f.t.Fatalf("%+v", p)
					}
					f.ack(f.latest(), f.u)
					f.turns(check, domain.CheckFiring)
					f.clk.Advance(3 * time.Minute)
				}
			})
		})
	}
}
