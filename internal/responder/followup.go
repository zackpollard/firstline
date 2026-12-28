package responder

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// idleMark starts the RefID of a follow-up that Firstline scheduled. The rest is how far
// the run had got by then, so retries and restarts see the same decision.
const idleMark = "idle/"

// lookMark does the same for a look at what an action did, and the action's ID follows.
const lookMark = "look/"

// followUp runs in the transaction that finished the turn. Someone has to come back to an
// incident whose checks still fire, unless a person leads it. The run still looks at what it did
// itself then, because the result of that said so.
func (s *Service) followUp(ctx context.Context, run domain.Run) error {
	inc, err := s.d.Store.Incident(ctx, run.IncidentID)
	if err != nil || over(run, inc) {
		return err
	}
	pending, err := s.d.Store.PendingMessages(ctx, run)
	if err != nil || len(pending) > 0 {
		return err
	}
	checks, err := s.d.Store.FiringIncidentChecks(ctx, run.IncidentID)
	if err != nil || !slices.ContainsFunc(checks, func(c domain.Check) bool { return c.Counts() && c.SuppressedBy == nil }) {
		return err
	}
	led, err := s.hasOwner(ctx, inc)
	if err != nil {
		return err
	}
	if err := s.askToLook(ctx, run, led); err != nil || led {
		return err
	}
	waiting, err := s.d.Store.RunWaitingForReply(ctx, run)
	if err != nil || waiting {
		return err
	}
	return s.followUpOrHandOver(ctx, run)
}

// askToLook comes back to an action once it can be judged. Nothing else may: many checks only report
// what changes, and one that keeps failing doesn't.
func (s *Service) askToLook(ctx context.Context, run domain.Run, onlyOwn bool) error {
	action, err := s.d.Store.Unsettled(ctx, run.IncidentID)
	if err != nil || action == nil || onlyOwn && (action.RunID == nil || *action.RunID != run.ID) {
		return err
	}
	mark := lookMark + action.ID
	sent, ok, err := s.d.Store.LastRunMessage(ctx, run.ID, domain.MessageFollowup)
	if err != nil || ok && sent.RefID == mark {
		return err
	}
	last, err := s.d.Store.LastAction(ctx, run.IncidentID)
	if err != nil {
		return err
	}
	record := "If it didn't, record that with add_note and action_failed. "
	if last == nil || last.ID != action.ID { // which is the one that a note would be about
		record = ""
	}
	from, _ := action.Settles()
	return s.tell(ctx, domain.Message{IncidentID: run.IncidentID, RunID: &run.ID, Kind: domain.MessageFollowup, RefID: mark, DeliverAfter: from,
		Body: action.ActionName("") + " ended two minutes ago, at " + stamp(*action.FinishedAt) + ". See with get_checks what has reported since, and look for yourself whether it helped. " +
			record + "Then take the next step, or ask someone to take over. If it only looked at something, or you've judged it already, end your turn without writing anything."})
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
