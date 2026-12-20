package responder

import (
	"context"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// idleMark starts the RefID of a follow-up that Firstline scheduled. The rest is how far
// the run had got by then, so retries and restarts see the same decision.
const idleMark = "idle/"

// followUp runs in the transaction that finished the turn. Someone has to come back to an
// incident whose checks still fire, unless a person leads it.
func (s *Service) followUp(ctx context.Context, run domain.Run) error {
	inc, err := s.d.Store.Incident(ctx, run.IncidentID)
	if err != nil || over(run, inc) {
		return err
	}
	led, err := s.hasOwner(ctx, inc)
	if err != nil || led {
		return err
	}
	waiting, err := s.d.Store.RunWaitingForReply(ctx, run)
	if err != nil || waiting {
		return err
	}
	pending, err := s.d.Store.PendingMessages(ctx, run)
	if err != nil || len(pending) > 0 {
		return err
	}
	checks, err := s.d.Store.FiringIncidentChecks(ctx, run.IncidentID)
	if err != nil {
		return err
	}
	for _, check := range checks {
		if check.Counts() && check.SuppressedBy == nil {
			return s.followUpOrHandOver(ctx, run)
		}
	}
	return nil
}

func (s *Service) followUpOrHandOver(ctx context.Context, run domain.Run) error {
	progress, err := s.d.Store.RunProgress(ctx, run)
	if err != nil {
		return err
	}
	last, ok, err := s.d.Store.LastRunMessage(ctx, run.ID, domain.MessageFollowup)
	if err != nil {
		return err
	}
	mark := fmt.Sprintf("%s%d", idleMark, progress)
	if ok && last.RefID == mark {
		return s.handOver(ctx, run, "Checks are still firing, and it stopped twice without acting or telling anyone something new.")
	}
	return s.tell(ctx, domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Kind: domain.MessageFollowup,
		RefID: mark, DeliverAfter: s.d.Clock.Now().Add(15 * time.Minute),
		Body: "Checks were still firing when you stopped. Check again and take the next step or ask someone to take over."})
}
