package responder

import (
	"context"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// ending says how a run ends.
type ending struct {
	to    domain.RunStatus
	by    domain.Actor
	title string // for the timeline
	why   string
	page  bool // a person has to take over
}

// end ends a run still in the state it was read in, with everything that follows
// from it, and stops its turn. ErrConflict means the run changed since.
func (s *Service) end(ctx context.Context, run domain.Run, e ending) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.hold(ctx, run.IncidentID); err != nil {
			return err
		}
		if e.page && e.to == domain.RunStopped {
			inc, err := s.d.Store.Incident(ctx, run.IncidentID)
			if err != nil {
				return err
			}
			e.page = inc.OwnerKind != domain.OwnerUser && inc.Status.Open()
		}
		problem := ""
		if e.page {
			problem = e.why
		}
		if err := s.d.Store.EndRun(ctx, run, e.to, problem); err != nil {
			return err
		}
		// Nobody is left to hear the answers.
		withdrawn, err := s.d.Store.WithdrawRunQuestions(ctx, run.ID)
		if err != nil {
			return err
		}
		if withdrawn > 0 {
			if err := s.d.Publisher.Publish(ctx, core.EventQuestionChanged, run.IncidentID, "", nil); err != nil {
				return err
			}
		}
		if err := s.note(ctx, e.by, run.IncidentID, e.title, e.why); err != nil {
			return err
		}
		if e.page {
			page := core.PageRequest{IncidentID: run.IncidentID, Kind: domain.ReasonHandover, Text: "The responder has handed over: " + e.why}
			if _, err := s.d.Pager.Page(ctx, domain.AgentActor(run.ID), page); err != nil {
				return err
			}
		}
		s.d.Store.AfterCommit(ctx, func() { s.cancel(run.ID) })
		return s.runChanged(ctx, run)
	})
}

// hold keeps tool calls from being recorded, and the incident from changing, until the
// transaction ends. It comes before any change to a run whose token stops working:
// everyone takes these locks in this order.
func (s *Service) hold(ctx context.Context, incidentID string) error {
	if err := s.d.Store.LockToolCalls(ctx, incidentID); err != nil {
		return err
	}
	return s.d.Store.LockIncident(ctx, incidentID)
}

// handOver gives the incident to people, and pages them in the same transaction.
func (s *Service) handOver(ctx context.Context, run domain.Run, why string) error {
	return s.end(ctx, run, ending{to: domain.RunHandedOver, by: domain.System, title: "The responder handed over", why: why, page: true})
}

// retry queues a run for another attempt after a failed or interrupted turn, or
// hands over when it has failed too often or trying again is pointless.
func (s *Service) retry(ctx context.Context, run domain.Run, sessionID, problem string, fatal bool) error {
	if fatal {
		return s.handOver(ctx, run, problem)
	}
	if run.Failures >= maxFailures {
		return s.handOver(ctx, run, "It failed three times in a row. The last problem: "+problem)
	}
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.hold(ctx, run.IncidentID); err != nil {
			return err
		}
		at := s.d.Clock.Now().Add(retryAfter(run.Failures))
		if err := s.d.Store.RetryTurn(ctx, run, sessionID, problem, at); err != nil {
			return err
		}
		note, err := s.restartNote(ctx, run)
		if err != nil {
			return err
		}
		if err := s.tell(ctx, note); err != nil {
			return err
		}
		if err := s.note(ctx, domain.System, run.IncidentID, "The responder was interrupted and will try again", problem); err != nil {
			return err
		}
		return s.runChanged(ctx, run)
	})
}
