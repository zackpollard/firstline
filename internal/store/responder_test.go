package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// queuedRun is a new run on an incident of its own.
func queuedRun(t *testing.T, s *store.Store) domain.Run {
	t.Helper()
	inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor}
	if err := s.CreateIncident(context.Background(), &inc); err != nil {
		t.Fatal(err)
	}
	run := domain.Run{IncidentID: inc.ID, Engine: "e", Model: "m", Mode: domain.ModeAssist, Status: domain.RunQueued, SessionID: "s1"}
	if err := s.CreateRun(context.Background(), &run); err != nil {
		t.Fatal(err)
	}
	return run
}

// Every move of a run names the state it was read in, so whoever comes second
// changes nothing.
func TestRunsOnlyMoveFromTheStateTheyWereReadIn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ctx := context.Background()
		queued := queuedRun(t, s)
		if err := s.ClaimRun(ctx, queued, "token"); err != nil {
			t.Fatal(err)
		}
		run := queued
		run.Status = domain.RunWorking
		stale, earlier := run, queued
		stale.Attempt = 1
		earlier.Turns = -1
		for name, err := range map[string]error{
			"claim it twice":            s.ClaimRun(ctx, queued, "other"),
			"claim a working run":       s.ClaimRun(ctx, run, "other"),
			"finish an earlier turn":    s.FinishTurn(ctx, earlier, "s", "h"),
			"park it":                   s.ParkRun(ctx, run.ID),
			"queue it":                  s.QueueRun(ctx, run.ID),
			"finish another attempt":    s.FinishTurn(ctx, stale, "s", "h"),
			"retry another attempt":     s.RetryTurn(ctx, stale, "s", "p", time.Now()),
			"end it as another attempt": s.EndRun(ctx, stale, domain.RunDone, ""),
			"end it as queued":          s.EndRun(ctx, queued, domain.RunDone, ""),
		} {
			if !errors.Is(err, domain.ErrConflict) {
				t.Errorf("%s: got %v, want a conflict", name, err)
			}
		}
		if err := s.EndRun(ctx, run, domain.RunStopped, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishTurn(ctx, run, "s", "h"); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("a turn finished on a stopped run: %v", err)
		}
	})
}

// Another leader claimed the run and finished a turn since it was read. The run is
// waiting again, but what it was waiting for has been delivered.
func TestAClaimFromBeforeTheLastTurnFails(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ctx := context.Background()
		queued := queuedRun(t, s)
		working := queued
		working.Status = domain.RunWorking
		if err := errors.Join(s.ClaimRun(ctx, queued, "a"), s.FinishTurn(ctx, working, "s", "h")); err != nil {
			t.Fatal(err)
		}
		stale := queued
		stale.Status = domain.RunWaiting
		if err := s.ClaimRun(ctx, stale, "b"); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("got %v", err)
		}
	})
}

func TestEndingARunForgetsWhatOnlyItNeeds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ctx := context.Background()
		run, other := queuedRun(t, s), queuedRun(t, s)
		for _, r := range []domain.Run{run, other} {
			if err := errors.Join(s.ClaimRun(ctx, r, "token "+r.ID), s.PutTranscript(ctx, r.ID, "token "+r.ID, "{}"), s.TellCheck(ctx, r.ID, "chk_1", 0, 2)); err != nil {
				t.Fatal(err)
			}
		}
		run.Status = domain.RunWorking
		if err := s.EndRun(ctx, run, domain.RunDone, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.PutTranscript(ctx, run.ID, "token "+run.ID, "{}"); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("a turn that outlived its run saved its conversation: %v", err)
		}
		if err := s.PutTranscript(ctx, other.ID, "an older token", "{}"); !errors.Is(err, domain.ErrConflict) {
			t.Errorf("an older attempt saved its conversation: %v", err)
		}
		for r, want := range map[string]int{run.ID: 0, other.ID: 1} {
			told, err := s.ToldChecks(ctx, r)
			saved, err2 := s.Transcript(ctx, r)
			if err := errors.Join(err, err2); err != nil {
				t.Fatal(err)
			}
			if len(told) != want || (saved != "") != (want == 1) {
				t.Errorf("run %s: told %v, transcript %q", r, told, saved)
			}
		}
	})
}

// Two leaders may tell a run about the same change. Only one may succeed.
func TestAChangeIsToldOnce(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		ctx := context.Background()
		run := queuedRun(t, s)
		steps := []struct {
			from, to int64
			conflict bool
		}{{0, 10, false}, {0, 10, true}, {10, 21, false}, {10, 21, true}, {21, 30, false}}
		for _, step := range steps {
			if err := s.TellCheck(ctx, run.ID, "chk_1", step.from, step.to); errors.Is(err, domain.ErrConflict) != step.conflict || err != nil && !step.conflict {
				t.Errorf("from %d to %d: %v", step.from, step.to, err)
			}
		}
	})
}

func TestSimilarIncidents(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := context.Background()
		src := domain.Source{Kind: domain.SourceKuma, Name: "kuma", Enabled: true}
		photos, mail := domain.Component{Slug: "photos", Name: "Photos"}, domain.Component{Slug: "mail", Name: "Mail"}
		if err := errors.Join(s.CreateSource(ctx, &src, "h"), s.PutComponent(ctx, &photos), s.PutComponent(ctx, &mail)); err != nil {
			t.Fatal(err)
		}
		check := domain.Check{SourceID: src.ID, ExternalKey: "1", Name: "web"}
		if err := s.CreateCheck(ctx, &check); err != nil {
			t.Fatal(err)
		}
		open := func(title string, status domain.IncidentStatus, c domain.Component, withCheck bool) string {
			inc := domain.Incident{Title: title, Status: status, Severity: domain.SeverityMinor, Components: []domain.IncidentComponent{{ComponentID: c.ID, Impact: domain.ImpactOutage, AddedAt: clk.Now()}}}
			if err := s.CreateIncident(ctx, &inc); err != nil {
				t.Fatal(err)
			}
			if withCheck {
				if err := s.JoinIncidentCheck(ctx, inc.ID, check.ID); err != nil {
					t.Fatal(err)
				}
			}
			return inc.ID
		}
		open("same check", domain.IncidentResolved, photos, true)
		open("older, same component", domain.IncidentResolved, photos, false)
		open("newer, same component", domain.IncidentResolved, photos, false)
		open("unrelated", domain.IncidentResolved, mail, false)
		open("still open", domain.IncidentInvestigating, photos, false)
		current := open("current", domain.IncidentTriggered, photos, true)
		list, err := s.SimilarIncidents(ctx, current, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 2 || list[0].Title != "newer, same component" || list[1].Title != "same check" {
			t.Errorf("got %+v", list)
		}
	})
}

func TestNotesStayWithTheirRun(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		run := queuedRun(t, s)
		for _, kind := range []domain.MessageKind{domain.MessageBrief, domain.MessageNote} {
			clk.Advance(time.Second)
			m := domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Direction: domain.ToAgent, Kind: kind, RefID: "restart", Body: "test"}
			if err := s.InsertMessage(ctx, &m); err != nil {
				t.Fatal(err)
			}
		}
		end, err := s.LastTurnEnd(ctx, run)
		if err != nil || end == nil || !end.Equal(clk.Now()) {
			t.Fatal(end, err)
		}
		pending, err := s.PendingMessages(ctx, run)
		if err != nil || len(pending) != 2 || pending[0].Kind != domain.MessageNote {
			t.Fatal(pending, err)
		}
		run.ID = "another"
		if pending, err := s.PendingMessages(ctx, run); err != nil || len(pending) != 0 {
			t.Fatal(pending, err)
		}
	})
}
