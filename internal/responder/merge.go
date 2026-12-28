package responder

import (
	"context"
	"errors"
	"fmt"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Merge runs before the checks move and the questions and approvals are withdrawn.
func (s *Service) Merge(ctx context.Context, a, k domain.Incident, reason string) error {
	db := s.d.Store
	keeper, err := db.LiveRun(ctx, k.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	body, err := s.mergeNews(ctx, a, reason, keeper)
	if err != nil {
		return err
	}
	if err := s.Send(ctx, domain.Message{IncidentID: k.ID, Kind: domain.MessageMerge, RefID: a.ID, Body: body}); err != nil {
		return err
	}
	run, err := db.LiveRun(ctx, a.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if err == nil {
		if err := s.end(ctx, run, ending{to: domain.RunDone, by: domain.System, title: "The responder finished", why: fmt.Sprintf("Merged into #%d", k.Number)}); err != nil {
			return err
		}
		if err := db.DropFollowups(ctx, run.ID, ""); err != nil {
			return err
		}
	}
	n, err := db.WithdrawMergedQuestions(ctx, a.ID)
	if err != nil || n == 0 {
		return err
	}
	return s.d.Publisher.Publish(ctx, core.EventQuestionChanged, a.ID, "", nil)
}

func (s *Service) mergeNews(ctx context.Context, a domain.Incident, reason string, run domain.Run) (string, error) {
	db := s.d.Store
	info := []string{short(a.Title, nameLimit), "Reason: " + short(reason, 1000), "Summary: " + short(a.Summary, 2000)}
	questions, err := db.IncidentQuestions(ctx, a.ID)
	if err != nil {
		return "", err
	}
	for _, q := range questions {
		if q.Status == domain.QuestionOpen {
			info = append(info, "Was asking: "+short(q.Body, 400))
		}
	}
	calls, err := db.PendingApprovals(ctx, a.ID)
	if err != nil {
		return "", err
	}
	for _, c := range calls {
		info = append(info, "Awaiting approval: "+short(c.Tool+" "+c.Reason, 400))
	}
	attempts, err := db.Attempts(ctx, a)
	if err != nil {
		return "", err
	}
	for _, v := range attempts {
		info = append(info, short(v.Text()+" — "+v.Outcome+". "+v.Reason, 600))
	}
	entries, err := db.TimelineTail(ctx, a.ID, 30)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.Kind == domain.TimelineNote || e.Actor.Kind == domain.ActorUser && ownWords(e.Kind) {
			info = append(info, short(e.Title+" "+e.Body, 500))
		}
	}
	checks, err := s.members(ctx, a.ID)
	if err != nil {
		return "", err
	}
	names, err := s.componentNames(ctx)
	if err != nil {
		return "", err
	}
	var list []string
	for _, m := range checks {
		list = append(list, m.line(names))
	}
	// A run with a brief already knows these checks from this message.
	if run.ID != "" {
		_, briefed, err := db.LastRunMessage(ctx, run.ID, domain.MessageBrief)
		if err != nil {
			return "", err
		}
		if briefed {
			told, err := db.ToldChecks(ctx, run.ID)
			if err != nil {
				return "", err
			}
			for _, m := range checks {
				if err := db.TellCheck(ctx, run.ID, m.CheckID, told[m.CheckID], m.mark()); err != nil {
					return "", err
				}
			}
		}
	}
	return lines(fmt.Sprintf("#%d was merged into this incident.", a.Number), quoteList("merged incident", info), quoteList("checks", list)), nil
}

// Separate takes back unread news. A live run may already know about the merge
// from its brief or from the tool that merged the incidents.
func (s *Service) Separate(ctx context.Context, a, k domain.Incident) error {
	if err := s.d.Store.DropMergeNews(ctx, k.ID, a.ID, lookMark); err != nil {
		return err
	}
	run, err := s.d.Store.LiveRun(ctx, k.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.tell(ctx, domain.Message{IncidentID: k.ID, RunID: &run.ID, Kind: domain.MessageNote, RefID: a.ID,
		Body: fmt.Sprintf("A person separated #%d from this incident. Its checks and requests aren't yours any more.", a.Number)})
}
