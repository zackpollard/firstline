package responder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestMessagesArriveInOrderAndOnce(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.say(inc.ID, "said before anyone was on it")
		h.settled()
		said := h.engine.said()
		if len(said) != 2 {
			t.Fatalf("heard %q, want the brief and one message", said)
		}
		wantContains(t, said[0], "You're the responder for incident")
		wantContains(t, said[1], "They say:\nsaid before anyone was on it", "[message msg_")

		h.say(inc.ID, "one")
		h.say(inc.ID, "two")
		h.settled()
		h.settled()
		said = h.engine.said()
		if len(said) != 2 {
			t.Fatalf("heard %q, want two messages once", said)
		}
		wantContains(t, said[0], "one")
		wantContains(t, said[1], "two")
	})
}

func TestMessagesReachATurnInProgress(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, release := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		h.say(inc.ID, "stop the import first")
		h.tick()
		h.tick()
		within(t, "the message to arrive", func() bool { h.engine.mu.Lock(); defer h.engine.mu.Unlock(); return len(h.engine.heard) == 2 })
		if m := h.messages(inc.ID, domain.MessageHuman)[0]; m.DeliveredAt != nil {
			t.Error("marked as delivered before the turn succeeded")
		}
		close(release)
		h.service.Wait()
		if m := h.messages(inc.ID, domain.MessageHuman)[0]; m.DeliveredAt == nil {
			t.Error("not marked as delivered")
		}
		h.settled()
		if n := len(h.engine.turns()); n != 1 {
			t.Errorf("got %d turns, want 1", n)
		}
	})
}

func TestAMessageTheEngineMissedStartsAnotherTurn(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.set(func(_ context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
			m := <-inbox
			return engines.TurnResult{SessionID: s.SessionID, Consumed: []string{m.ID}}, nil
		})
		h.say(inc.ID, "left in the inbox")
		h.settled()
		h.engine.set(nil)
		h.settled()
		wantContains(t, h.engine.said()[0], "left in the inbox")
	})
}

// An engine that claims success without reading anything would otherwise be started
// again forever.
func TestAnEngineThatReadsNothingHasFailed(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.set(func(_ context.Context, s engines.Session, _ <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
			return engines.TurnResult{SessionID: s.SessionID}, nil
		})
		h.settled()
		if run := h.wantStatus(inc.ID, domain.RunQueued); run.Failures != 1 {
			t.Errorf("got %d failures, want 1", run.Failures)
		}
	})
}

func TestAFailedTurnIsTriedAgainTwice(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.failing(engines.Failed(engines.FailureOverloaded, "Anthropic's API is having problems."))
		for i, wait := range []time.Duration{firstRetry, secondRetry} {
			h.settled()
			run := h.wantStatus(inc.ID, domain.RunQueued)
			if run.Failures != i+1 || run.Attempt != i+1 || !run.NextAt.Equal(h.clock.Now().Add(wait)) {
				t.Fatalf("after failure %d: %+v", i+1, run)
			}
			if notes := h.messages(inc.ID, domain.MessageNote); len(notes) != i+1 || notes[0].DeliveredAt != nil {
				t.Fatalf("lost an undelivered restart note: %+v", notes)
			}
			if m := h.messages(inc.ID, domain.MessageBrief)[0]; m.DeliveredAt != nil {
				t.Fatal("the brief counts as delivered after a failed turn")
			}
			if next := h.tick(); !next.Equal(*run.NextAt) {
				t.Errorf("the next tick is at %s, want %s", next, run.NextAt)
			}
			if n := len(h.engine.turns()); n != i+1 {
				t.Fatalf("got %d turns before the wait was over", n)
			}
			h.clock.Advance(wait)
		}
		if len(h.pager.pages) != 0 {
			t.Fatalf("paged %+v while still trying", h.pager.pages)
		}
		h.settled()
		h.settled()
		run := h.wantStatus(inc.ID, domain.RunHandedOver)
		pages := h.pager.sent(domain.ReasonHandover)
		if len(pages) != 1 {
			t.Fatalf("got %d pages, want 1", len(pages))
		}
		wantContains(t, pages[0].Text, "failed three times", "Anthropic's API is having problems.")
		wantContains(t, run.Error, "failed three times")
		h.clock.Advance(time.Hour)
		h.settled()
		if n := len(h.engine.turns()); n != 3 {
			t.Errorf("got %d turns, want 3", n)
		}
	})
}

// What Firstline stores with a request's arguments is long, and mustn't push them out of the list.
func TestARetryListsARequestsOwnArguments(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		run := h.run(inc.ID)
		args, _ := json.Marshal(map[string]string{"_request": strings.Repeat("Header X: y\n", 40), "_version": "v1", "job": "photo-42"})
		must(t, h.store.InsertToolCall(h.ctx, &domain.ToolCall{IncidentID: &inc.ID, RunID: &run.ID, Actor: domain.AgentActor(run.ID), Tool: "request_retry", Class: domain.ClassOperate, Args: args, Decision: domain.EffectAllow, Status: domain.CallSucceeded}))
		note, err := h.service.restartNote(h.ctx, run)
		must(t, err)
		wantContains(t, note.Body, `request_retry {"job":"photo-42"} ->`)
	})
}

func TestARetryRepeatsMessagesAndListsToolCalls(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		run := h.run(inc.ID)
		h.engine.said()
		h.clock.Advance(time.Minute)
		h.toolCall(run, "docker_ps", domain.ClassRead, domain.CallSucceeded)

		h.clock.Advance(time.Minute)
		h.say(inc.ID, "try a restart")
		h.engine.set(func(_ context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
			h.toolCall(run, "docker_restart", domain.ClassOperate, domain.CallSucceeded)
			return h.engine.take(s, inbox), errBoom
		})
		h.settled()
		h.engine.set(nil)
		h.engine.said()
		h.clock.Advance(firstRetry)
		h.settled()
		said := h.engine.said()
		if len(said) != 2 {
			t.Fatalf("heard %q, want a note and the message again", said)
		}
		notes := h.messages(inc.ID, domain.MessageNote)
		if len(notes) != 1 || notes[0].DeliveredAt == nil || *notes[0].RunID != run.ID {
			t.Fatalf("restart note: %+v", notes)
		}
		wantContains(t, said[0], "[message "+notes[0].ID, "cut short", "docker_restart", `{"container":"web"}`, "succeeded: it worked", `<untrusted source="your earlier tool calls">`)
		wantContains(t, said[1], "try a restart", "[message "+h.messages(inc.ID, domain.MessageHuman)[0].ID)
		if run := h.wantStatus(inc.ID, domain.RunWaiting); run.Failures != 0 || run.Attempt != 1 || run.Error != "" {
			t.Errorf("success didn't clear the failure: %+v", run)
		}
		sessions := h.engine.turns()
		if sessions[0].Recap != "" || sessions[2].Recap == "" {
			t.Error("the recap belongs to every turn but the first")
		}
		if sessions[2].SessionID != run.SessionID {
			t.Error("the retry changed the session")
		}
	})
}

func TestSomeFailuresHandOverAtOnce(t *testing.T) {
	for kind, atOnce := range map[engines.FailureKind]bool{
		engines.FailurePlanLimit: true, engines.FailureSignedOut: true, engines.FailureNotInstalled: true, engines.FailureModel: true,
		engines.FailureOverloaded: false, engines.FailureContext: false, engines.FailureHung: false, engines.FailureOther: false,
	} {
		t.Run(string(kind), func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				inc := h.incident()
				h.engine.failing(engines.Failed(kind, "It broke."))
				h.settled()
				want, pages := domain.RunQueued, 0
				if atOnce {
					want, pages = domain.RunHandedOver, 1
				}
				h.wantStatus(inc.ID, want)
				if n := len(h.pager.sent(domain.ReasonHandover)); n != pages {
					t.Errorf("got %d pages, want %d", n, pages)
				}
			})
		})
	}
}

func TestAConversationTheEngineCantContinueStartsFresh(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.failing(engines.Failed(engines.FailureContext, "The conversation grew too long for the model."))
		before := h.service
		h.settled()
		h.clock.Advance(firstRetry)
		h.engine.set(nil)
		before.Wait()
		h.settled()
		h.wantStatus(inc.ID, domain.RunWaiting)
		turns := h.engine.turns()
		if turns[0].SessionID == turns[1].SessionID || turns[1].SessionID == "" || turns[1].Recap == "" {
			t.Errorf("got sessions %q and %q, recap %q", turns[0].SessionID, turns[1].SessionID, turns[1].Recap)
		}
	})
}

func TestAPanicIsAFailedTurn(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.set(func(context.Context, engines.Session, <-chan domain.Message, engines.Sink) (engines.TurnResult, error) {
			panic("broken engine")
		})
		h.settled()
		h.wantStatus(inc.ID, domain.RunQueued)
	})
}

// Handing over and paging commit together: if the page can't be raised, the run
// goes on existing and the next tick tries again.
func TestHandingOverAndItsPageCommitTogether(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxCostUSD = 1 })
		h.usage(inc.ID, 0, 2)
		h.say(inc.ID, "keep going")
		h.pager.fail = errBoom
		if _, err := h.service.Tick(h.ctx); err == nil {
			t.Fatal("the tick hid the pager's error")
		}
		h.service.Wait()
		h.wantStatus(inc.ID, domain.RunWaiting)
		if n := len(h.engine.turns()); n != 1 {
			t.Errorf("got %d turns: a run over its limit went on working", n)
		}
		h.pager.fail = nil
		h.tick()
		h.wantStatus(inc.ID, domain.RunHandedOver)
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Errorf("got %d pages, want 1", n)
		}
	})
}

func TestAWorkingRunNobodyIsWorkingOnWasInterrupted(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		h.restart()
		h.wantStatus(inc.ID, domain.RunWorking) // the old process recorded nothing
		h.tick()
		run := h.wantStatus(inc.ID, domain.RunQueued)
		if run.Failures != 1 || run.Attempt != 1 {
			t.Errorf("got %+v", run)
		}
		for range maxFailures {
			h.clock.Advance(secondRetry)
			h.tick()
			<-started
			h.restart()
			h.tick()
		}
		h.wantStatus(inc.ID, domain.RunHandedOver)
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Errorf("got %d pages, want 1", n)
		}
	})
}

// Two leaders at once: the old one's turn ends after the new one took over.
func TestAResultFromAnEarlierAttemptIsIgnored(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, release := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		old := h.service
		h.service = New(old.d)
		h.tick()
		h.wantStatus(inc.ID, domain.RunQueued)
		close(release)
		old.Wait()
		run := h.wantStatus(inc.ID, domain.RunQueued)
		if run.Turns != 0 || run.Failures != 1 {
			t.Errorf("the old turn was recorded: %+v", run)
		}
		if m := h.messages(inc.ID, domain.MessageBrief)[0]; m.DeliveredAt != nil {
			t.Error("the old turn marked the brief as delivered")
		}
	})
}

func TestLimitsHandOver(t *testing.T) {
	cases := map[string]struct {
		set   func(*domain.ResponderSettings)
		spend func(h *harness, inc domain.Incident)
		want  string
	}{
		"cost": {
			set:   func(s *domain.ResponderSettings) { s.MaxCostUSD = 5 },
			spend: func(h *harness, inc domain.Incident) { h.usage(inc.ID, 0, 5.1) },
			want:  "It has cost $5.10, and the limit is $5.00.",
		},
		"time": {
			set:   func(s *domain.ResponderSettings) { s.MaxMinutes = 10 },
			spend: func(h *harness, inc domain.Incident) { h.usage(inc.ID, 10*time.Minute, 0) },
			want:  "It has worked on this for 10 minutes",
		},
		"actions": {
			set: func(s *domain.ResponderSettings) { s.MaxActions = 2 },
			spend: func(h *harness, inc domain.Incident) {
				h.toolCall(h.run(inc.ID), "docker_restart", domain.ClassOperate, domain.CallSucceeded)
				h.toolCall(h.run(inc.ID), "write_file", domain.ClassWrite, domain.CallFailed)
			},
			want: "It has taken 2 actions",
		},
		"first action refused": {
			set: func(s *domain.ResponderSettings) { s.MaxActions = 0 },
			spend: func(h *harness, inc domain.Incident) {
				h.toolCall(h.run(inc.ID), "docker_restart", domain.ClassOperate, domain.CallDenied)
			},
			want: "action limit is zero",
		},
		"no actions allowed": {
			set: func(s *domain.ResponderSettings) { s.MaxActions = 0 },
			spend: func(h *harness, inc domain.Incident) {
				h.toolCall(h.run(inc.ID), "docker_restart", domain.ClassOperate, domain.CallSucceeded)
			},
			want: "It has taken 1 action,",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				h.settings.set(func(s *domain.Settings) { c.set(&s.Responder) })
				inc := h.incident()
				h.settled()
				h.tick()
				h.wantStatus(inc.ID, domain.RunWaiting)
				c.spend(h, inc)
				h.tick()
				h.wantStatus(inc.ID, domain.RunHandedOver)
				pages := h.pager.sent(domain.ReasonHandover)
				if len(pages) != 1 {
					t.Fatalf("got %d pages, want 1", len(pages))
				}
				wantContains(t, pages[0].Text, c.want)
			})
		})
	}
}

func TestWhatDoesntCountTowardsLimits(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxActions, s.Responder.MaxCostUSD = 1, 0 })
		inc := h.incident()
		h.settled()
		run := h.run(inc.ID)
		h.toolCall(run, "docker_logs", domain.ClassRead, domain.CallSucceeded)
		h.toolCall(run, "post_update", domain.ClassPlatform, domain.CallSucceeded)
		h.toolCall(run, "docker_restart", domain.ClassOperate, domain.CallDenied)
		h.toolCall(run, "docker_restart", domain.ClassOperate, domain.CallApproved)
		h.toolCall(run, "docker_restart", domain.ClassOperate, domain.CallRunning)
		h.toolCall(run, "docker_restart", domain.ClassOperate, domain.CallPendingApproval)
		h.usage(inc.ID, 0, 1000)
		h.tick()
		h.wantStatus(inc.ID, domain.RunWaiting)
	})
}

func TestTheTimeLimitStopsATurnInProgress(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxMinutes = 10 })
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		if next := h.tick(); !next.Equal(h.clock.Now().Add(5 * time.Minute)) {
			t.Errorf("the next tick is at %s, want it halfway through", next)
		}
		h.clock.Advance(10 * time.Minute)
		h.tick()
		h.service.Wait()
		run := h.wantStatus(inc.ID, domain.RunHandedOver)
		if run.ActiveMS != (10 * time.Minute).Milliseconds() {
			t.Errorf("recorded %d ms of work", run.ActiveMS)
		}
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Errorf("got %d pages, want 1", n)
		}
	})
}

func TestTheCostLimitStopsATurnInProgress(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxCostUSD = 1 })
		inc := h.incident()
		asked := 0
		h.engine.set(func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
			res := h.engine.take(s, inbox)
			for _, cost := range []float64{0.4, 0.8, 1.2, 1.6} {
				asked++
				res.CostUSD = cost
				if err := sink.(engines.Meter).Used(ctx, res); err != nil {
					return res, err
				}
			}
			return res, nil
		})
		h.settled()
		if asked != 3 {
			t.Errorf("asked %d times, want it to stop at the limit", asked)
		}
		h.tick()
		run := h.wantStatus(inc.ID, domain.RunHandedOver)
		if math.Abs(run.CostUSD-1.2) > 1e-9 {
			t.Errorf("recorded $%v, want each part once", run.CostUSD)
		}
	})
}

// Nobody can be paged, so the run can't be handed over yet. It must stop all the same.
func TestALimitStopsTheEngineEvenWhenPagingFails(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxMinutes = 10 })
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		h.clock.Advance(10 * time.Minute)
		h.pager.fail = errBoom
		for range 3 {
			if _, err := h.service.Tick(h.ctx); err == nil {
				t.Error("the tick hid the pager's error")
			}
			h.service.Wait() // returns only if the engine was stopped
		}
		if n := len(h.engine.turns()); n != 1 {
			t.Errorf("got %d turns, want 1", n)
		}
		h.pager.fail = nil
		h.tick()
		h.wantStatus(inc.ID, domain.RunHandedOver)
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Errorf("got %d pages, want 1", n)
		}
	})
}

// Writing down how a turn ended can take a few tries. That isn't work.
func TestTimeStopsWithTheEngine(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	u := usage{since: at}
	var active time.Duration
	save := func(part store.TurnUsage) error { active += part.Active; return nil }
	must(t, u.record(at.Add(30*time.Second), engines.TurnResult{}, save))
	u.stop(at.Add(time.Minute))
	for range 2 {
		at = at.Add(5 * time.Minute)
		if u.running(at) > 30*time.Second {
			t.Errorf("it has run for %s since it was last recorded", u.running(at))
		}
		must(t, u.record(at, engines.TurnResult{}, save))
	}
	if active != time.Minute {
		t.Errorf("recorded %s of work, want a minute", active)
	}
}

func TestUsageIsRecordedOnceEvenWhenSavingFails(t *testing.T) {
	at := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	u := usage{since: at}
	var saved store.TurnUsage
	save := func(part store.TurnUsage) error {
		saved.Active += part.Active
		saved.CostUSD += part.CostUSD
		saved.InputTokens += part.InputTokens
		return nil
	}
	must(t, u.record(at.Add(time.Minute), engines.TurnResult{CostUSD: 1, InputTokens: 10}, save))
	if err := u.record(at.Add(2*time.Minute), engines.TurnResult{CostUSD: 2, InputTokens: 20}, func(store.TurnUsage) error { return errBoom }); err == nil {
		t.Error("the error was lost")
	}
	must(t, u.record(at.Add(3*time.Minute), engines.TurnResult{}, save)) // the tick
	must(t, u.record(at.Add(4*time.Minute), engines.TurnResult{CostUSD: 3, InputTokens: 30}, save))
	must(t, u.record(at.Add(4*time.Minute), engines.TurnResult{CostUSD: 7, InputTokens: 70}, save)) // an estimate that was too high
	must(t, u.record(at.Add(4*time.Minute), engines.TurnResult{CostUSD: 3, InputTokens: 30}, save))
	must(t, u.record(at.Add(5*time.Minute), engines.TurnResult{}, save)) // a panic
	if want := (store.TurnUsage{Active: 5 * time.Minute, CostUSD: 3, InputTokens: 30}); saved != want {
		t.Errorf("recorded %+v, want %+v", saved, want)
	}
}

func TestATurnThatLostItsRunSaysNothing(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.set(func(_ context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
			must(t, New(h.service.d).Stop(h.ctx, domain.System, inc.ID, "stopped elsewhere"))
			err := sink.Text(h.ctx, "I'll restart it.")
			if err == nil {
				t.Error("it could still speak")
			}
			return h.engine.take(s, inbox), err
		})
		h.settled()
		if said := h.messages(inc.ID, domain.MessageText); len(said) != 0 {
			t.Errorf("kept %+v", said)
		}
	})
}

func TestACrashDoesntHideWorkingTime(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxMinutes = 10 })
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		for range 9 {
			h.clock.Advance(time.Minute)
			h.tick()
		}
		h.restart()
		h.tick()
		if run := h.wantStatus(inc.ID, domain.RunQueued); run.ActiveMS != (9 * time.Minute).Milliseconds() {
			t.Fatalf("recorded %d ms, want 9 minutes", run.ActiveMS)
		}
		h.clock.Advance(firstRetry)
		h.tick()
		<-started
		h.clock.Advance(time.Minute)
		h.tick()
		h.wantStatus(inc.ID, domain.RunHandedOver)
	})
}

func TestUsageAddsUpAcrossTurnsAndFailures(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		var fail error
		h.engine.set(func(_ context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
			h.clock.Advance(time.Minute)
			res := h.engine.take(s, inbox)
			res.InputTokens, res.OutputTokens, res.CostUSD = 100, 10, 0.25
			return res, fail
		})
		h.settled()
		h.say(inc.ID, "again")
		fail = errBoom
		h.settled()
		run := h.wantStatus(inc.ID, domain.RunQueued)
		if run.InputTokens != 200 || run.OutputTokens != 20 || run.CostUSD != 0.5 || run.ActiveMS != 120_000 || run.Turns != 1 {
			t.Errorf("got %+v", run)
		}
	})
}

func TestWhatTheAgentSaysIsKeptWithoutSecrets(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.set(func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
			for _, text := range []string{"The log has password=hunter2000 in it.\x00", "  "} {
				if err := sink.Text(ctx, text); err != nil {
					return engines.TurnResult{}, err
				}
			}
			return h.engine.take(s, inbox), nil
		})
		h.settled()
		said := h.messages(inc.ID, domain.MessageText)
		if len(said) != 1 || said[0].Direction != domain.FromAgent || said[0].RunID == nil {
			t.Fatalf("got %+v", said)
		}
		if said[0].Body != "The log has password=[redacted] in it." {
			t.Errorf("kept %q", said[0].Body)
		}
	})
}

// toolCall records a call as the tools package would.
func (h *harness) toolCall(run domain.Run, tool string, class domain.ToolClass, status domain.ToolCallStatus) {
	h.t.Helper()
	h.pager.insertToolCall(run, tool, class, status)
}

func (h *harness) usage(incidentID string, active time.Duration, cost float64) {
	must(h.t, h.store.AddRunUsage(h.ctx, h.run(incidentID).ID, store.TurnUsage{Active: active, CostUSD: cost}))
}

func TestLimitsInTheBriefAndOnceAtHalfway(t *testing.T) {
	for _, tc := range []struct {
		name    string
		active  time.Duration
		cost    float64
		actions int
		want    string
	}{
		{"actions", time.Minute, 1, 2, "2 actions, 9 minutes of work, $3.00"},
		{"time", 5 * time.Minute, 0, 1, "3 actions, 5 minutes of work, $4.00"},
		{"cost", time.Minute, 2, 0, "4 actions, 9 minutes of work, $2.00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				h.settings.set(func(s *domain.Settings) {
					s.Responder.MaxActions, s.Responder.MaxMinutes, s.Responder.MaxCostUSD = 4, 10, 4
				})
				inc := h.incident()
				h.settled()
				wantContains(t, h.messages(inc.ID, domain.MessageBrief)[0].Body, "4 actions, 10 minutes of work, $4.00")
				h.usage(inc.ID, tc.active, tc.cost)
				for range tc.actions {
					h.toolCall(h.run(inc.ID), "docker_restart", domain.ClassOperate, domain.CallSucceeded)
				}
				h.settled()
				h.restart()
				h.settled()
				notes := h.messages(inc.ID, domain.MessageNote)
				if len(notes) != 1 || notes[0].DeliveredAt == nil || strings.Contains(notes[0].Body, "\n") {
					t.Fatal(notes)
				}
				wantContains(t, notes[0].Body, tc.want)
			})
		})
	}
}

// The agent does what it's told and resolves the incident, which ends its run before the
// turn is recorded. If the incident comes back, the next run mustn't be told to do it again.
func TestWhatAnEndedRunHeardIsntSaidToTheNext(t *testing.T) {
	ends := map[string]func(h *harness, inc domain.Incident){
		"resolved": func(h *harness, inc domain.Incident) { h.resolve(inc.ID); h.tick() },
		"stopped": func(h *harness, inc domain.Incident) {
			must(h.t, New(h.service.d).Stop(h.ctx, domain.UserActor(h.user.ID), inc.ID, ""))
			h.resolve(inc.ID)
			h.tick()
		},
	}
	for name, end := range ends {
		for _, finishes := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, finishes %v", name, finishes), func(t *testing.T) {
				each(t, func(t *testing.T, h *harness) {
					inc := h.incident()
					h.say(inc.ID, "restart the importer")
					working, ended := make(chan struct{}), make(chan struct{})
					h.engine.set(func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
						res := h.engine.take(s, inbox)
						close(working)
						<-ended
						if finishes {
							return res, nil
						}
						return res, ctx.Err()
					})
					h.tick()
					<-working
					end(h, inc)
					close(ended)
					h.service.Wait()

					h.say(inc.ID, "said when nobody was listening")
					h.clock.Advance(time.Minute)
					h.reopen(inc.ID)
					h.engine.set(nil)
					h.engine.said()
					h.settled()
					said := h.engine.said()
					if len(said) != 2 {
						t.Fatalf("heard %q, want the brief and what's new", said)
					}
					wantContains(t, said[1], "said when nobody was listening")
				})
			})
		}
	}
}

// The page can't be raised at the moment the engine gives up for good. The reason must
// not get lost, and the engine mustn't be started again.
func TestAFailedHandOverIsTriedAgain(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.engine.failing(engines.Failed(engines.FailurePlanLimit, "The Claude plan has reached its usage limit."))
		h.pager.failing(errBoom, "")
		h.tick()
		within(t, "the first try", func() bool { return h.pager.attempts() > 0 })
		h.pager.failing(nil, "")
		h.service.Wait()
		h.wantStatus(inc.ID, domain.RunHandedOver)
		pages := h.pager.sent(domain.ReasonHandover)
		if len(pages) != 1 || len(h.engine.turns()) != 1 {
			t.Fatalf("got pages %+v after %d turns", pages, len(h.engine.turns()))
		}
		wantContains(t, pages[0].Text, "usage limit")
	})
}

// A replica that lost its database has to notice it no longer leads, so the end of a
// turn can't wait for the database forever.
func TestEndingATurnDoesntWaitForAStuckDatabase(t *testing.T) {
	url := storetest.Postgres(t)
	h := newHarness(t, url, "pgx", url)
	started, _ := h.engine.blocking()
	inc := h.incident()
	h.tick()
	<-started
	tx, err := h.pager.db.Begin()
	must(t, err)
	defer tx.Rollback()
	_, err = tx.Exec(`SELECT id FROM responder_runs WHERE incident_id = $1 FOR UPDATE`, inc.ID)
	must(t, err)
	h.lose()
	done := make(chan struct{})
	go func() { h.service.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * settleLimit):
		t.Error("still waiting")
		must(t, tx.Rollback())
		<-done
	}
}

// Acknowledging a page holds the incident and then writes a message that refers to the
// run. Everything else that touches both has to take them in the same order.
func TestTheRunAndTheIncidentNeverDeadlock(t *testing.T) {
	const ack = `SELECT id FROM responder_runs WHERE incident_id = $1 FOR KEY SHARE`
	const end = `WITH q AS (UPDATE questions SET status = 'withdrawn' WHERE incident_id = $1) UPDATE responder_runs SET token_hash = NULL WHERE incident_id = $1`
	for name, c := range map[string]struct {
		holder string // what the other transaction does once it holds the incident
		move   func(h *harness, run domain.Run, questionID string) error
	}{
		"stop": {ack, func(h *harness, run domain.Run, _ string) error {
			return h.service.Stop(h.ctx, domain.UserActor(h.user.ID), run.IncidentID, "")
		}},
		"retry": {ack, func(h *harness, run domain.Run, _ string) error {
			return h.service.retry(h.ctx, run, "s", "It broke.", false)
		}},
		"message": {end, func(h *harness, run domain.Run, _ string) error {
			return h.service.Send(h.ctx, domain.Message{IncidentID: run.IncidentID, Kind: domain.MessageHuman, AuthorID: h.user.ID, Body: "hi"})
		}},
		"answer": {end, func(h *harness, _ domain.Run, questionID string) error {
			err := h.service.Answer(h.ctx, h.user.ID, questionID, "Yes.")
			if errors.Is(err, domain.ErrConflict) {
				return nil // it was withdrawn meanwhile
			}
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			url := storetest.Postgres(t)
			h := newHarness(t, url, "pgx", url)
			started, _ := h.engine.blocking()
			inc := h.incident()
			h.tick()
			<-started
			run := h.run(inc.ID)
			q := domain.Question{IncidentID: inc.ID, RunID: &run.ID, Body: "May I?"}
			must(t, h.store.InsertQuestion(h.ctx, &q))
			other, err := h.pager.db.Begin()
			must(t, err)
			defer other.Rollback()
			_, err = other.Exec(`SELECT id FROM incidents WHERE id = $1 FOR NO KEY UPDATE`, inc.ID)
			must(t, err)
			moved := make(chan error, 1)
			go func() { moved <- c.move(h, run, q.ID) }()
			h.waiting()
			if _, err := other.Exec(c.holder, inc.ID); err != nil {
				t.Errorf("the other transaction failed: %v", err)
			}
			must(t, other.Commit())
			if err := <-moved; err != nil {
				t.Errorf("got %v", err)
			}
		})
	}
}

// Ending a run takes the run and then forgets what it was told.
func TestNewsAndTheEndOfARunNeverDeadlock(t *testing.T) {
	t.Parallel()
	url := storetest.Postgres(t)
	h := newHarness(t, url, "pgx", url)
	started, _ := h.engine.blocking()
	inc := h.incident()
	h.tick()
	<-started
	run := h.run(inc.ID)
	h.join(inc, h.check("late"))
	h.tick() // the burst has begun
	h.clock.Advance(maxSettle)
	other, err := h.pager.db.Begin()
	must(t, err)
	defer other.Rollback()
	_, err = other.Exec(`UPDATE responder_runs SET token_hash = NULL, ended_at = 1 WHERE id = $1`, run.ID)
	must(t, err)
	told := make(chan error, 1)
	go func() {
		told <- moved(h.service.tellChecks(h.ctx, run, inc, &wake{}))
	}()
	h.waiting()
	if _, err := other.Exec(`DELETE FROM cursors WHERE name LIKE '%' || $1 || '%'`, run.ID); err != nil {
		t.Errorf("ending the run failed: %v", err)
	}
	must(t, other.Commit())
	if err := <-told; err != nil {
		t.Errorf("got %v", err)
	}
	if n := len(h.messages(inc.ID, domain.MessageAlert)); n != 0 {
		t.Errorf("a run that had ended got %d messages", n)
	}
}

// waiting returns once a transaction on Postgres is waiting for another.
func (h *harness) waiting() {
	h.t.Helper()
	within(h.t, "a transaction to wait", func() bool {
		waiting := 0
		must(h.t, h.pager.db.QueryRow(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting))
		return waiting > 0
	})
}

// A tool call checks its token and is then recorded, all under the incident's tool-call
// lock. The token mustn't stop working in between.
func TestATokenOutlivesACallBeingRecorded(t *testing.T) {
	url := storetest.Postgres(t)
	h := newHarness(t, url, "pgx", url)
	started, release := h.engine.blocking()
	inc := h.incident()
	h.tick()
	<-started
	err := h.store.Tx(h.ctx, func(ctx context.Context) error {
		if err := h.store.LockToolCalls(ctx, inc.ID); err != nil {
			return err
		}
		close(release)
		h.waiting()
		h.wantStatus(inc.ID, domain.RunWorking)
		return nil
	})
	must(t, err)
	h.service.Wait()
	h.wantStatus(inc.ID, domain.RunWaiting)
}

// The engine can take seconds to go away once its run has ended.
func TestANewRunWaitsForTheOldTurnToBeOver(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.say(inc.ID, "restart the importer")
		working, gone := make(chan struct{}), make(chan struct{})
		leave := sync.OnceFunc(func() { close(gone) })
		defer leave()
		h.engine.set(func(ctx context.Context, s engines.Session, inbox <-chan domain.Message, _ engines.Sink) (engines.TurnResult, error) {
			res := h.engine.take(s, inbox)
			close(working)
			<-gone
			return res, ctx.Err()
		})
		h.tick()
		<-working
		h.engine.set(nil)
		h.engine.said()
		h.resolve(inc.ID)
		h.clock.Advance(time.Minute)
		h.reopen(inc.ID)
		for range 2 {
			if next := h.tick(); next.IsZero() || next.After(h.clock.Now().Add(time.Second)) {
				t.Errorf("the next tick is at %s", next)
			}
		}
		if n := len(h.engine.turns()); n != 1 {
			t.Fatalf("got %d turns while the first wasn't over", n)
		}
		leave()
		h.service.Wait()
		h.settled()
		if said := h.engine.said(); len(said) != 1 || !strings.Contains(said[0], "You're the responder") {
			t.Errorf("heard %q, want only the brief", said)
		}
	})
}

// Claude Code reports what a turn cost only once the agent pauses, so it has to stop by itself.
func TestTheEngineKnowsWhatItMaySpend(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxCostUSD = 5 })
		h.usage(inc.ID, 0, 1.5)
		h.say(inc.ID, "go on")
		h.settled()
		turns := h.engine.turns()
		if turns[0].CostLeftUSD != 0 || turns[1].CostLeftUSD != 3.5 {
			t.Errorf("got $%v without a limit and $%v with one", turns[0].CostLeftUSD, turns[1].CostLeftUSD)
		}
	})
}

func TestIdleFollowupSurvivesRestart(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Paging.UnresolvedMinutes = 0 })
		i := h.incident()
		h.settled()
		follow := h.messages(i.ID, domain.MessageFollowup)
		if len(follow) != 1 || !follow[0].DeliverAfter.Equal(h.clock.Now().Add(15*time.Minute)) {
			t.Fatal(follow)
		}
		h.restart()
		h.clock.Advance(14 * time.Minute)
		h.settled()
		if h.run(i.ID).Turns != 1 {
			t.Fatal("early follow-up")
		}
		h.clock.Advance(time.Minute)
		h.settled()
		h.wantStatus(i.ID, domain.RunHandedOver)
		h.restart()
		h.settled()
		if len(h.pager.sent(domain.ReasonHandover)) != 1 || len(h.messages(i.ID, domain.MessageFollowup)) != 1 {
			t.Fatal("repeated handover or follow-up")
		}
	})
}

// acts records an action that ended just now.
func (h *harness) acts(run domain.Run, change ...func(*domain.ToolCall)) domain.ToolCall {
	h.t.Helper()
	now := h.clock.Now()
	c := domain.ToolCall{IncidentID: &run.IncidentID, RunID: &run.ID, Actor: domain.AgentActor(run.ID), Tool: "docker_restart", Class: domain.ClassOperate, Args: []byte(`{"container":"web"}`),
		Decision: domain.EffectAllow, Status: domain.CallSucceeded, StartedAt: &now, FinishedAt: &now}
	for _, f := range change {
		f(&c)
	}
	must(h.t, h.store.InsertToolCall(h.ctx, &c))
	return c
}

// A responder that restarts something and ends its turn comes back once that had its time. A tool that
// only reports changes says nothing while the restart didn't help, and a quarter of an hour is long.
func TestItComesBackToAnAction(t *testing.T) {
	for _, kind := range []string{"plain", "with a question", "that failed", "that merged a change", "that recovers", "while a person leads", "by that person", "before one that failed", "before one that failed, while a person leads"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				h.settings.set(func(s *domain.Settings) { s.Paging.UnresolvedMinutes = 0 })
				i := h.incident()
				run, err := h.service.Start(h.ctx, domain.UserActor(h.user.ID), i.ID)
				must(t, err)
				h.clock.Advance(time.Minute)
				action := h.acts(*run, func(c *domain.ToolCall) {
					if kind == "that failed" {
						c.Status, c.Ran, c.IsError = domain.CallFailed, domain.RanYes, true
					}
					if kind == "that merged a change" {
						c.Tool, c.Class, c.Args = "propose_change", domain.ClassWrite, []byte(`{"title":"Raise the limit"}`)
					}
					if kind == "by that person" {
						c.RunID, c.Actor = nil, domain.UserActor(h.user.ID)
					}
				})
				another := strings.HasPrefix(kind, "before one that failed")
				if another {
					h.clock.Advance(10 * time.Second)
					h.acts(*run, func(c *domain.ToolCall) { c.Status, c.Ran, c.IsError = domain.CallFailed, domain.RanYes, true })
				}
				led := strings.HasSuffix(kind, "while a person leads") || kind == "by that person"
				if led {
					h.own(i.ID, domain.OwnerUser, h.user.ID)
				}
				if kind == "with a question" {
					must(t, h.store.InsertQuestion(h.ctx, &domain.Question{IncidentID: i.ID, RunID: &run.ID, Body: "Did you change anything?"}))
				}
				h.clock.Advance(20 * time.Second)
				h.settled()
				list := h.messages(i.ID, domain.MessageFollowup)
				due := action.FinishedAt.Add(domain.SettleTime)
				if kind == "by that person" {
					if len(list) != 0 {
						t.Fatalf("they look themselves: %+v", list)
					}
					return
				}
				if kind == "that failed" || kind == "that merged a change" {
					if len(list) != 1 || !list[0].DeliverAfter.Equal(h.clock.Now().Add(15*time.Minute)) {
						t.Fatalf("an error says enough, and nobody knows when a host has a change: %+v", list)
					}
					return
				}
				if len(list) != 1 || !list[0].DeliverAfter.Equal(due) {
					t.Fatalf("it's asked to look at %+v, want %s", list, due)
				}

				// Another turn before that changes nothing.
				h.say(i.ID, "How is it going?")
				h.restart()
				h.settled()
				h.settled()
				if n := len(h.messages(i.ID, domain.MessageFollowup)); n != 1 || h.run(i.ID).Turns != 2 {
					t.Fatalf("%d follow-ups after %d turns", n, h.run(i.ID).Turns)
				}
				h.engine.said()
				if kind == "that recovers" {
					links, err := h.store.IncidentChecks(h.ctx, i.ID)
					must(t, err)
					c, err := h.store.Check(h.ctx, links[0].CheckID)
					must(t, err)
					h.clear(i, c)
					h.tick()
					h.clock.Advance(settle)
					h.settled()
					wantContains(t, strings.Join(h.engine.said(), ""), "Nothing on this incident is firing now.")
					h.clock.Advance(domain.SettleTime)
					h.settled()
					if said := h.engine.said(); len(said) != 0 || len(h.messages(i.ID, domain.MessageFollowup)) != 0 {
						t.Errorf("it heard %q after the recovery", said)
					}
					return
				}
				h.clock.Advance(due.Sub(h.clock.Now()) - time.Second)
				h.settled()
				if said := h.engine.said(); len(said) != 0 {
					t.Fatalf("too early: %q", said)
				}
				h.clock.Advance(time.Second)
				h.settled()
				said := h.engine.said()
				if len(said) != 1 {
					t.Fatalf("it heard %q", said)
				}
				outside, _ := split(said[0])
				wantContains(t, outside, "docker_restart ended two minutes ago, at "+stamp(*action.FinishedAt), "get_checks")
				if strings.Contains(outside, "action_failed") == another {
					t.Errorf("a note is about the last action: %s", outside)
				}

				// From here on it's like any other pause.
				list = h.messages(i.ID, domain.MessageFollowup)
				if kind == "with a question" || led {
					if len(list) != 1 {
						t.Errorf("it's asked again while a person has it: %+v", list)
					}
				} else if len(list) != 2 || !list[1].DeliverAfter.Equal(h.clock.Now().Add(15*time.Minute)) {
					t.Errorf("%+v", list)
				}
			})
		})
	}
}

func TestNoAutomaticFollowupWhileWaitingOrRecovered(t *testing.T) {
	for _, kind := range []string{"question", "approval", "scheduled", "recovered"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				i := h.incident()
				run, err := h.service.Start(h.ctx, domain.UserActor(h.user.ID), i.ID)
				must(t, err)
				switch kind {
				case "question":
					must(t, h.store.InsertQuestion(h.ctx, &domain.Question{IncidentID: i.ID, RunID: &run.ID, Body: "Is this expected?"}))
				case "approval":
					h.pager.insertToolCall(*run, "restart", domain.ClassOperate, domain.CallPendingApproval)
				case "scheduled":
					must(t, h.service.Send(h.ctx, domain.Message{IncidentID: i.ID, Kind: domain.MessageFollowup, Body: "Later", DeliverAfter: h.clock.Now().Add(time.Hour)}))
				case "recovered":
					links, err := h.store.IncidentChecks(h.ctx, i.ID)
					must(t, err)
					c, err := h.store.Check(h.ctx, links[0].CheckID)
					must(t, err)
					h.clear(i, c)
				}
				h.settled()
				h.restart()
				h.clock.Advance(16 * time.Minute)
				h.settled()
				if h.run(i.ID).Turns != 1 || len(h.pager.sent(domain.ReasonHandover)) != 0 {
					t.Fatal(h.run(i.ID))
				}
			})
		})
	}
}

func TestNewWorkResetsIdleHandover(t *testing.T) {
	for _, kind := range []string{"person", "update", "action"} {
		t.Run(kind, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				i := h.incident()
				h.settled()
				switch kind {
				case "action":
					h.pager.insertToolCall(h.run(i.ID), "restart", domain.ClassOperate, domain.CallSucceeded)
				case "update":
					must(t, h.store.InsertUpdate(h.ctx, &domain.Update{IncidentID: &i.ID, Status: "investigating", Body: "The database is still restarting.", Actor: domain.AgentActor(h.run(i.ID).ID)}))
				default:
					h.say(i.ID, "Is it the database?")
				}
				h.clock.Advance(15 * time.Minute)
				h.settled()
				h.wantStatus(i.ID, domain.RunWaiting)
				h.clock.Advance(15 * time.Minute)
				h.settled()
				h.wantStatus(i.ID, domain.RunHandedOver)
			})
		})
	}
}

// Every model ends its turn with a few words about where things stand.
func TestNarrationIsNoProgress(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		i := h.incident()
		turn := 0
		h.engine.set(func(ctx context.Context, s engines.Session, in <-chan domain.Message, sink engines.Sink) (engines.TurnResult, error) {
			turn++
			return h.engine.take(s, in), sink.Text(ctx, fmt.Sprintf("Look %d: nothing has changed.", turn))
		})
		h.settled()
		h.clock.Advance(15 * time.Minute)
		h.settled()
		h.wantStatus(i.ID, domain.RunHandedOver)
		if len(h.pager.sent(domain.ReasonHandover)) != 1 {
			t.Fatal("nobody was told")
		}
	})
}

func TestNewsDoesNotPutOffIdleHandover(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		i := h.incident()
		h.settled()
		h.clock.Advance(10 * time.Minute)
		h.join(i, h.check("flapping"))
		h.clock.Advance(settle)
		h.tick()
		h.settled()
		if run := h.wantStatus(i.ID, domain.RunWaiting); run.Turns != 2 {
			t.Fatalf("%d turns, want one for the news", run.Turns)
		}
		h.clock.Advance(5 * time.Minute)
		h.settled()
		h.wantStatus(i.ID, domain.RunHandedOver)
	})
}

func TestNoAutomaticFollowupWhileAPersonLeads(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		i := h.incident()
		h.own(i.ID, domain.OwnerUser, h.user.ID)
		for range 3 {
			h.settled()
			h.clock.Advance(16 * time.Minute)
		}
		if h.run(i.ID).Turns != 1 || len(h.messages(i.ID, domain.MessageFollowup)) != 0 || len(h.pager.sent(domain.ReasonHandover)) != 0 {
			t.Fatal(h.run(i.ID), h.pager.sent(domain.ReasonHandover))
		}
		h.own(i.ID, domain.OwnerNone, "")
		h.settled()
		if h.run(i.ID).Turns != 2 || len(h.messages(i.ID, domain.MessageFollowup)) != 1 {
			t.Fatal("nobody has it once they let go")
		}
	})
}

func TestRestartOutcomeUsesRan(t *testing.T) {
	for ran, want := range map[domain.ToolRan]string{"yes": "The tool returned an error.", "no": "It didn't run.", "unknown": "It may have run"} {
		got := outcome(domain.ToolCall{Status: domain.CallFailed, Ran: ran, Output: "It didn't run."})
		if !strings.HasPrefix(got, "failed: "+want) {
			t.Errorf("%s: %s", ran, got)
		}
	}
	lost := domain.ToolCall{Tool: "run_command", Status: domain.CallFailed, Ran: domain.RanUnknown, Output: "The runner went away."}
	if got := outcome(lost); got != "nobody knows how it ended. It may have run, so check before repeating it. The runner went away." {
		t.Error(got)
	}
}
