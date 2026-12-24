package store_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestPracticeRuns(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		is := func(inc domain.Incident, want bool) {
			t.Helper()
			runs, err := s.PracticeRuns(t.Context(), inc.ID)
			o.must(err)
			if got := runs.Last(inc.ID); got != want {
				t.Errorf("practice is %v, want %v", got, want)
			}
		}
		inc, _ := o.start(o.app)
		is(inc, false)
		o.says(inc, domain.TimelineTool, `{"practice":true}`)
		o.says(inc, domain.TimelineNote, `{"name":"\"practice\":true"}`)
		is(inc, false)
		o.says(inc, domain.TimelineNote, `{"toolCallId":"tcl_1","practice":true}`)
		is(inc, true)
		o.says(inc, domain.TimelineNote, `{"practice":false}`)
		is(inc, false)
		o.says(inc, domain.TimelineAnswer, `{"practice":true}`)
		is(inc, true)
		other, _ := o.start(o.app)
		is(other, false)
	})
}

// What was staged once can happen for real minutes later, in the same incident.
func TestEachOpeningIsPracticeOrNot(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, _ := o.start(o.app)
		first := clk.Now()
		next := func() time.Time { return clk.Advance(time.Minute) }
		is := func(whole bool, want ...bool) {
			t.Helper()
			runs, err := s.PracticeRuns(t.Context(), inc.ID, "inc_unknown")
			o.must(err)
			for n, want := range want {
				if at := first.Add(time.Duration(n) * time.Hour); runs.At(inc.ID, at) != want {
					t.Errorf("practice at opening %d is %v", n+1, !want)
				}
			}
			if runs.Last(inc.ID) != want[len(want)-1] || runs.Whole(inc.ID) != whole {
				t.Errorf("practice is %v, and all of it %v", runs.Last(inc.ID), runs.Whole(inc.ID))
			}
			if runs.At("inc_unknown", first) || runs.Whole("inc_unknown") {
				t.Error("nobody said anything about the other one")
			}
		}
		reopens := func() {
			clk.Advance(first.Add(time.Hour).Sub(clk.Now()))
			o.says(inc, domain.TimelineReopened, `{"from":"resolved"}`)
		}
		next()
		o.says(inc, domain.TimelineNote, `{"practice":true}`)
		is(true, true)
		reopens()
		is(false, true, false)

		// The question about the first time was still open, and gets its answer now.
		next()
		about, err := json.Marshal(first.Add(30 * time.Minute))
		o.must(err)
		o.says(inc, domain.TimelineNote, `{"practice":false}`)
		o.says(inc, domain.TimelineAnswer, `{"practice":true,"about":`+string(about)+`}`)
		is(false, true, false)
		o.says(inc, domain.TimelineAnswer, `{"practice":true}`)
		is(true, true, true)
	})
}

// Whoever approves the same thing later should know that it was staged when it worked.
func TestWhatWorkedInAPracticeRun(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		o := newOutages(t, s, clk)
		inc, checks := o.start(o.app)
		c := o.act(inc)
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		clk.Advance(time.Minute)
		o.says(inc, domain.TimelineNote, `{"practice":true}`)
		inc.Status = domain.IncidentResolved
		o.must(s.UpdateIncident(t.Context(), &inc))
		clk.Advance(time.Hour)

		next, _ := o.start(o.app)
		again := c
		again.IncidentID = &next.ID
		tried, err := s.Tried(t.Context(), again)
		o.must(err)
		if want := "Tried before: " + c.StartedAt.UTC().Format("2 Jan 2006 15:04 UTC") + ", helped in a practice run (#1)"; store.TriedBefore(tried) != want {
			t.Errorf("got %q, want %q", store.TriedBefore(tried), want)
		}
		history, err := s.PreviousAttempts(t.Context(), next)
		o.must(err)
		if want := `restart container: "app": helped in a practice run on 20 Dec 2026 (#1)`; history != want {
			t.Errorf("got %q, want %q", history, want)
		}

		// It happens for real then, and what helped then was no exercise.
		o.says(inc, domain.TimelineReopened, `{}`)
		clk.Advance(time.Minute)
		o.join(inc, checks[0])
		clk.Advance(time.Minute)
		c = o.act(inc)
		clk.Advance(time.Minute)
		o.recover(inc, checks[0])
		clk.Advance(time.Hour)
		tried, err = s.Tried(t.Context(), again)
		o.must(err)
		if got := store.TriedBefore(tried); strings.Count(got, "practice") != 1 || !strings.HasPrefix(got, "Tried before: "+c.StartedAt.UTC().Format("2 Jan 2006 15:04 UTC")+", helped (#1)") {
			t.Errorf("got %q", got)
		}
		text, err := s.ExperienceText(t.Context(), "app", store.Experience{Lines: []store.ExperienceLine{
			{IncidentID: inc.ID, Number: 1, Text: "Staged.", Added: inc.OpenedAt.Add(2 * time.Minute)}, {IncidentID: inc.ID, Number: 1, Text: "Real.", Added: clk.Now()}}})
		o.must(err)
		if !strings.Contains(text, "#1 (a practice run, pinned=false): Staged.") || !strings.Contains(text, "#1 (pinned=false): Real.") {
			t.Errorf("got %q", text)
		}
	})
}

func TestWhoSaidIt(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		o := newOutages(t, s, clk)
		inc, _ := o.start(o.app)
		other, _ := o.start(o.app)
		const words = "This is only a drill."
		says := func(incidentID string, by domain.Actor, kind domain.TimelineKind, title string) {
			o.must(s.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: incidentID, Kind: kind, Actor: by, Title: title, Body: "Hello! " + words}))
		}
		since := clk.Now()
		ada := domain.UserActor(o.user.ID)
		says(inc.ID, domain.AgentActor("run"), domain.TimelineNote, "Note")
		says(inc.ID, domain.Actor{Kind: domain.ActorToken, ID: "tok_1"}, domain.TimelineMessage, "Message to the responder")
		says(inc.ID, domain.System, domain.TimelineAlert, "Check is firing")
		says(inc.ID, ada, domain.TimelineApproval, "Approved run_command") // with the terms, which others wrote
		says(inc.ID, ada, domain.TimelineComponent, "Component added")
		says(other.ID, ada, domain.TimelineMessage, "Message to the responder")
		if who, err := s.WhoSaid(ctx, inc.ID, words, since); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal("no person said it here:", who, err)
		}
		for _, kind := range []domain.TimelineKind{domain.TimelineMessage, domain.TimelineAnswer, domain.TimelineNote, domain.TimelineResolved, domain.TimelineApproval} {
			inc, _ := o.start(o.app)
			says(inc.ID, ada, kind, "Rejected run_command")
			if who, err := s.WhoSaid(ctx, inc.ID, words, since); err != nil || who.Name != "Ada" {
				t.Errorf("%s: %+v %v", kind, who, err)
			}
		}
		gone, _ := o.start(o.app)
		says(gone.ID, domain.UserActor("usr_gone"), domain.TimelineMessage, "Message to the responder")
		if who, err := s.WhoSaid(ctx, gone.ID, words, since); err != nil || who.Name == "" {
			t.Errorf("%+v %v", who, err)
		}

		// It opened again after they had said so.
		clk.Advance(time.Hour)
		since = clk.Now()
		about, err := json.Marshal(map[string]any{"about": since.Add(-time.Minute)})
		o.must(err)
		o.must(s.AppendTimeline(ctx, &domain.TimelineEntry{IncidentID: gone.ID, Kind: domain.TimelineAnswer, Actor: ada, Title: "Answered the responder's question", Body: words, Data: about}))
		if who, err := s.WhoSaid(ctx, gone.ID, words, since); !errors.Is(err, domain.ErrNotFound) {
			t.Error("that was about the time before:", who, err)
		}
		says(gone.ID, ada, domain.TimelineReopened, "Incident reopened")
		if _, err := s.WhoSaid(ctx, gone.ID, words, since); err != nil {
			t.Error("they opened it again with those words:", err)
		}
	})
}
