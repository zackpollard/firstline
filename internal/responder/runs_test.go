package responder

import (
	"fmt"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

func TestAnAutomaticIncidentGetsOneRun(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		run := h.wantStatus(inc.ID, domain.RunWaiting)
		if run.Turns != 1 || run.Mode != domain.ModeAssist || run.SessionHost != "host-a" || run.TokenHash != nil {
			t.Errorf("got %+v", run)
		}
		brief := h.messages(inc.ID, domain.MessageBrief)
		if len(brief) != 1 || brief[0].DeliveredAt == nil {
			t.Fatalf("got briefs %+v, want one that was delivered", brief)
		}
		h.settled()
		if n := len(h.engine.turns()); n != 1 {
			t.Errorf("got %d turns, want 1: a run with nothing to hear must not work", n)
		}
	})
}

func TestIncidentsThatGetNoRun(t *testing.T) {
	cases := map[string]func(h *harness) domain.Incident{
		"opened by hand": func(h *harness) domain.Incident {
			return h.incident(func(i *domain.Incident) { i.Automatic = false })
		},
		"below the severity": func(h *harness) domain.Incident {
			h.settings.set(func(s *domain.Settings) { s.Responder.MinSeverity = domain.SeverityCritical })
			return h.incident()
		},
		"responder off": func(h *harness) domain.Incident {
			h.settings.set(func(s *domain.Settings) { s.Responder.Enabled = false })
			return h.incident()
		},
		"resolved already": func(h *harness) domain.Incident {
			inc := h.incident()
			h.resolve(inc.ID)
			return inc
		},
	}
	for name, open := range cases {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				inc := open(h)
				h.settled()
				h.clock.Advance(time.Hour)
				h.settled()
				if n := len(h.runs(inc.ID)); n != 0 {
					t.Errorf("got %d runs, want none", n)
				}
				if len(h.pager.pages) != 0 {
					t.Errorf("paged %+v, want nobody", h.pager.pages)
				}
			})
		})
	}
}

func TestRaisedSeverityGetsARun(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MinSeverity = domain.SeverityCritical })
		inc := h.incident()
		h.settled()
		h.change(inc.ID, func(i *domain.Incident) { i.Severity = domain.SeverityCritical })
		h.settled()
		h.wantStatus(inc.ID, domain.RunWaiting)
	})
}

func TestPeopleAreToldOnceWhenNoResponderIsReady(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.engine.status.SignedIn = false
		inc := h.incident()
		h.tick()
		if n := len(h.pager.sent(domain.ReasonUnavailable)); n != 0 {
			t.Fatalf("paged %d times at once; a short hiccup shouldn't wake anyone", n)
		}
		for range 3 {
			h.clock.Advance(unavailableAfter)
			h.tick()
		}
		pages := h.pager.sent(domain.ReasonUnavailable)
		if len(pages) != 1 {
			t.Fatalf("got %d pages, want 1", len(pages))
		}
		wantContains(t, pages[0].Text, "Claude Code isn't signed in")
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 0 {
			t.Errorf("also paged about checks joining, %d times", n)
		}

		h.reopen(inc.ID)
		h.clock.Advance(unavailableAfter)
		h.tick()
		if n := len(h.pager.sent(domain.ReasonUnavailable)); n != 2 {
			t.Errorf("got %d pages after reopening, want 2", n)
		}

		h.engine.status.SignedIn = true
		h.clock.Advance(time.Minute)
		h.settled()
		h.wantStatus(inc.ID, domain.RunWaiting)
	})
}

func TestNobodyIsToldAboutAnIncidentSomeoneOwns(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.engine.status.SignedIn = false
		inc := h.incident()
		h.own(inc.ID, domain.OwnerUser, h.user.ID)
		h.clock.Advance(time.Hour)
		h.tick()
		if len(h.pager.pages) != 0 {
			t.Errorf("paged %+v", h.pager.pages)
		}
	})
}

func TestAStoppedRunStaysStoppedUntilTheIncidentReopens(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		must(t, h.service.Stop(h.ctx, domain.UserActor(h.user.ID), inc.ID, "I've got it"))
		h.clock.Advance(time.Minute)
		h.settled()
		h.wantStatus(inc.ID, domain.RunStopped)

		h.resolve(inc.ID)
		h.clock.Advance(time.Minute)
		h.reopen(inc.ID)
		h.settled()
		if runs := h.runs(inc.ID); len(runs) != 2 || runs[0].Status != domain.RunWaiting {
			t.Fatalf("got runs %+v, want a new one", runs)
		}
		wantContains(t, h.engine.said()[1], "What happened before", "I've got it")
	})
}

// The tick can end a run a moment after the incident reopened, having read it while
// it was still resolved. The incident must not be left without a responder.
func TestARunThatEndedAsDoneNeverBlocksAReopenedIncident(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.resolve(inc.ID)
		h.reopen(inc.ID)
		h.clock.Advance(time.Second)
		must(t, h.store.EndRun(h.ctx, h.run(inc.ID), domain.RunDone, ""))
		h.settled()
		if n := len(h.runs(inc.ID)); n != 2 {
			t.Errorf("got %d runs, want 2", n)
		}
	})
}

func TestOnlySoManyRunsWorkAtOnce(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MaxConcurrent = 2 })
		started, release := h.engine.blocking()
		first, second, third := h.incident(), h.incident(), h.incident()
		h.tick()
		<-started
		<-started
		h.tick()
		h.wantStatus(first.ID, domain.RunWorking)
		h.wantStatus(second.ID, domain.RunWorking)
		h.wantStatus(third.ID, domain.RunQueued)

		release <- struct{}{}
		within(t, "a turn to end", func() bool {
			return h.run(first.ID).Status == domain.RunWaiting || h.run(second.ID).Status == domain.RunWaiting
		})
		h.tick()
		<-started
		h.wantStatus(third.ID, domain.RunWorking)

		// A waiting run with something to hear queues behind the others.
		waiting := first
		if h.run(second.ID).Status == domain.RunWaiting {
			waiting = second
		}
		h.say(waiting.ID, "any news?")
		h.tick()
		h.wantStatus(waiting.ID, domain.RunQueued)
		close(release)
		h.service.Wait()
		h.settled()
		h.wantStatus(waiting.ID, domain.RunWaiting)
	})
}

func TestATokenWorksForOneAttempt(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		old := <-started
		run, err := h.store.RunByTokenHash(h.ctx, id.Hash(old.Token))
		must(t, err)
		if run.IncidentID != inc.ID {
			t.Fatalf("the token belongs to %s", run.IncidentID)
		}

		h.restart()
		h.tick()
		if _, err := h.store.RunByTokenHash(h.ctx, id.Hash(old.Token)); err == nil {
			t.Error("a process left over from the old leader can still call tools")
		}
		h.clock.Advance(firstRetry)
		h.tick()
		fresh := <-started
		if fresh.Token == old.Token || fresh.Attempt != old.Attempt+1 {
			t.Errorf("got attempt %d with the same token: %v", fresh.Attempt, fresh.Token == old.Token)
		}
		if _, err := h.store.RunByTokenHash(h.ctx, id.Hash(fresh.Token)); err != nil {
			t.Errorf("the new token doesn't work: %v", err)
		}
	})
}

func TestResolvingEndsARun(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		run := h.run(inc.ID)
		q := domain.Question{IncidentID: inc.ID, RunID: &run.ID, Body: "Restart it?"}
		must(t, h.store.InsertQuestion(h.ctx, &q))
		outside := domain.Question{IncidentID: inc.ID, Body: "Asked by another agent"}
		must(t, h.store.InsertQuestion(h.ctx, &outside))
		h.resolve(inc.ID)
		h.restart() // the event was missed
		h.tick()
		h.wantStatus(inc.ID, domain.RunDone)
		for _, asked := range []string{q.ID, outside.ID} {
			got, err := h.store.Question(h.ctx, asked)
			must(t, err)
			if got.Status != domain.QuestionWithdrawn {
				t.Errorf("question %q is %s, want withdrawn", got.Body, got.Status)
			}
		}
		if len(h.pager.pages) != 0 {
			t.Errorf("paged %+v", h.pager.pages)
		}
	})
}

// Notes used to stay among what waits for an answer, long after they were out of date.
func TestANoteEndsWithItsIncidentAndAQuietQuestionDoesNot(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		quietly := func(body string, options ...string) domain.Question {
			q := domain.Question{IncidentID: inc.ID, Body: body, Options: options}
			must(t, h.store.InsertQuestion(h.ctx, &q))
			must(t, h.store.QuietQuestion(h.ctx, q.ID))
			return q
		}
		want := func(q domain.Question, status domain.QuestionStatus) {
			t.Helper()
			got, err := h.store.Question(h.ctx, q.ID)
			must(t, err)
			if got.Status != status {
				t.Errorf("%q is %s, want %s", got.Body, got.Status, status)
			}
		}
		note, question, choice := quietly("The disk is 80% full.", domain.Noted), quietly("What filled it?"), quietly("Is it new?", domain.Noted, "No")
		h.tick()
		want(note, domain.QuestionOpen)
		h.resolve(inc.ID)
		h.tick()
		want(note, domain.QuestionWithdrawn)
		want(question, domain.QuestionOpen)
		want(choice, domain.QuestionOpen)

		// One that an older version left open goes too, although its incident is back.
		h.clock.Advance(time.Minute)
		h.reopen(inc.ID)
		_, err := h.pager.db.Exec(fmt.Sprintf(`UPDATE questions SET status='open', answered_at=NULL WHERE id='%s'`, note.ID))
		must(t, err)
		h.tick()
		want(note, domain.QuestionWithdrawn)
	})
}

func TestResolvingEndsATurnInProgress(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		token := (<-started).Token
		h.engine.set(nil) // the review after it would block as well, for as long as one may take
		h.resolve(inc.ID)
		h.tick()
		h.service.Wait() // returns only if the engine was stopped
		h.wantStatus(inc.ID, domain.RunDone)
		if _, err := h.store.RunByTokenHash(h.ctx, id.Hash(token)); err == nil {
			t.Error("its token still works")
		}
	})
}

// Nobody saw the incident while it was resolved. The run from before it must not
// carry on into the new opening.
func TestAQuickReopenStartsAFreshRun(t *testing.T) {
	for name, working := range map[string]bool{"waiting": false, "working": true} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				started := make(chan engines.Session, 1)
				if working {
					started, _ = h.engine.blocking()
				}
				inc := h.incident()
				h.tick()
				if working {
					<-started
				} else {
					h.service.Wait()
				}
				h.clock.Advance(time.Minute)
				h.resolve(inc.ID)
				h.reopen(inc.ID)
				h.engine.set(nil)
				h.settled()
				h.settled() // the new run waits for the old turn to be over
				runs := h.runs(inc.ID)
				if len(runs) != 2 || runs[1].Status != domain.RunDone || runs[0].Status != domain.RunWaiting {
					t.Errorf("got %+v", runs)
				}
			})
		})
	}
}

func TestSeverityLoweredBeforeTheRunStarts(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		h.settings.set(func(s *domain.Settings) { s.Responder.MinSeverity = domain.SeverityMajor })
		inc := h.incident()
		h.engine.onStatus = func() {
			h.engine.onStatus = nil
			h.change(inc.ID, func(i *domain.Incident) { i.Severity = domain.SeverityMinor })
		}
		h.settled()
		if n := len(h.runs(inc.ID)); n != 0 {
			t.Errorf("got %d runs", n)
		}
	})
}

// A person starts the responder and stops it again through another replica while the
// tick is asking the engine how it is. The tick must not put it back.
func TestTheTickDoesntUndoAStopItDidntSee(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		by := domain.UserActor(h.user.ID)
		h.engine.onStatus = func() {
			h.engine.onStatus = nil
			other := New(h.service.d)
			_, err := other.Start(h.ctx, by, inc.ID)
			must(t, err)
			must(t, other.Stop(h.ctx, by, inc.ID, "not this one"))
		}
		h.settled()
		h.wantStatus(inc.ID, domain.RunStopped)
	})
}

func TestTurningTheResponderOffStopsItEverywhere(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		started, _ := h.engine.blocking()
		inc := h.incident()
		h.tick()
		<-started
		h.settings.set(func(s *domain.Settings) { s.Responder.Enabled = false })
		h.tick()
		h.service.Wait()
		h.wantStatus(inc.ID, domain.RunStopped)
		if len(h.pager.pages) != 0 {
			t.Errorf("paged %+v", h.pager.pages)
		}
	})
}

func TestChecksThatJoinAfterTheRunEnded(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		must(t, h.service.Stop(h.ctx, domain.UserActor(h.user.ID), inc.ID, ""))
		h.clock.Advance(time.Minute)
		h.tick()
		if len(h.pager.pages) != 0 {
			t.Fatalf("paged %+v before anything joined", h.pager.pages)
		}

		h.join(inc, h.check("api"))
		h.tick()
		h.restart()
		h.tick()
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Fatalf("got %d pages, want 1", n)
		}

		// Two more within the half hour wait for it to pass, and then share a page.
		h.clock.Advance(10 * time.Minute)
		h.join(inc, h.check("db"))
		h.join(inc, h.check("cache"))
		gone := h.check("blip")
		h.join(inc, gone)
		h.clear(inc, gone)
		if next := h.tick(); !next.Equal(h.clock.Now().Add(20 * time.Minute)) {
			t.Errorf("next tick at %s", next)
		}
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Fatalf("got %d pages within half an hour, want 1", n)
		}
		h.clock.Advance(20 * time.Minute)
		h.tick()
		h.tick()
		pages := h.pager.sent(domain.ReasonHandover)
		if len(pages) != 2 {
			t.Fatalf("got %d pages, want 2", len(pages))
		}
		wantContains(t, pages[1].Text, "2 more checks joined")
	})
}

// Another replica opened or reopened the incident, and its clock is ahead of this one's.
func TestARunStartedOnASlowerClockIsKept(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.change(inc.ID, func(i *domain.Incident) { i.ActiveSince = h.clock.Now().Add(2 * time.Second) })
		for range 3 {
			h.settled()
		}
		h.wantStatus(inc.ID, domain.RunWaiting)
		if n := len(h.engine.turns()); n != 1 {
			t.Errorf("got %d turns, want 1", n)
		}
	})
}

// The incident resolves and reopens in the middle of a tick that has already looked at
// the run. The old conversation must not go to work on the new problem.
func TestAReopenDuringATickDoesntWakeTheOldRun(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		h.clock.Advance(statusFor)
		h.say(inc.ID, "anything new?")
		h.engine.onStatus = func() {
			h.engine.onStatus = nil
			h.resolve(inc.ID)
			h.clock.Advance(time.Second)
			h.reopen(inc.ID)
		}
		h.settled()
		if n := len(h.engine.turns()); n != 1 {
			t.Fatalf("got %d turns, want only the first", n)
		}
		h.settled()
		if runs := h.runs(inc.ID); len(runs) != 2 || runs[0].Status != domain.RunWaiting || runs[1].Status != domain.RunDone {
			t.Errorf("got %+v", runs)
		}
	})
}

func TestAnIncidentWhoseOwnerIsGoneHasNobody(t *testing.T) {
	for name, gone := range map[string]func(h *harness, u domain.User){
		"disabled": func(h *harness, u domain.User) { u.Disabled = true; must(h.t, h.store.PutUser(h.ctx, &u)) },
		"deleted":  func(h *harness, u domain.User) { must(h.t, h.store.DeleteUser(h.ctx, u.ID)) },
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, h *harness) {
				h.engine.status.SignedIn = false
				inc := h.incident()
				h.own(inc.ID, domain.OwnerUser, h.user.ID)
				gone(h, h.user)
				h.clock.Advance(time.Hour)
				h.tick()
				if n := len(h.pager.sent(domain.ReasonUnavailable)); n != 1 {
					t.Errorf("got %d pages, want 1", n)
				}
			})
		})
	}
}

func (h *harness) failingTick() {
	h.t.Helper()
	if _, err := h.service.Tick(h.ctx); err == nil {
		h.t.Error("the tick hid the error")
	}
	h.service.Wait()
}

// An incident that can't be handled is tried again on every tick. The others can't wait for it.
func TestOneIncidentDoesntHoldUpTheOthers(t *testing.T) {
	t.Run("starting turns", func(t *testing.T) {
		each(t, func(t *testing.T, h *harness) {
			stuck := h.incident()
			h.settled()
			h.settings.set(func(s *domain.Settings) { s.Responder.MaxCostUSD = 1 })
			h.usage(stuck.ID, 0, 2)
			h.say(stuck.ID, "keep going")
			h.pager.failing(errBoom, stuck.ID)
			inc := h.incident()
			h.failingTick()
			h.wantStatus(inc.ID, domain.RunWaiting)
		})
	})
	t.Run("no responder", func(t *testing.T) {
		each(t, func(t *testing.T, h *harness) {
			h.engine.status.SignedIn = false
			stuck := h.incident()
			h.incident()
			h.clock.Advance(unavailableAfter)
			h.pager.failing(errBoom, stuck.ID)
			h.failingTick()
			if n := len(h.pager.sent(domain.ReasonUnavailable)); n != 1 {
				t.Errorf("got %d pages, want 1", n)
			}
		})
	})
	t.Run("late checks", func(t *testing.T) {
		each(t, func(t *testing.T, h *harness) {
			stuck, inc := h.incident(), h.incident()
			h.settled()
			for _, i := range []domain.Incident{stuck, inc} {
				must(t, h.service.Stop(h.ctx, domain.UserActor(h.user.ID), i.ID, ""))
			}
			h.clock.Advance(time.Minute)
			h.join(stuck, h.check("late 1"))
			h.join(inc, h.check("late 2"))
			h.pager.failing(errBoom, stuck.ID)
			h.failingTick()
			if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
				t.Errorf("got %d pages, want 1", n)
			}
		})
	})
}

// Another program asked. Nobody can tell its question from one about the new problem,
// and while it's open the incident can't resolve by itself.
func TestAQuestionFromBeforeAReopeningIsWithdrawn(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		before := domain.Question{IncidentID: inc.ID, Body: "Is the old disk still in?"}
		must(t, h.store.InsertQuestion(h.ctx, &before))
		h.clock.Advance(time.Minute)
		h.resolve(inc.ID)
		h.reopen(inc.ID)
		h.clock.Advance(time.Minute)
		after := domain.Question{IncidentID: inc.ID, Body: "Did you swap it?"}
		must(t, h.store.InsertQuestion(h.ctx, &after))
		h.settled()
		for id, want := range map[string]domain.QuestionStatus{before.ID: domain.QuestionWithdrawn, after.ID: domain.QuestionOpen} {
			q, err := h.store.Question(h.ctx, id)
			must(t, err)
			if q.Status != want {
				t.Errorf("%q is %s, want %s", q.Body, q.Status, want)
			}
		}
		h.resolve(inc.ID)
		h.settled()
		if q, err := h.store.Question(h.ctx, after.ID); err != nil || q.Status != domain.QuestionWithdrawn {
			t.Errorf("got %+v, %v after resolving", q, err)
		}
	})
}

func TestCommandLineStop(t *testing.T) {
	each(t, func(t *testing.T, h *harness) {
		inc := h.incident()
		h.settled()
		must(t, h.store.SwitchResponder(h.ctx, true))
		h.settled()
		h.wantStatus(inc.ID, domain.RunStopped)
		if n := len(h.pager.sent(domain.ReasonHandover)); n != 1 {
			t.Fatalf("got %d handover pages", n)
		}
		status, err := h.service.Status(h.ctx)
		must(t, err)
		if status.Ready || status.OffAt == nil {
			t.Fatal(status)
		}
		if _, err := h.service.Start(h.ctx, domain.UserActor(h.user.ID), inc.ID); err == nil {
			t.Fatal("started while off")
		}
		must(t, h.store.SwitchResponder(h.ctx, false))
		h.settled()
		h.wantStatus(inc.ID, domain.RunStopped)
	})
}
