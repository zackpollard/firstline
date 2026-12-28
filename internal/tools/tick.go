package tools

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Name() string { return "tools" }

func (s *Service) Wakes() []string {
	return []string{core.EventToolCallChanged, core.EventPageChanged, core.EventRunChanged, core.EventIncidentResolved, core.EventIncidentMerged, core.EventRunnerChanged, core.EventSettingsChanged}
}

// Tick settles calls that were lost, looks after approvals, and runs approved calls.
// One call that can't be handled doesn't hold up the others.
func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	var next time.Time
	var errs []error
	errs = append(errs, s.withdrawGrants(ctx), s.settleOrphans(ctx))
	for _, step := range []struct {
		status domain.ToolCallStatus
		handle func(context.Context, domain.ToolCall) (time.Time, error)
	}{
		{domain.CallRunning, s.settle},
		{domain.CallPendingApproval, s.tend},
		{domain.CallApproved, s.start},
	} {
		calls, err := s.Store.ToolCallsByStatus(ctx, step.status)
		if err != nil {
			return next, err
		}
		for _, call := range calls {
			at, err := step.handle(ctx, call)
			if err != nil && !errors.Is(err, domain.ErrConflict) { // a conflict means someone else moved it
				errs = append(errs, fmt.Errorf("call %s: %w", call.ID, err))
			}
			if !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
	}
	errs = append(errs, s.Store.SweepRunnerOutput(ctx))
	return next, errors.Join(errs...)
}

// settle ends a running call whose time is up. It never runs it again: the runner may
// have done it and only the answer got lost.
func (s *Service) settle(ctx context.Context, call domain.ToolCall) (time.Time, error) {
	if call.Tool == propose {
		return s.pollChange(ctx, call)
	}
	if call.DeadlineAt != nil && call.DeadlineAt.After(s.Clock.Now()) {
		return *call.DeadlineAt, nil
	}
	_, _, err := s.finish(ctx, call, lost())
	return time.Time{}, err
}

// tend cancels, dates or expires a call that's waiting for a person.
func (s *Service) tend(ctx context.Context, call domain.ToolCall) (next time.Time, err error) {
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.Store.LockToolCalls(ctx, deref(call.IncidentID)); err != nil {
			return err
		}
		err := s.over(ctx, call)
		var no refused
		if errors.As(err, &no) {
			return s.cancel(ctx, call, no)
		}
		if err != nil {
			return err
		}
		if err := s.changedTool(ctx, call); err != nil {
			if errors.As(err, &no) {
				return s.withdraw(ctx, call, no)
			}
			return err
		}
		if call.ExpiresAt == nil {
			held, err := s.isPageHeld(ctx, deref(call.IncidentID))
			if err != nil || held {
				return err // the clock starts when someone could have seen it
			}
			next = s.Clock.Now().Add(approvalWindow)
			return s.Store.ExpireToolCallAt(ctx, call.ID, next)
		}
		if !s.expired(call) {
			next = *call.ExpiresAt
			return nil
		}
		return s.expire(ctx, call)
	})
	return next, err
}

func (s *Service) isPageHeld(ctx context.Context, incidentID string) (bool, error) {
	pages, err := s.Store.IncidentPages(ctx, incidentID)
	for _, p := range pages {
		if p.Status == domain.PageHeld {
			return true, err
		}
	}
	return false, err
}

// expired reports whether nobody decided on a call in time, or it started too long after somebody
// did. One that started in time may run past it.
func (s *Service) expired(call domain.ToolCall) bool {
	at := s.Clock.Now()
	if call.StartedAt != nil {
		at = *call.StartedAt
	}
	return call.ExpiresAt != nil && !call.ExpiresAt.After(at)
}

// expire ends a pending call nobody decided on, and tells the responder, which is still
// waiting for an answer.
func (s *Service) expire(ctx context.Context, call domain.ToolCall) error {
	name, err := s.drop(ctx, call, domain.CallExpired, "Nobody decided in time, so it wasn't run.")
	if err != nil {
		return err
	}
	return s.tell(ctx, call, "", fmt.Sprintf("Nobody decided on %s (call %s) within %d minutes, so it wasn't run. Ask again if it's still needed.",
		name, call.ID, int(approvalWindow.Minutes())), argumentsOf(call))
}

// cancel ends a pending call that nobody needs any more.
func (s *Service) cancel(ctx context.Context, call domain.ToolCall, why refused) error {
	reason := "It's no longer needed, because " + why.Error() + "."
	if why == incidentResolved || why == incidentReopened {
		reason = incidentEnded
	}
	_, err := s.drop(ctx, call, domain.CallCancelled, reason)
	return err
}

// replace ends a pending call for a tool that has changed, to make way for a new request.
// Whoever made the first may not be the one asking now.
func (s *Service) replace(ctx context.Context, call domain.ToolCall, why refused) error {
	name, err := s.drop(ctx, call, domain.CallCancelled, "A new request took its place, because "+why.Error()+".")
	if err != nil {
		return err
	}
	return s.tell(ctx, call, "", fmt.Sprintf("%s (call %s) wasn't run, because %s. A new request for the same thing has taken its place.", name, call.ID, why), argumentsOf(call))
}

// drop ends a pending call without a decision, and returns the name it goes by.
func (s *Service) drop(ctx context.Context, call domain.ToolCall, status domain.ToolCallStatus, why string) (name string, err error) {
	call.Output = cleanOutput(why)
	if err := s.Store.DropToolCall(ctx, call.ID, status, call.Output); err != nil {
		return "", err
	}
	call.Status = status
	if err := s.changed(ctx, call); err != nil {
		return "", err
	}
	runner, err := s.runnerName(ctx, call)
	if err != nil {
		return "", err
	}
	name = call.ActionName(runner)
	return name, s.note(ctx, domain.System, call, domain.TimelineApproval, "Approval for "+name+" "+string(status), why)
}

// start claims an approved call and runs it in the background for as long as this
// replica leads. Once claimed it's never started again, here or by a later leader.
func (s *Service) start(ctx context.Context, call domain.ToolCall) (time.Time, error) {
	var deadline time.Time
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		spec := domain.ToolSpec{Name: call.Tool, Class: call.Class}
		if strings.HasPrefix(call.Tool, scriptPrefix) && call.RunnerID != nil {
			runner, err := s.Store.Runner(ctx, *call.RunnerID)
			if err != nil && !errors.Is(err, domain.ErrNotFound) {
				return err
			}
			for _, offer := range runner.Tools {
				if offer.Name == call.Tool {
					spec.ScriptTimeoutMS = offer.ScriptTimeoutMS
					break
				}
			}
		}
		now := s.Clock.Now()
		deadline = now.Add(timeLimit(spec))
		if err := s.Store.StartToolCall(ctx, call.ID, now, deadline); err != nil {
			return err
		}
		call.Status, call.Ran, call.StartedAt, call.DeadlineAt = domain.CallRunning, domain.RanUnknown, &now, &deadline
		return s.changed(ctx, call)
	})
	if err != nil {
		return time.Time{}, err
	}
	if call.Tool == propose {
		return s.pollChange(ctx, call)
	}
	go s.runApproved(ctx, call)
	return deadline, nil
}

// runApproved runs exactly the stored call, unless something changed since it was
// approved that means it must not.
func (s *Service) runApproved(ctx context.Context, call domain.ToolCall) {
	defer func() {
		if r := recover(); r != nil {
			s.Log.Error("an approved call panicked", "call", call.ID, "tool", call.Tool, "panic", r, "stack", string(debug.Stack()))
		}
	}()
	p, err := s.stillAllowed(ctx, call)
	var no refused
	switch {
	case errors.As(err, &no):
		_, _, err = s.finish(ctx, call, notRun(no))
	case err == nil:
		_, _, err = s.run(ctx, call, p.tool)
	}
	if err != nil && ctx.Err() == nil {
		s.Log.Error("an approved call couldn't be finished, so it will be settled at its deadline", "call", call.ID, "tool", call.Tool, "error", err)
	}
}
