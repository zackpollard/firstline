package responder

import (
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestChecksThatJoinTogetherAreToldTogether(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.settled()
		if n := len(h.messages(inc.ID, domain.MessageAlert)); n != 0 {
			t.Fatalf("got %d alert messages about checks the brief covered", n)
		}
		h.engine.said()

		h.clock.Advance(time.Minute)
		h.join(inc, h.check("api"))
		if next := h.tick(); !next.Equal(h.clock.Now().Add(settle)) {
			t.Errorf("the next tick is at %s, want once the burst is over", next)
		}
		h.clock.Advance(2 * time.Second)
		h.join(inc, h.check("db"))
		h.tick()
		if n := len(h.messages(inc.ID, domain.MessageAlert)); n != 0 {
			t.Fatal("told in the middle of a burst")
		}
		h.clock.Advance(settle)
		h.settled()
		h.restart()
		h.settled()
		said := h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q, want one message", said)
		}
		wantContains(t, said[0], "2 checks started firing, or got worse,", `<untrusted source="checks">`, "- api: firing since", "- db: firing since", "outage of Photos", "HTTP 502")
	})
}

func TestALongBurstIsntWaitedOut(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.clock.Advance(time.Minute)
		for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
			h.join(inc, h.check(name))
			h.clock.Advance(settle - time.Second)
			h.tick()
		}
		if n := len(h.messages(inc.ID, domain.MessageAlert)); n != 1 {
			t.Errorf("got %d messages, want one by now", n)
		}
	})
}

func TestRecoveriesAreToldOnce(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		api := h.check("api")
		h.join(inc, api)
		h.settled()
		h.engine.said()

		h.clock.Advance(time.Minute)
		h.clear(inc, api)
		h.clock.Advance(settle)
		h.settled()
		said := h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q", said)
		}
		wantContains(t, said[0], "1 check recovered. 1 still firing.", "- api: recovered since")

		// It fires again, and the rest recover.
		h.clock.Advance(time.Minute)
		h.join(inc, api)
		h.clock.Advance(settle)
		h.settled()
		wantContains(t, h.engine.said()[0], "1 check started firing")

		h.clock.Advance(time.Minute)
		checks, err := h.store.IncidentChecks(h.ctx, inc.ID)
		must(t, err)
		for _, ic := range checks {
			c, err := h.store.Check(h.ctx, ic.CheckID)
			must(t, err)
			h.clear(inc, c)
		}
		h.clock.Advance(settle)
		h.restart()
		h.settled()
		h.settled()
		said = h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q, want one message", said)
		}
		wantContains(t, said[0], "2 checks recovered. Nothing on this incident is firing now.")
	})
}

func TestACheckThatFiredAndRecoveredUnseen(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.engine.said()
		h.clock.Advance(time.Minute)
		blip := h.check("blip")
		h.join(inc, blip)
		h.clock.Advance(time.Second)
		h.clear(inc, blip)
		h.clock.Advance(settle)
		h.settled()
		said := h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q", said)
		}
		wantContains(t, said[0], "1 check recovered", "blip")
	})
}

func TestOnlyChangesForTheWorseAreToldAboutACheckThatKeepsFiring(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		api := h.check("api")
		report := func(impact domain.Impact) []string {
			api.ReportedImpact = impact
			must(t, h.store.ObserveCheck(h.ctx, &api))
			h.join(inc, api)
			h.clock.Advance(settle)
			h.settled()
			return h.engine.said()
		}
		report(domain.ImpactDegraded)
		if said := report(domain.ImpactDegraded); len(said) != 0 {
			t.Errorf("heard %q about nothing new", said)
		}
		said := report(domain.ImpactOutage)
		if len(said) != 1 {
			t.Fatalf("heard %q, want that it got worse", said)
		}
		wantContains(t, said[0], "got worse", "- api: firing since", "means outage of Photos")
		if said := report(domain.ImpactDegraded); len(said) != 0 {
			t.Errorf("heard %q when it eased", said)
		}
	})
}

func TestAMark(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	state := func(joined time.Time, cleared *time.Time, impact domain.Impact) int64 {
		return member{domain.IncidentCheck{JoinedAt: joined, ClearedAt: cleared}, domain.Check{ReportedImpact: impact}}.mark()
	}
	later := at.Add(time.Millisecond)
	degraded, outage, cleared := state(at, nil, domain.ImpactDegraded), state(at, nil, domain.ImpactOutage), state(at, &at, domain.ImpactOutage)
	for name, c := range map[string]struct {
		told, now int64
		want      bool
	}{
		"never told":                 {0, degraded, true},
		"the same":                   {outage, outage, false},
		"worse":                      {degraded, outage, true},
		"better":                     {outage, degraded, false},
		"cleared":                    {outage, state(at, &later, domain.ImpactOutage), true},
		"cleared in an instant":      {outage, cleared, true},
		"fires again":                {cleared, state(later, nil, domain.ImpactDegraded), true},
		"fires again in an instant":  {cleared, degraded, true},
		"cleared, and still cleared": {cleared, cleared, false},
	} {
		if got := worthTelling(c.told, c.now); got != c.want {
			t.Errorf("%s: got %v, want %v", name, got, c.want)
		}
	}
}

func TestOwnershipChangesAreTold(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.engine.said()
		h.own(inc.ID, domain.OwnerUser, h.user.ID)
		h.settled()
		h.settled()
		said := h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q, want one message", said)
		}
		wantContains(t, said[0], "A person has taken over this incident", "needs approval first", "Grace Field")

		h.own(inc.ID, domain.OwnerAgent, "")
		h.restart()
		h.settled()
		h.settled()
		said = h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q, want one message", said)
		}
		wantContains(t, said[0], "handed it back to you. You're in assist mode again.", "Grace Field")
	})
}

func TestABriefCoversWhoOwnsTheIncident(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident(func(i *domain.Incident) { i.OwnerKind, i.OwnerID = domain.OwnerUser, h.user.ID })
		h.settled()
		h.settled()
		said := h.engine.said()
		if len(said) != 1 {
			t.Fatalf("heard %q, want only the brief", said)
		}
		wantContains(t, said[0], "Owner: a person is leading.", "Grace Field")
		if run := h.run(inc.ID); run.Mode != domain.ModeObserve {
			t.Errorf("started in %s, want observe", run.Mode)
		}
	})
}

// Each change of a check that flaps moves the time it last changed.
func TestACheckThatKeepsFlappingIsTold(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.engine.said()
		h.clock.Advance(time.Minute)
		c := h.check("api")
		for range 12 {
			h.join(inc, c)
			h.settled()
			h.clock.Advance(settle - 2*time.Second)
			h.clear(inc, c)
			h.settled()
			h.clock.Advance(settle - 2*time.Second)
		}
		if n := len(h.engine.said()); n < 2 || n > 4 {
			t.Errorf("told %d times in 72 seconds, want once in about 20", n)
		}
	})
}
