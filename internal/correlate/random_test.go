package correlate

import (
	"errors"
	"flag"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

var (
	sequences = flag.Int("sequences", 8, "random nights to run on each database")
	firstSeed = flag.Uint64("seed", 0, "first random night")
)

// night plays random signals, maintenance and decisions by people against the
// real services, and compares what's stored with the contract after every step.
type night struct {
	*fixture
	rng        *rand.Rand
	components []string
	log        []string
	settled    time.Time
	racing     bool                  // others change things at the same time
	outages    map[string]*time.Time // by incident and component, when the last one was seen to end
}

func TestRandomNights(t *testing.T) {
	for n := range *sequences {
		seed := *firstSeed + uint64(n)
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			each(t, func(f *fixture) {
				w := &night{fixture: f, rng: rand.New(rand.NewPCG(seed, 7)), outages: map[string]*time.Time{}}
				defer func() {
					if f.t.Failed() {
						f.t.Log(w.log)
					}
				}()
				w.start()
				for range 60 {
					for range 1 + w.rng.IntN(2) { // the leader can miss a tick
						w.step()
						w.watch()
					}
					w.settle()
					w.check()
					w.quiet()
				}
			})
		})
	}
}

func TestEveryoneAtOnce(t *testing.T) {
	for n := range (*sequences + 3) / 4 {
		seed := *firstSeed + uint64(n)
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			each(t, func(f *fixture) {
				w := &night{fixture: f, rng: rand.New(rand.NewPCG(seed, 8))}
				w.start()
				for range 8 {
					w.burst()
					w.settle()
					w.check()
				}
			})
		})
	}
}

// deadlocked reports whether Postgres picked this transaction as the loser of a
// deadlock. People editing components or resolving at just the wrong moment can
// still cause one. Everything must be right again after the next tick.
func deadlocked(err error) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pg.Code == "40P01"
}

// burst runs sources and people against the loops, as separate replicas would.
func (w *night) burst() {
	done := make(chan struct{})
	var people, loops sync.WaitGroup
	for range 4 {
		other := &night{fixture: w.fixture, rng: rand.New(rand.NewPCG(w.rng.Uint64(), 9)), components: slices.Clone(w.components), racing: true}
		people.Go(func() {
			for range 12 {
				other.step()
			}
		})
	}
	for _, t := range []core.Ticker{New(w.deps), w.windows, w.status} {
		loops.Go(func() {
			for {
				if _, err := t.Tick(w.ctx); err != nil && !deadlocked(err) {
					w.t.Errorf("%s: %v", t.Name(), err)
				}
				select {
				case <-done:
					return
				case <-time.After(time.Millisecond):
				}
			}
		})
	}
	people.Wait()
	close(done)
	loops.Wait()
	if w.t.Failed() {
		w.t.FailNow()
	}
}

func pick[T any](w *night, from []T) T { return from[w.rng.IntN(len(from))] }

func (w *night) start() {
	power := w.component("power")
	atlas, hera := w.component("atlas", power), w.component("hera", power)
	photos := w.component("Photos", atlas)
	w.components = []string{power, atlas, hera, photos, w.component("Mail", atlas, hera), w.component("Search", photos), w.component("Blog")}
	s := domain.DefaultSettings().Correlation
	if w.rng.IntN(4) == 0 {
		s.Unmapped = "ignore"
	}
	if w.rng.IntN(4) == 0 {
		s.ResolveSeconds, s.GraceSeconds = 0, 0
	}
	w.settings(s)
	var rules []domain.CheckRule
	for i := range w.components {
		rules = append(rules, domain.CheckRule{MatchName: fmt.Sprintf("%d-*", i), ComponentID: &w.components[i]})
	}
	w.must(w.db.ReplaceCheckRules(w.ctx, rules))
	w.must(w.db.EnsureBuiltinSource(w.ctx))
}

func (w *night) did(format string, args ...any) {
	w.log = append(w.log, fmt.Sprintf("\n%s ", w.clk.Now().Format("15:04:05"))+fmt.Sprintf(format, args...))
}

// allow ignores refusals a person can run into, such as resolving while checks
// fire, or acting on something that changed a moment ago.
func (w *night) allow(err error) {
	w.t.Helper()
	if err == nil || errors.Is(err, domain.ErrConflict) {
		return
	}
	if _, invalid := errors.AsType[*domain.InvalidError](err); w.racing && (invalid || errors.Is(err, domain.ErrNotFound) || deadlocked(err)) {
		return
	}
	w.t.Error(err, w.log[max(0, len(w.log)-5):])
}

func (w *night) step() {
	w.clk.Advance(time.Duration(w.rng.IntN(pick(w, []int{1, 90, 400, 1200}))) * time.Second)
	checks, err := w.db.Checks(w.ctx, store.CheckFilter{})
	w.must(err)
	list, err := w.db.Incidents(w.ctx, store.IncidentFilter{})
	w.must(err)
	switch n := w.rng.IntN(100); {
	case n < 8:
		var signals []domain.Signal
		for _, key := range []string{"mon_1:certificate", "mon_2:certificate", "rnr_1:connection", domain.UncheckedKey} {
			if w.rng.IntN(2) == 0 {
				signals = append(signals, domain.Signal{ExternalKey: key, Impact: domain.ImpactDegraded, State: pick(w, []domain.CheckState{domain.CheckFiring, domain.CheckFiring, domain.CheckOK})})
				w.did("%s %s", key, signals[len(signals)-1].State)
			}
		}
		w.allow(w.ingest.Record(w.ctx, domain.BuiltinSourceID, "", signals))
	case n < 55 || len(checks) == 0:
		var signals []domain.Signal
		for range 1 + w.rng.IntN(4) {
			key := fmt.Sprintf("%d-%d", w.rng.IntN(len(w.components)+1), w.rng.IntN(2))
			signals = append(signals, domain.Signal{ExternalKey: key, Name: key, OccurredAt: w.clk.Now(),
				State:  pick(w, []domain.CheckState{domain.CheckFiring, domain.CheckFiring, domain.CheckOK, domain.CheckOK, domain.CheckUnknown}),
				Impact: pick(w, []domain.Impact{"", domain.ImpactOutage, domain.ImpactDegraded, domain.ImpactNone})})
			w.did("%s %s %s", key, signals[len(signals)-1].State, signals[len(signals)-1].Impact)
		}
		w.allow(w.ingest.Record(w.ctx, w.source, "", signals))
	case n < 70:
		c := pick(w, checks)
		switch w.rng.IntN(4) {
		case 0:
			w.did("delete %s", c.Name)
			w.allow(w.db.DeleteCheck(w.ctx, c.ID))
			return
		case 1:
			c.Muted = !c.Muted
		case 2:
			c.ComponentID = nil
			if to := w.rng.IntN(len(w.components) + 1); to < len(w.components) {
				c.ComponentID = &w.components[to]
			}
		case 3:
			c.Impact = pick(w, []*domain.Impact{nil, new(domain.ImpactNone), new(domain.ImpactDegraded), new(domain.ImpactOutage)})
		}
		c.Configured = true
		w.did("configure %s muted=%v component=%s impact=%s", c.Name, c.Muted, componentID(c), c.EffectiveImpact())
		w.allow(w.db.ConfigureCheck(w.ctx, &c))
	case n < 78:
		from := w.clk.Now().Add(time.Duration(w.rng.IntN(3)*w.rng.IntN(600)) * time.Second)
		m := domain.Maintenance{Title: "Upgrade", StartsAt: from, EndsAt: from.Add(time.Duration(1+w.rng.IntN(1800)) * time.Second),
			ComponentIDs: []string{pick(w, w.components)}}
		w.did("maintenance %s %s-%s", m.ComponentIDs[0], m.StartsAt.Format("15:04:05"), m.EndsAt.Format("15:04:05"))
		_, err := w.windows.Schedule(w.ctx, operator, m)
		w.allow(err)
	case n < 81:
		active, err := w.db.Maintenances(w.ctx, 10, domain.MaintenanceActive)
		w.must(err)
		if len(active) > 0 {
			w.did("complete maintenance")
			_, err := w.windows.Complete(w.ctx, operator, active[0].ID)
			w.allow(err)
		}
	case n < 85:
		w.rearrange()
	case len(list) > 0:
		w.person(pick(w, list))
	}
}

// rearrange edits what the correlator works with rather than what it watches.
func (w *night) rearrange() {
	switch w.rng.IntN(5) {
	case 0: // dependencies may form a cycle
		c, err := w.db.Component(w.ctx, pick(w, w.components))
		w.must(err)
		c.DependsOn = nil
		if up := pick(w, w.components); up != c.ID && w.rng.IntN(3) > 0 {
			c.DependsOn = []string{up}
		}
		w.did("%s depends on %v", c.Name, c.DependsOn)
		w.allow(w.db.PutComponent(w.ctx, &c))
	case 1:
		if w.racing || w.rng.IntN(4) > 0 {
			return
		}
		i := w.rng.IntN(len(w.components))
		w.did("delete component %s", w.components[i])
		w.must(w.db.DeleteComponent(w.ctx, w.components[i]))
		w.components[i] = w.component(fmt.Sprintf("again-%d", len(w.log)))
	case 2:
		s := domain.DefaultSettings().Correlation
		s.GraceSeconds, s.GroupSeconds = int64(w.rng.IntN(200)), int64(w.rng.IntN(600))
		s.ReopenSeconds, s.ResolveSeconds = int64(w.rng.IntN(1800)), int64(w.rng.IntN(600))
		s.Unmapped = pick(w, []string{"incident", "ignore"})
		w.did("settings %+v", s)
		w.settings(s)
	case 3:
		w.did("source off and on")
		for _, on := range []bool{false, true} {
			_, err := w.ingest.Update(w.ctx, operator, w.source, nil, nil, &on)
			w.allow(err)
		}
	case 4:
		active, err := w.db.Maintenances(w.ctx, 1, domain.MaintenanceActive)
		w.must(err)
		if len(active) > 0 && active[0].EndsAt.After(w.clk.Now()) {
			active[0].EndsAt = w.clk.Now().Add(time.Duration(1+w.rng.IntN(1200)) * time.Second)
			w.did("maintenance now ends %s", active[0].EndsAt.Format("15:04:05"))
			_, err := w.windows.Edit(w.ctx, operator, active[0])
			w.allow(err)
		}
	}
}

func (w *night) person(inc domain.Incident) {
	var err error
	switch w.rng.IntN(9) {
	case 0, 1:
		to := pick(w, []domain.IncidentStatus{domain.IncidentResolved, domain.IncidentResolved, domain.IncidentIdentified, domain.IncidentMonitoring})
		var clear []string
		if w.rng.IntN(2) == 0 {
			checks, err := w.db.Checks(w.ctx, store.CheckFilter{IncidentID: inc.ID, State: domain.CheckFiring})
			w.must(err)
			for _, check := range checks {
				clear = append(clear, check.ID)
			}
		}
		w.did("#%d to %s clear=%v", inc.Number, to, clear)
		_, err = w.incidents.SetStatus(w.ctx, operator, inc.ID, core.StatusChange{To: to, ClearChecks: clear})
	case 2:
		w.did("#%d reopen", inc.Number)
		_, err = w.incidents.Reopen(w.ctx, operator, inc.ID, "")
	case 3:
		owner := pick(w, []domain.OwnerKind{domain.OwnerNone, domain.OwnerNone, domain.OwnerUser})
		w.did("#%d owner %s", inc.Number, owner)
		_, err = w.incidents.SetOwner(w.ctx, operator, inc.ID, owner, operator.ID)
	case 4:
		w.did("#%d toggle hold", inc.Number)
		_, err = w.incidents.Edit(w.ctx, operator, inc.ID, core.IncidentEdit{HoldResolve: new(!inc.HoldResolve)})
	case 5:
		id, impact := pick(w, w.components), pick(w, []domain.Impact{domain.ImpactNone, domain.ImpactDegraded, domain.ImpactOutage})
		w.did("#%d %s by hand %s", inc.Number, id, impact)
		_, err = w.incidents.SetComponentImpact(w.ctx, operator, inc.ID, id, impact)
	case 6:
		id := pick(w, w.components)
		w.did("open by hand on %s", id)
		_, err = w.incidents.Open(w.ctx, operator, core.OpenIncident{Title: "By hand",
			Components: []domain.IncidentComponent{{ComponentID: id, Impact: domain.ImpactNone, ManualImpact: new(domain.ImpactDegraded)}}})
	case 7:
		w.did("#%d gets a question", inc.Number)
		err = w.db.InsertQuestion(w.ctx, &domain.Question{IncidentID: inc.ID, Body: "Restart it?"})
	case 8:
		w.did("#%d questions answered", inc.Number)
		asked, listErr := w.db.IncidentQuestions(w.ctx, inc.ID)
		w.must(listErr)
		for _, q := range asked {
			if q.Status == domain.QuestionOpen {
				w.allow(w.db.AnswerQuestion(w.ctx, q.ID, "Yes.", ""))
			}
		}
	}
	w.allow(err)
}

// settle ticks as the loops would: until nothing more happens.
func (w *night) settle() {
	w.t.Helper()
	for range 4 {
		_, err := w.windows.Tick(w.ctx)
		w.must(err)
		w.calls.calls = nil
		before := w.snapshot()
		w.settled = w.tick(0)
		after := w.snapshot()
		w.watch()
		w.opened(before, after)
		w.joined(before, after)
		w.resolved(before, after)
		if before.seq == after.seq {
			if len(w.calls.calls) > 0 {
				w.t.Fatalf("a tick with no changes still called %v", w.calls.calls)
			}
			return
		}
	}
	w.t.Fatalf("still changing after four ticks: %v", w.calls.calls)
}

// opened checks that a new incident was the last resort: nothing open or
// recently resolved before the tick had a claim on its first component.
func (w *night) opened(before, after snapshot) {
	w.t.Helper()
	settings, err := w.deps.Settings.Settings(w.ctx)
	w.must(err)
	cfg, now := settings.Correlation, w.clk.Now()
	within := func(at time.Time, seconds int64) bool { return now.Sub(at) <= time.Duration(seconds)*time.Second }
	deps := newGraph(before.components).deps
	for i, inc := range after.incidents[:len(after.incidents)-len(before.incidents)] {
		if len(inc.Components) == 0 {
			continue
		}
		root := inc.Components[0].ComponentID
		for j, old := range before.incidents {
			if !old.Status.Open() {
				if within(*old.ResolvedAt, cfg.ReopenSeconds) && w.returning(root, after.checks, after.links[i], before.links[j]) {
					w.t.Errorf("#%d should have reopened #%d", inc.Number, old.Number)
				}
				continue
			}
			moved, err := w.db.CorrectedComponents(w.ctx, old.ID)
			w.must(err)
			for _, c := range w.claims(before, j, cfg) {
				// It also takes out the component a check was moved from, unless another check
				// that has counted there or a hand-set impact supports it.
				if slices.Contains(moved, c.component) && !c.manual && !supports(before.checks, before.links[j], c.component) {
					continue
				}
				if c.covers(deps, root) {
					w.t.Errorf("#%d should have joined #%d", inc.Number, old.Number)
				}
			}
		}
	}
}

// joined checks that whatever joined an open incident had something to do with it: what the
// incident had before the tick, or something else that joined for such a reason.
func (w *night) joined(before, after snapshot) {
	w.t.Helper()
	settings, err := w.deps.Settings.Settings(w.ctx)
	w.must(err)
	cfg, deps := settings.Correlation, newGraph(before.components).deps
	for j, old := range before.incidents {
		if !old.Status.Open() {
			continue
		}
		var fresh, back []domain.Check
		for _, c := range after.checks {
			in := func(o domain.Check) bool { return o.ID == c.ID && o.IncidentID != nil && *o.IncidentID == old.ID }
			switch {
			case !in(c) || c.ComponentID == nil || slices.ContainsFunc(before.checks, in):
			case slices.ContainsFunc(before.links[j], func(l domain.IncidentCheck) bool { return l.CheckID == c.ID }):
				back = append(back, c) // it was there before somebody reopened the incident
			default:
				fresh = append(fresh, c)
			}
		}
		recent := w.clk.Now().Sub(old.OpenedAt) <= time.Duration(cfg.GroupSeconds)*time.Second
		claims, left := w.claims(before, j, cfg), domain.CheckImpacts(fresh)
		add := func(id string, impact domain.Impact) {
			claims = append(claims, claim{component: id, active: true, outage: impact == domain.ImpactOutage, recent: recent})
		}
		for id, impact := range domain.CheckImpacts(back) {
			add(id, impact)
		}
		for _, c := range before.checks { // a check that was moved takes its history along, even once it's clear
			known := slices.ContainsFunc(old.Components, func(ic domain.IncidentComponent) bool { return ic.ComponentID == componentID(c) })
			if c.ComponentID != nil && c.IncidentID != nil && *c.IncidentID == old.ID && !known {
				add(*c.ComponentID, domain.ImpactOutage)
			}
		}
		for n := -1; n != len(left); {
			n = len(left)
			for id, impact := range left {
				if slices.ContainsFunc(claims, func(c claim) bool { return c.covers(deps, id) }) {
					add(id, impact)
					delete(left, id)
				}
			}
		}
		if len(left) > 0 {
			w.t.Errorf("%v have nothing to do with #%d: %+v", left, old.Number, claims)
		}
	}
}

// claim is what one component of an open incident counted by when a tick matched new checks.
type claim struct {
	component              string
	active, outage, manual bool
	recent                 bool // the incident
}

func (w *night) claims(s snapshot, n int, cfg domain.CorrelationSettings) (list []claim) {
	inc, now := s.incidents[n], w.clk.Now()
	within := func(at *time.Time, seconds int64) bool {
		return at != nil && now.Sub(*at) <= time.Duration(seconds)*time.Second
	}
	// The tick first brings impacts up to date with the incident's own checks.
	var attached []domain.Check
	for _, c := range s.checks {
		if c.IncidentID != nil && *c.IncidentID == inc.ID {
			attached = append(attached, c)
		}
	}
	impacts := domain.CheckImpacts(attached)
	components := slices.Clone(inc.Components)
	for id := range impacts { // where somebody moved a check to
		if !slices.ContainsFunc(components, func(ic domain.IncidentComponent) bool { return ic.ComponentID == id }) {
			components = append(components, domain.IncidentComponent{ComponentID: id})
		}
	}
	for _, ic := range components {
		was := ic.EffectiveImpact()
		ic.Impact = impacts[ic.ComponentID]
		list = append(list, claim{
			component: ic.ComponentID, manual: ic.ManualImpact != nil, recent: within(&inc.OpenedAt, cfg.GroupSeconds),
			active: ic.RecoveredAt == nil || within(ic.RecoveredAt, cfg.ReopenSeconds) || ic.EffectiveImpact() != domain.ImpactNone,
			outage: was == domain.ImpactOutage || ic.EffectiveImpact() == domain.ImpactOutage || within(ic.OutageEndedAt, cfg.ReopenSeconds),
		})
	}
	return list
}

func (c claim) covers(deps map[string][]string, id string) bool {
	up, down := domain.Upstream(deps, id), domain.Upstream(deps, c.component)
	related := slices.Contains(up, c.component) || slices.Contains(down, id)
	return c.active && (id == c.component || (c.recent || c.outage) && related) ||
		c.recent && slices.ContainsFunc(up, func(id string) bool { return slices.Contains(down, id) })
}

// watch checks that an incident remembers to the moment when each of its outages ended.
func (w *night) watch() {
	if w.outages == nil {
		return
	}
	list, err := w.db.Incidents(w.ctx, store.IncidentFilter{Limit: 1000})
	w.must(err)
	for _, inc := range list {
		for _, ic := range inc.Components {
			key, now := inc.ID+ic.ComponentID, w.clk.Now()
			ended, was := w.outages[key]
			if ic.EffectiveImpact() == domain.ImpactOutage {
				w.outages[key], ended = nil, nil
			} else if was && ended == nil {
				w.outages[key], ended = &now, &now
			}
			if got := ic.OutageEndedAt; (got == nil) != (ended == nil) || got != nil && !got.Equal(*ended) {
				moved, err := w.db.CorrectedComponents(w.ctx, inc.ID)
				w.must(err)
				if len(moved) == 0 { // what a check takes along to another component is harder to follow
					w.t.Errorf("#%d: the outage of %s ended at %v, want %v", inc.Number, ic.ComponentID, got, ended)
				}
			}
		}
	}
}

// supports reports whether a check that has counted in an incident is on the component.
func supports(checks []domain.Check, links []domain.IncidentCheck, component string) bool {
	return slices.ContainsFunc(checks, func(c domain.Check) bool {
		return componentID(c) == component && slices.ContainsFunc(links, func(l domain.IncidentCheck) bool { return l.CheckID == c.ID })
	})
}

// returning reports whether every check that opened an incident was in an older one.
func (w *night) returning(root string, checks []domain.Check, opened, older []domain.IncidentCheck) bool {
	for _, link := range opened {
		i := slices.IndexFunc(checks, func(c domain.Check) bool { return c.ID == link.CheckID })
		if componentID(checks[i]) == root && !slices.ContainsFunc(older, func(l domain.IncidentCheck) bool { return l.CheckID == link.CheckID }) {
			return false
		}
	}
	return true
}

// resolved checks that the tick only resolved incidents it was free to.
func (w *night) resolved(before, after snapshot) {
	w.t.Helper()
	settings, err := w.deps.Settings.Settings(w.ctx)
	w.must(err)
	wait := time.Duration(settings.Correlation.ResolveSeconds) * time.Second
	for i, old := range before.incidents {
		now := after.incidents[len(after.incidents)-len(before.incidents)+i]
		if !old.Status.Open() || now.Status.Open() {
			continue
		}
		if !old.Automatic || old.HoldResolve || old.HasManualImpact() || old.OwnerKind == domain.OwnerUser || before.asked[old.ID] ||
			wait > 0 && (old.StableSince == nil || w.clk.Now().Sub(*old.StableSince) < wait) {
			w.t.Errorf("#%d resolved too soon: %+v", old.Number, old)
		}
	}
}

type snapshot struct {
	seq        int64
	checks     []domain.Check
	incidents  []domain.Incident
	links      [][]domain.IncidentCheck
	components []domain.Component
	asked      map[string]bool // incidents with an open question
}

func (w *night) snapshot() (s snapshot) {
	w.t.Helper()
	var err error
	s.seq, err = w.db.LastEventSeq(w.ctx)
	w.must(err)
	s.checks, err = w.db.Checks(w.ctx, store.CheckFilter{})
	w.must(err)
	s.incidents, err = w.db.Incidents(w.ctx, store.IncidentFilter{Limit: 1000})
	w.must(err)
	questions, err := w.db.OpenQuestions(w.ctx)
	w.must(err)
	s.asked = make(map[string]bool)
	for _, q := range questions {
		s.asked[q.IncidentID] = true
	}
	for _, inc := range s.incidents {
		links, err := w.db.IncidentChecks(w.ctx, inc.ID)
		w.must(err)
		s.links = append(s.links, links)
	}
	s.components, err = w.db.Components(w.ctx)
	w.must(err)
	return s
}

// quiet proves that the wake-up asked for is soon enough: nothing is due before it.
func (w *night) quiet() {
	w.t.Helper()
	next := w.settled
	if next.IsZero() {
		next = w.clk.Now().Add(time.Hour)
	}
	windows, err := w.db.Maintenances(w.ctx, 100, domain.MaintenanceScheduled)
	w.must(err)
	for _, m := range windows {
		if m.StartsAt.Before(next) {
			next = m.StartsAt
		}
	}
	now, before := w.clk.Now(), w.snapshot()
	w.clk.Set(next.Add(-time.Millisecond))
	_, err = w.windows.Tick(w.ctx)
	w.must(err)
	w.tick(0)
	if after := w.snapshot(); !reflect.DeepEqual(before, after) {
		w.t.Fatalf("a change at %s was due before the wake-up at %s\n%+v\n%+v", now, next, before, after)
	}
	w.clk.Set(now)
}

func (w *night) check() {
	w.t.Helper()
	s := w.snapshot()
	now := w.clk.Now()
	cfg, err := w.deps.Settings.Settings(w.ctx)
	w.must(err)
	active, err := w.db.Maintenances(w.ctx, 100, domain.MaintenanceActive)
	w.must(err)
	g := newGraph(s.components)
	covered := func(id string) bool {
		return slices.ContainsFunc(active, func(m domain.Maintenance) bool {
			return slices.ContainsFunc(m.ComponentIDs, func(c string) bool { return c == id || slices.Contains(domain.Upstream(g.deps, id), c) })
		})
	}
	byID, uncleared := map[string]domain.Incident{}, map[string][]string{}
	for i, inc := range s.incidents {
		byID[inc.ID] = inc
		for _, link := range s.links[i] {
			if link.ClearedAt == nil {
				uncleared[link.CheckID] = append(uncleared[link.CheckID], inc.ID)
			}
		}
	}
	firing := map[string]map[string]domain.ComponentStatus{} // incident -> component -> worst
	status := map[string]domain.ComponentStatus{}
	for _, c := range s.checks {
		id := componentID(c)
		if got, want := uncleared[c.ID], c.IncidentID != nil && c.Counts(); (len(got) == 1 && *c.IncidentID == got[0]) != want || len(got) > 1 {
			w.t.Errorf("%s: uncleared in %v, want %v", c.Name, got, want)
		}
		if c.IncidentID != nil {
			if !byID[*c.IncidentID].Status.Open() {
				w.t.Errorf("%s belongs to a resolved incident", c.Name)
			}
			if c.Counts() {
				if firing[*c.IncidentID] == nil {
					firing[*c.IncidentID] = map[string]domain.ComponentStatus{}
				}
				firing[*c.IncidentID][id] = domain.WorstStatus(firing[*c.IncidentID][id], c.EffectiveImpact().Status())
			}
		} else if c.Counts() && covered(id) != (c.SuppressedBy != nil) {
			w.t.Errorf("%s: in maintenance %v, suppressed by %v", c.Name, covered(id), c.SuppressedBy)
		}
		var last *time.Time
		if c.LastIncidentID != nil {
			last = byID[*c.LastIncidentID].ResolvedAt
		}
		at, ok := c.DueAt(cfg.Correlation, last)
		if !ok || at.After(now) {
			continue
		}
		status[id] = domain.WorstStatus(status[id], c.EffectiveImpact().Status())
		if c.IncidentID == nil && (id != "" || cfg.Correlation.Unmapped != "ignore") {
			w.t.Errorf("%s is due but has no incident", c.Name)
		}
	}
	for _, inc := range s.incidents {
		if !inc.Status.Open() {
			continue
		}
		about := map[string]bool{}
		for _, c := range s.checks {
			// One that a person takes off its component stays where it was.
			if c.IncidentID != nil && *c.IncidentID == inc.ID && c.ComponentID == nil && !c.Configured {
				_, kind, _ := strings.Cut(c.ExternalKey, ":")
				about[c.SourceID+" "+kind] = true
			}
		}
		if len(about) > 1 && len(inc.Components) == 0 {
			w.t.Errorf("#%d is about %v", inc.Number, about)
		}
		live := firing[inc.ID]
		if inc.Automatic && (len(live) > 0) != (inc.StableSince == nil) {
			w.t.Errorf("#%d: stable since %v with %v firing", inc.Number, inc.StableSince, live)
		}
		if inc.Automatic && len(live) == 0 && inc.OwnerKind != domain.OwnerUser && !inc.HoldResolve && !s.asked[inc.ID] && !inc.HasManualImpact() &&
			!inc.StableSince.Add(time.Duration(cfg.Correlation.ResolveSeconds)*time.Second).After(now) {
			w.t.Errorf("#%d is open without a reason", inc.Number)
		}
		if floor := domain.SeverityFor(inc.Components, g.components); !inc.Severity.AtLeast(floor) {
			w.t.Errorf("#%d is %s, below %s", inc.Number, inc.Severity, floor)
		}
		for _, ic := range inc.Components {
			worst, ok := live[ic.ComponentID]
			if ok && (ic.RecoveredAt != nil || worst != ic.Impact.Status()) {
				w.t.Errorf("#%d: %+v, but a check reports %s", inc.Number, ic, worst)
			}
			if !ok && (ic.Impact != domain.ImpactNone || (ic.ManualImpact == nil) != (ic.RecoveredAt != nil)) {
				w.t.Errorf("#%d: %+v has no firing check", inc.Number, ic)
			}
			if ic.ManualImpact != nil {
				status[ic.ComponentID] = domain.WorstStatus(status[ic.ComponentID], ic.ManualImpact.Status())
			}
			delete(live, ic.ComponentID)
		}
		delete(live, "")
		if len(live) > 0 {
			w.t.Errorf("#%d doesn't list %v", inc.Number, live)
		}
	}
	for _, c := range s.components {
		want := domain.WorstStatus(status[c.ID])
		if covered(c.ID) {
			want = domain.StatusMaintenance
		}
		if c.Status != want {
			w.t.Errorf("%s is %s, want %s", c.Name, c.Status, want)
		}
	}
	if w.t.Failed() {
		w.t.FailNow()
	}
}
