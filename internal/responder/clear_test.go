package responder

import (
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// attached links a check to an incident as well, which the real incident service goes by.
func (h *harness) attached(i domain.Incident) domain.Check {
	h.t.Helper()
	checks, err := h.store.FiringIncidentChecks(h.ctx, i.ID)
	must(h.t, err)
	c := checks[len(checks)-1]
	must(h.t, h.store.LinkCheck(h.ctx, c.ID, i.ID))
	return c
}

// A check that somebody cleared never recovered, so nobody is told that it did.
func TestAClearedCheckIsNoNewsOfARecovery(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		i := h.incident()
		web, api := h.attached(i), h.check("api")
		h.join(i, api)
		h.settled()
		h.engine.said()
		h.clock.Advance(time.Minute)
		_, err := h.merging().ForgetCheck(h.ctx, domain.AgentActor(h.run(i.ID).ID), i.ID, web.ID, "The alarm is gone.")
		must(t, err)
		h.clock.Advance(settle)
		h.settled()
		said := h.engine.said()
		if len(said) != 1 || strings.Contains(said[0], "recovered") {
			t.Fatalf("heard %q", said)
		}
		wantContains(t, said[0], "1 check stopped counting without a recovery. 1 still firing.", "dismissed, or no longer watched, since")

		// Whoever takes over later reads the same.
		members, err := h.service.members(h.ctx, i.ID)
		must(t, err)
		brief, err := h.service.briefChecks(h.ctx, briefing{checks: members, names: map[string]string{}})
		must(t, err)
		wantContains(t, brief, "1 firing, 0 recovered. 1 stopped counting without a recovery.")

		// It fires again. Then it's cleared while the other one recovers.
		h.join(i, web)
		h.clock.Advance(settle)
		h.settled()
		h.engine.said()
		h.clock.Advance(time.Minute)
		_, err = h.merging().ForgetCheck(h.ctx, domain.AgentActor(h.run(i.ID).ID), i.ID, web.ID, "Still gone.")
		must(t, err)
		h.clear(i, api)
		h.clock.Advance(settle)
		h.settled()
		wantContains(t, strings.Join(h.engine.said(), "\n"), "1 check recovered, and 1 stopped counting without a recovery. Nothing on this incident is firing now.")
	})
}

// The review mustn't take a check that somebody cleared for a recovery, or for proof that something
// helped. It makes no difference who that was.
func TestAReviewOfAClearedCheck(t *testing.T) {
	const helps = "it doesn't show that anything helped"
	clears := map[string]func(h *harness, i domain.Incident, c domain.Check) error{
		"by the responder": func(h *harness, i domain.Incident, c domain.Check) error {
			svc, by := h.merging(), domain.AgentActor("run_test")
			if _, err := svc.ForgetCheck(h.ctx, by, i.ID, c.ID, "The alarm is gone."); err != nil {
				return err
			}
			_, err := svc.SetStatus(h.ctx, by, i.ID, core.StatusChange{To: domain.IncidentResolved})
			return err
		},
		"by a person": func(h *harness, i domain.Incident, c domain.Check) error {
			_, err := h.merging().SetStatus(h.ctx, domain.UserActor(h.user.ID), i.ID, core.StatusChange{To: domain.IncidentResolved, ClearChecks: []string{c.ID}})
			return err
		},
	}
	for name, clear := range clears {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				review := func(recovers bool) (string, []domain.Question) {
					i := h.incident()
					c := h.attached(i)
					if recovers {
						api := h.check("api")
						h.join(i, api)
						h.clock.Advance(20 * time.Minute)
						h.clear(i, api)
					}
					at := h.clock.Advance(time.Minute)
					must(t, h.store.InsertToolCall(h.ctx, &domain.ToolCall{IncidentID: &i.ID, Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{}`), Actor: domain.AgentActor("run_test"), StartedAt: &at, FinishedAt: &at, Status: domain.CallSucceeded}))
					h.clock.Advance(time.Minute)
					must(t, clear(h, i, c))
					h.reviews(`{"summary":"The alarm was gone."}`)
					h.settled()
					i, err := h.store.Incident(h.ctx, i.ID)
					must(t, err)
					facts, err := h.service.reviewFacts(h.ctx, i)
					must(t, err)
					questions, err := h.store.IncidentQuestions(h.ctx, i.ID)
					must(t, err)
					return facts.text, questions
				}
				text, questions := review(false)
				wantContains(t, text, "No check recovered, and none has counted since", helps, "unclear. A check left the incident without recovering.", "No source reported a recovery")
				if strings.Contains(text, "Recovered") || strings.Contains(text, ": helped") {
					t.Error(text)
				}
				if len(questions) > 0 {
					t.Errorf("asked what fixed it, though nothing says that anything did: %+v", questions)
				}

				// Something still has to explain the other check.
				text, questions = review(true)
				wantContains(t, text, ". Recovered ", helps)
				if len(questions) != 1 || !strings.Contains(questions[0].Body, "What did?") {
					t.Errorf("asked %+v", questions)
				}
			})
		})
	}
}

// What brought a recovery came before the last check that recovered. Clearing another one hours later
// doesn't move that, and a deployment just before the clear explains nothing.
func TestAReviewSaysWhenItRecovered(t *testing.T) {
	const deploy = "Unrelated deploy"
	for name, test := range map[string]struct {
		happens []string // twenty minutes apart. The web check is there from the start
		says    []string
		never   []string
	}{
		"one recovers, then the other is cleared": {[]string{"api recovers", "deploy", "clear"},
			[]string{"Recovered 20 Dec 12:20:00 UTC, and no check has counted since 20 Dec 13:00:00 UTC."}, []string{deploy}},
		"one is cleared, then the other recovers": {[]string{"clear", "deploy", "api recovers"},
			[]string{"Recovered 20 Dec 13:00:00 UTC, and no check has counted since 20 Dec 13:00:00 UTC.", "## Changes shortly before recovery\n20 Dec 12:40:00 UTC photos: " + deploy}, nil},
		"none recovers": {[]string{"api clear", "deploy", "clear"},
			[]string{"No check recovered, and none has counted since 20 Dec 13:00:00 UTC.", "## Changes shortly before the checks stopped counting\n20 Dec 12:40:00 UTC photos: " + deploy}, []string{"before recovery"}},
		"one had recovered, but failed again": {[]string{"web recovers", "web fires", "api clear", "clear"},
			[]string{"No check recovered, and none has counted since 20 Dec 13:20:00 UTC."}, nil},
		"one had recovered before it opened again": {[]string{"api recovers", "clear", "reopen", "web fires", "clear"},
			[]string{"No check recovered, and none has counted since 20 Dec 13:40:00 UTC."}, nil},
		"one recovers, and then its host changes": {[]string{"api recovers", "runner", "clear"},
			[]string{"Recovered 20 Dec 12:20:00 UTC, and no check has counted since 20 Dec 13:00:00 UTC."}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				svc, by, i := h.merging(), domain.AgentActor("run_test"), h.incident()
				web, api := h.attached(i).ID, h.check("api").ID
				says := func(id string, state domain.CheckState) []domain.Check {
					c, err := h.store.Check(h.ctx, id)
					must(t, err)
					c.State, c.StateSince = state, h.clock.Now()
					must(t, h.store.ObserveCheck(h.ctx, &c))
					return []domain.Check{c}
				}
				_, err := svc.AttachChecks(h.ctx, i.ID, says(api, domain.CheckFiring), "")
				must(t, err)
				for _, what := range test.happens {
					h.clock.Advance(20 * time.Minute)
					var err error
					switch what {
					case "api recovers":
						_, err = svc.ClearChecks(h.ctx, i.ID, says(api, domain.CheckOK))
					case "web recovers":
						_, err = svc.ClearChecks(h.ctx, i.ID, says(web, domain.CheckOK))
					case "web fires":
						_, err = svc.AttachChecks(h.ctx, i.ID, says(web, domain.CheckFiring), "")
					case "api clear":
						_, err = svc.ForgetCheck(h.ctx, by, i.ID, api, "The alarm is gone.")
					case "clear":
						_, err = svc.ForgetCheck(h.ctx, by, i.ID, web, "The alarm is gone.")
					case "reopen":
						_, err = svc.SetStatus(h.ctx, by, i.ID, core.StatusChange{To: domain.IncidentResolved})
						must(t, err)
						_, err = svc.Reopen(h.ctx, domain.System, i.ID, "It's back.")
					case "deploy":
						err = h.store.InsertChange(h.ctx, &domain.Change{Kind: "deploy", Title: deploy, Components: []string{"photos"}, OccurredAt: h.clock.Now()})
					case "runner":
						r := domain.Runner{Name: "atlas", PublicKey: "k"}
						must(t, h.store.CreateRunner(h.ctx, &r))
						h.photos.RunnerID = &r.ID
						err = h.store.PutComponent(h.ctx, &h.photos)
					}
					must(t, err)
				}
				i, err = h.store.Incident(h.ctx, i.ID)
				must(t, err)
				facts, err := h.service.reviewFacts(h.ctx, i)
				must(t, err)
				wantContains(t, facts.text, test.says...)
				for _, text := range test.never {
					if strings.Contains(facts.text, text) {
						t.Errorf("says %q:\n%s", text, facts.text)
					}
				}

				// Whoever takes over later isn't told that Photos recovered.
				brief, err := h.service.briefComponents(h.ctx, briefing{inc: i, components: map[string]domain.Component{h.photos.ID: h.photos}})
				must(t, err)
				wantContains(t, brief, "- Photos (slug photos): no longer affected, though nothing says that it recovered, since ")
			})
		})
	}
}
