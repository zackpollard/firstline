package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/correlate"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/status"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// watch is a whole Firstline that opens and resolves incidents, with one site.
type watch struct {
	*testing.T
	*site
	db      *store.Store
	clk     *clock.Fake
	s       *Service
	remote  *Remote
	engine  *correlate.Engine
	windows *incident.Maintenance
	touched time.Time
	step    time.Duration
}

func newWatch(t *testing.T, db *store.Store, clk *clock.Fake) *watch {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	settings, events := vault.New(db, nil, nil), bus.New(db, log)
	projector := status.New(status.Deps{Store: db, Publisher: events, Settings: settings, Clock: clk, Log: log})
	deps := incident.Deps{Store: db, Publisher: events, Projector: projector, Settings: settings, Clock: clk, Log: log}
	w := &watch{T: t, db: db, clk: clk, windows: incident.NewMaintenance(deps), step: 10 * time.Second}
	w.engine = correlate.New(correlate.Deps{Store: db, Incidents: incident.New(deps), Settings: settings, Publisher: events, Projector: projector, Clock: clk, Log: log})
	w.restart()
	w.site = newSite(t, db, "attic")
	w.s.Runners = w.site
	w.connect()
	return w
}

// restart has another replica lead, or the same one after a restart.
func (w *watch) restart() {
	w.Helper()
	w.s = service(w.T, w.db, w.clk)
	if w.site != nil {
		w.s.Runners = w.site
	}
	w.remote = NewRemote(w.s)
}

func (w *watch) connect() {
	w.Helper()
	w.site.connect()
	w.touched = w.clk.Now()
}

// look is a moment in which every loop does its work.
func (w *watch) look() {
	w.Helper()
	if w.here.Load() && w.clk.Now().Sub(w.touched) >= 15*time.Second {
		w.touch()
		w.touched = w.clk.Now()
	}
	w.remote.round(w.T)
	tick(w.T, w.s)
	waitForWorkers(w.T, w.s)
	_, err := w.windows.Tick(w.Context())
	must(w.T, err)
	_, err = w.engine.Tick(w.Context())
	must(w.T, err)
}

// passes lets time go by. Each is called after every look.
func (w *watch) passes(d time.Duration, each ...func()) {
	w.Helper()
	for end := w.clk.Now().Add(d); w.clk.Now().Before(end); {
		w.clk.Advance(w.step)
		w.look()
		for _, do := range each {
			do()
		}
	}
}

// away cuts the runner off for a while.
func (w *watch) away(d time.Duration, each ...func()) {
	w.Helper()
	w.here.Store(false)
	w.passes(d, each...)
	w.connect()
}

func (w *watch) mute(checkID string, muted bool) error {
	return w.db.RetryTx(w.Context(), func(ctx context.Context) error {
		c, err := w.db.Check(ctx, checkID)
		if err != nil {
			return err
		}
		c.Muted = muted
		return w.db.ConfigureCheck(ctx, &c)
	})
}

func (w *watch) incidents() []domain.Incident {
	w.Helper()
	list, err := w.db.Incidents(w.Context(), store.IncidentFilter{Limit: 100})
	must(w.T, err)
	return list
}

// only is the one incident that there has been.
func (w *watch) only(title string) domain.Incident {
	w.Helper()
	list := w.incidents()
	if len(list) != 1 || list[0].Title != title {
		w.Fatalf("at %s want only %q, got %+v", w.clk.Now().Format(time.TimeOnly), title, list)
	}
	return list[0]
}

// staysOpen fails as soon as an incident isn't open, or its check says that all is well.
func (w *watch) staysOpen(id, checkKey string) func() {
	return func() {
		w.Helper()
		inc, err := w.db.Incident(w.Context(), id)
		must(w.T, err)
		c, err := w.db.CheckByKey(w.Context(), domain.BuiltinSourceID, checkKey)
		must(w.T, err)
		if inc.Status == domain.IncidentResolved || inc.StableSince != nil || c.State != domain.CheckFiring {
			w.Fatalf("at %s nothing has changed, but it's %s, and the check says %s: %s", w.clk.Now().Format(time.TimeOnly), inc.Status, c.State, c.Summary)
		}
	}
}

func refuses(context.Context, domain.Monitor) (domain.ProbeResult, error) {
	return domain.ProbeResult{NotChecked: "attic doesn't allow monitors"}, nil
}

const cannotCheck = "Monitors that can't be checked"

// A runner that crashes over every check is never away for long, and one whose answers are late
// looks connected. Nothing is checked in either case, and coming back mustn't start the count again.
func TestAConnectionThatKeepsBreakingIsReported(t *testing.T) {
	crashes := func(w *watch) (domain.ProbeResult, error) {
		w.here.Store(false)
		return domain.ProbeResult{}, core.ErrRunnerGone
	}
	for name, tc := range map[string]struct {
		answer    func(w *watch) (domain.ProbeResult, error)
		cycle     func(w *watch)
		incidents int
	}{
		"it crashes over each check": {crashes, func(w *watch) {
			w.passes(50 * time.Second)
			w.connect()
		}, 1},
		// The check for its connection fires too then, but it can't say what makes the runner crash.
		"it crashes over each check, and takes a while to come back": {crashes, func(w *watch) {
			w.passes(80 * time.Second)
			w.connect()
		}, 2},
		"its answers are late, and it comes and goes": {func(*watch) (domain.ProbeResult, error) {
			return domain.ProbeResult{NotChecked: "attic didn't answer in time"}, nil
		}, func(w *watch) {
			w.passes(210 * time.Second)
			w.away(75 * time.Second)
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				w := newWatch(t, db, clk)
				m, _ := add(t, w.s, w.monitor())
				w.passes(4 * time.Minute)
				checkState(t, db, m.CheckID, domain.CheckOK)
				began := clk.Now()
				w.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) { return tc.answer(w) }
				found := func() domain.Incident {
					t.Helper()
					list := w.incidents()
					i := slices.IndexFunc(list, func(v domain.Incident) bool { return v.Title == cannotCheck })
					if i < 0 || len(list) != tc.incidents {
						t.Fatalf("%+v", list)
					}
					return list[i]
				}
				for clk.Now().Sub(began) < 40*time.Minute {
					tc.cycle(w)
				}
				inc := found()
				if waited := inc.OpenedAt.Sub(began); waited < 5*time.Minute || waited > 9*time.Minute || !inc.Status.Open() {
					t.Errorf("opened after %s: %+v", waited, inc)
				}
				if c, err := db.CheckByKey(t.Context(), domain.BuiltinSourceID, domain.UncheckedKey); err != nil || !strings.Contains(c.Summary, "Web: ") || len(c.Summary) < 20 {
					t.Errorf("it doesn't say why: %+v, %v", c, err)
				}
				checkState(t, db, m.CheckID, domain.CheckUnknown)

				w.answer = fine
				w.connect()
				w.passes(10 * time.Minute)
				checkState(t, db, m.CheckID, domain.CheckOK)
				if inc := found(); inc.Status != domain.IncidentResolved {
					t.Errorf("%+v", inc)
				}
			})
		})
	}
}

// Nothing about the cause changes when Firstline or the runner restarts.
func TestRestartsLeaveTheIncidentOpen(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		w := newWatch(t, db, clk)
		add(t, w.s, w.monitor())
		w.answer = refuses
		w.passes(15 * time.Minute)
		open := w.staysOpen(w.only(cannotCheck).ID, domain.UncheckedKey)
		for range 3 {
			w.here.Store(false)
			clk.Advance(20 * time.Second)
			w.restart()
			w.away(45*time.Second, open)
			w.passes(8*time.Minute, open)
		}
		w.away(70*time.Second, open)
		w.passes(8*time.Minute, open)
		w.only(cannotCheck)
	})
}

// While its runner is away, the check for the connection says so, and that's enough. Back again,
// it has some catching up to do.
func TestARunnerThatIsAwayIsOneIncident(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		w := newWatch(t, db, clk)
		add(t, w.s, w.monitor())
		w.passes(4 * time.Minute)
		quiet := func() {
			t.Helper()
			if c, err := db.CheckByKey(t.Context(), domain.BuiltinSourceID, domain.UncheckedKey); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("%+v, %v", c, err)
			}
		}
		w.away(20*time.Minute, quiet)
		w.passes(10*time.Minute, quiet)
		w.only("Connection to attic")
	})
}

// Coming back can take more than one try. The time away says nothing about what can be checked, so
// a single check that goes wrong on the way isn't worth a second incident.
func TestARunnerThatHasTroubleComingBackIsOneIncident(t *testing.T) {
	late := func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
		return domain.ProbeResult{NotChecked: "attic didn't answer in time"}, nil
	}
	for name, again := range map[string][]time.Duration{
		"its first answer is late":       nil,
		"the connection breaks again":    {6 * time.Minute},
		"it breaks again and again":      {6 * time.Minute, 90 * time.Second, 10 * time.Minute},
		"it breaks for a moment at last": {20 * time.Minute, 20 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				w := newWatch(t, db, clk)
				for _, every := range []int64{60, 300, 900} {
					h := w.monitor()
					h.Name, h.IntervalSeconds = fmt.Sprint("Every ", every), every
					add(t, w.s, h)
				}
				w.passes(4 * time.Minute)
				quiet := func() {
					t.Helper()
					if c, err := db.CheckByKey(t.Context(), domain.BuiltinSourceID, domain.UncheckedKey); !errors.Is(err, domain.ErrNotFound) {
						t.Fatalf("at %s: %+v, %v", clk.Now().Format(time.TimeOnly), c, err)
					}
				}
				w.away(20*time.Minute, quiet)
				for i, d := range again {
					w.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
						w.here.Store(false)
						return domain.ProbeResult{}, core.ErrRunnerGone
					}
					w.passes(w.step, quiet)
					list, err := db.Monitors(t.Context())
					must(t, err)
					for _, m := range list {
						if i == 0 && strings.Contains(m.LastError, "whenever") {
							t.Errorf("it broke only once: %+v", m)
						}
					}
					w.away(d, quiet)
				}
				w.answer = late
				w.passes(w.step, quiet)
				w.answer = fine
				w.passes(20*time.Minute, quiet)
				w.only("Connection to attic")
			})
		})
	}
}

// Its next check can be a day away when the runner goes, and that's no reason to wait for it.
func TestARunnerThatIsBackChecksEverything(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		w := newWatch(t, db, clk)
		h := w.monitor()
		h.IntervalSeconds = 24 * 60 * 60
		m, _ := add(t, w.s, h)
		w.passes(5 * time.Minute)
		asked := w.asked.Load()
		w.away(3 * time.Minute)
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		w.passes(20 * time.Second)
		checkState(t, db, m.CheckID, domain.CheckOK)
		w.passes(15 * time.Minute)
		w.only("Connection to attic")
		if n := w.asked.Load() - asked; n != 1 {
			t.Error("asked", n, "times")
		}
	})
}

// The answer can be lost on the way, and tomorrow's check is no reason to leave it at that.
func TestALookThatIsLostIsRepeatedSoon(t *testing.T) {
	for name, lose := range map[string]func(w *watch, checkID string){
		"Firstline restarts": func(w *watch, _ string) {
			ctx, stop := context.WithCancel(w.Context())
			defer stop()
			w.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
				stop()
				return domain.ProbeResult{}, ctx.Err()
			}
			_, err := w.remote.Tick(ctx)
			must(w.T, err)
			w.remote.round(w.T)
			w.here.Store(false)
			w.restart()
			w.clk.Advance(20 * time.Second)
			w.connect()
		},
		"somebody unmutes its check": func(w *watch, checkID string) {
			w.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
				if err := w.mute(checkID, false); err != nil {
					w.Error(err)
				}
				return domain.ProbeResult{}, nil
			}
			w.look()
		},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				w := newWatch(t, db, clk)
				h := w.monitor()
				h.IntervalSeconds = 24 * 60 * 60
				m, _ := add(t, w.s, h)
				w.passes(5 * time.Minute)
				must(t, w.mute(m.CheckID, true)) // like one that's still compared
				w.away(3 * time.Minute)
				asked := w.asked.Load()
				lose(w, m.CheckID)
				checkState(t, db, m.CheckID, domain.CheckUnknown)
				must(t, w.mute(m.CheckID, false))
				w.answer = fine
				w.passes(20 * time.Minute)
				checkState(t, db, m.CheckID, domain.CheckOK)
				w.only("Connection to attic")
				if n := w.asked.Load() - asked; n != 2 {
					t.Error("asked", n, "times")
				}
			})
		})
	}
}

// What the old runner couldn't check, and for how long it was away, says nothing about the new one.
func TestAMonitorThatMovesToAnotherRunner(t *testing.T) {
	late := func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
		return domain.ProbeResult{NotChecked: "cellar didn't answer in time"}, nil
	}
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		w := newWatch(t, db, clk)
		cellar := newSite(t, db, "cellar")
		cellar.connect()
		h := w.monitor()
		h.IntervalSeconds = 300
		m, _ := add(t, w.s, h)
		move := func(to *site) {
			t.Helper()
			w.site, w.s.Runners = to, to
			_, err := w.s.Update(t.Context(), domain.System, reload(t, db, m), nil, &to.runner.ID)
			must(t, err)
		}
		w.passes(4 * time.Minute)
		attic := w.site
		w.away(time.Hour) // like cellar

		// Both have been away for the same hour, which can only be taken off once.
		w.answer = refuses
		w.passes(time.Minute)
		cellar.here.Store(false)
		move(cellar)
		w.passes(time.Minute)
		w.answer = late
		w.connect()
		w.passes(7 * time.Minute)
		if list := w.incidents(); !slices.ContainsFunc(list, func(i domain.Incident) bool { return i.Title == cannotCheck && i.Status.Open() }) {
			t.Fatalf("nobody hears that cellar can't check it: %+v", list)
		}
		w.answer = fine
		w.passes(20 * time.Minute)
		before := len(w.incidents())

		// Cellar dies, and the first answer from attic is late.
		w.here.Store(false)
		w.passes(time.Hour)
		attic.connect()
		move(attic)
		w.answer = late
		w.passes(w.step)
		w.answer = fine
		w.passes(20 * time.Minute)
		checkState(t, db, m.CheckID, domain.CheckOK)
		if list := w.incidents(); len(list) != before+1 || list[0].Title != "Connection to cellar" {
			t.Errorf("%+v", list)
		}
	})
}

// Whoever puts the runner right shouldn't have to wait for tomorrow's check to see that it worked.
func TestARunnerThatWasPutRightIsAskedSoon(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		w := newWatch(t, db, clk)
		h := w.monitor()
		h.IntervalSeconds = 24 * 60 * 60
		m, _ := add(t, w.s, h)
		w.answer = refuses
		w.passes(20 * time.Minute)
		w.only(cannotCheck)
		if n := w.asked.Load(); n > 20 {
			t.Error("asked", n, "times")
		}
		w.answer = fine
		w.away(20 * time.Second)
		w.passes(5 * time.Minute)
		checkState(t, db, m.CheckID, domain.CheckOK)
		asked := w.asked.Load()
		w.passes(6 * time.Minute)
		if inc := w.only(cannotCheck); inc.Status != domain.IncidentResolved || w.asked.Load() != asked {
			t.Errorf("asked %d times: %+v", w.asked.Load()-asked, inc)
		}
	})
}

// An action can work and take the runner's connection with it, such as a reboot.
func TestAnActionWhoseChecksNobodyCouldLookAt(t *testing.T) {
	for name, tc := range map[string]struct {
		before, away time.Duration
		works        bool
		outcome      string
	}{
		"connected all the time":        {0, 0, true, "helped"},
		"back in time":                  {0, 5 * time.Minute, true, "helped"},
		"away for all of it":            {0, 12 * time.Minute, true, "unclear"},
		"back in time, and still down":  {0, 5 * time.Minute, false, "didn't help"},
		"connected, and still down":     {0, 0, false, "didn't help"},
		"away for all, and still down":  {0, 12 * time.Minute, false, "unclear"},
		"away again after it was fixed": {0, -5 * time.Minute, true, "helped"},
		// It was down when it was last checked, and that's all anybody knew when the action started.
		"away already":                         {3 * time.Minute, 2 * time.Minute, true, "helped"},
		"away already, and still down":         {3 * time.Minute, 2 * time.Minute, false, "didn't help"},
		"away already for all of it":           {3 * time.Minute, 12 * time.Minute, true, "unclear"},
		"away already for all, and still down": {3 * time.Minute, 12 * time.Minute, false, "unclear"},
	} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				ctx := t.Context()
				w := newWatch(t, db, clk)
				p := domain.Component{Slug: "photos", Name: "Photos", RunnerID: &w.runner.ID}
				must(t, db.PutComponent(ctx, &p))
				_, _, err := w.s.Create(ctx, domain.System, w.monitor(), core.CheckSettings{ComponentID: &p.ID})
				must(t, err)
				w.passes(4 * time.Minute)
				w.answer = failing
				w.passes(5 * time.Minute)
				inc := w.only("Photos is down")
				if tc.before > 0 {
					w.here.Store(false)
					w.passes(tc.before)
				}
				now := clk.Now()
				call := domain.ToolCall{IncidentID: &inc.ID, Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{"container":"photos"}`), RunnerID: &w.runner.ID,
					Actor: domain.AgentActor("run"), StartedAt: &now, FinishedAt: &now, Status: domain.CallSucceeded}
				must(t, db.InsertToolCall(ctx, &call))
				if tc.works {
					w.answer = fine
				}
				attempt := func() store.Attempt {
					t.Helper()
					list, err := db.Attempts(ctx, inc)
					must(t, err)
					if len(list) != 1 {
						t.Fatalf("%+v", list)
					}
					return list[0]
				}
				if tc.away < 0 {
					w.passes(-tc.away)
				}
				if tc.away != 0 {
					w.away(max(tc.away, -tc.away), func() {
						if a := attempt(); clk.Now().Sub(now) < 10*time.Minute && a.Outcome != "helped" && !a.Undecided {
							t.Fatalf("decided after %s: %+v", clk.Now().Sub(now), a)
						}
					})
				}
				w.passes(15 * time.Minute)
				a := attempt()
				if a.Outcome != tc.outcome || a.Undecided || len(a.Checks) != 1 {
					t.Errorf("%+v", a)
				}
				failed, err := db.JustFailed(ctx, inc, call)
				must(t, err)
				if failed != (tc.outcome == "didn't help") {
					t.Error("the same action needs approval:", failed)
				}
			})
		})
	}
}

// Waiting for the next look at something that's checked once a day would leave everybody guessing.
func TestAMonitorLooksOftenAfterAnAction(t *testing.T) {
	for name, works := range map[string]bool{"it helps": true, "it takes a minute to help": true, "it doesn't help": false} {
		t.Run(name, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				ctx := t.Context()
				w := newWatch(t, db, clk)
				v := w.monitor()
				v.IntervalSeconds = 24 * 60 * 60
				m, _, err := w.s.Create(ctx, domain.System, v, core.CheckSettings{})
				must(t, err)
				w.answer = failing
				w.passes(10 * time.Minute)
				inc := w.only("Web")
				before := w.asked.Load()
				w.passes(2 * time.Minute)
				if w.asked.Load() != before {
					t.Fatal("it already looks often")
				}
				checks, err := db.LookAgain(ctx, inc.ID)
				must(t, err)
				if !slices.Equal(checks, []string{m.CheckID}) {
					t.Fatal(checks)
				}
				if name == "it helps" {
					w.answer = fine
				}
				w.passes(time.Minute)
				if n := w.asked.Load() - before; n < 1 || n > 2 {
					t.Error("asked", n, "times in the first minute")
				}
				if works {
					w.answer = fine
				}
				w.passes(10 * time.Minute)
				n := w.asked.Load() - before
				w.passes(2 * time.Minute)
				if later := w.asked.Load() - before; later != n || n > 8 || !works && n < 4 {
					t.Errorf("asked %d times, and then %d", n, later)
				}
				checkState(t, db, m.CheckID, map[bool]domain.CheckState{true: domain.CheckOK, false: domain.CheckFiring}[works])
			})
		})
	}
}

// What Firstline finds out by itself is known after an action too, although it says nothing new.
func TestAnActionThatChangesNothing(t *testing.T) {
	for title, fails := range map[string]func(w *watch){
		"Certificate of Web": func(w *watch) {
			until := w.clk.Now().Add(24 * time.Hour)
			w.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
				return domain.ProbeResult{LatencyMS: 5, Certificate: &domain.Certificate{NotBefore: until.AddDate(0, 0, -90), NotAfter: until}}, nil
			}
		},
		"Connection to attic":            func(w *watch) { w.here.Store(false) },
		"Monitors that can't be checked": func(w *watch) { w.answer = refuses },
	} {
		t.Run(title, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				ctx := t.Context()
				w := newWatch(t, db, clk)
				h := w.monitor()
				h.Config.URL = "https://photos.internal"
				h.IntervalSeconds = 60 * 60
				add(t, w.s, h)
				w.passes(time.Minute)
				fails(w)
				w.step = time.Minute
				w.passes(70 * time.Minute)
				w.step = 10 * time.Second
				inc := w.only(title)
				began := clk.Now()
				ended := clk.Advance(time.Second)
				must(t, db.InsertToolCall(ctx, &domain.ToolCall{IncidentID: &inc.ID, Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{}`),
					Actor: domain.AgentActor("run"), StartedAt: &began, FinishedAt: &ended, Status: domain.CallSucceeded}))
				_, err := db.LookAgain(ctx, inc.ID)
				must(t, err)
				must(t, db.DoubtChecks(ctx, inc.ID, ended))
				w.passes(time.Minute)
				checks, err := db.FiringIncidentChecks(ctx, inc.ID)
				must(t, err)
				if len(checks) != 1 || !checks[0].LastSeenAt.After(ended) {
					t.Errorf("a minute after it ended at %s: %+v", ended, checks)
				}
				w.passes(12 * time.Minute)
				list, err := db.Attempts(ctx, inc)
				must(t, err)
				if len(list) != 1 || list[0].Outcome != "didn't help" {
					t.Errorf("%+v", list)
				}
				// Without a change, it's no news.
				before, err := db.LastEventSeq(ctx)
				must(t, err)
				w.passes(5 * time.Minute)
				events, err := db.EventsAfter(ctx, before, 500)
				must(t, err)
				for _, e := range events {
					if e.Type == core.EventCheckChanged && e.ObjectID == checks[0].ID {
						t.Errorf("%+v", e)
					}
				}
			})
		})
	}
}

// Nobody looked at it any more by the time that its incident opened.
func TestAnIncidentThatOpensUnwatched(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		w := newWatch(t, db, clk)
		_, _, err := w.s.Create(ctx, domain.System, w.monitor(), core.CheckSettings{GraceSeconds: new(int64(300))})
		must(t, err)
		w.passes(4 * time.Minute)
		w.answer = failing
		w.passes(90 * time.Second)
		w.here.Store(false)
		w.passes(6 * time.Minute)
		var inc domain.Incident
		for _, v := range w.incidents() {
			if v.Title == "Web" {
				inc = v
			}
		}
		now := clk.Now()
		call := domain.ToolCall{IncidentID: &inc.ID, Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{}`), Actor: domain.AgentActor("run"), StartedAt: &now, FinishedAt: &now, Status: domain.CallSucceeded}
		must(t, db.InsertToolCall(ctx, &call))
		w.passes(12 * time.Minute)
		if failed, err := db.JustFailed(ctx, inc, call); err != nil || failed {
			t.Error("nobody could look, and it didn't help:", failed, err)
		}
	})
}

// Caddy's own certificates live for 12 hours. From when a third of that is left, it looks every
// ten minutes whether to renew them.
func TestACertificateThatIsRenewedInTimeNeverWarns(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		w := newWatch(t, db, clk)
		w.step = 5 * time.Minute
		h := w.monitor()
		h.Config.URL = "https://photos.internal"
		m, _ := add(t, w.s, h)
		const life = 12 * time.Hour
		made := clk.Now()
		w.answer = func(context.Context, domain.Monitor) (domain.ProbeResult, error) {
			return domain.ProbeResult{LatencyMS: 5, Certificate: &domain.Certificate{NotBefore: made, NotAfter: made.Add(life)}}, nil
		}
		for range 6 * 18 {
			w.passes(10 * time.Minute)
			if clk.Now().Sub(made) > life-life/3 {
				made = clk.Now()
			}
		}
		if list := w.incidents(); len(list) != 0 {
			t.Fatalf("%d incidents, though it was always renewed: %+v", len(list), list[0])
		}
		w.passes(life - 2*time.Hour) // and nobody renews it any more
		if c, err := db.CheckByKey(t.Context(), domain.BuiltinSourceID, m.CertificateKey()); err != nil || c.State != domain.CheckFiring {
			t.Errorf("%+v, %v", c, err)
		}
		w.only("Certificate of Web")
	})
}
