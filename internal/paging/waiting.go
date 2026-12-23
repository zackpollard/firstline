package paging

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// A question from the middle of a fix can wait to see whether that worked. It has no page until then,
// so whatever pages work by is the same as for a question that's asked at that moment.

// lateness is how late the look at a waiting question may come, such as after a restart, and still
// find the same people.
const lateness = 10 * time.Minute

// canWait reports whether a question loses nothing by waiting: nobody has an unanswered page that it
// belongs on, the same people are on call and in hours until everybody's turn has come, and whichever
// replica leads by then knows what to look for. It runs under the incident lock.
func (s *Service) canWait(ctx context.Context, i domain.Incident, r roster, until, now time.Time) (bool, error) {
	if !now.Before(until) {
		return false, nil
	}
	if same, err := s.d.Store.SameVersion(ctx); err != nil || !same {
		return false, err
	}
	last, err := s.d.Store.LatestPage(ctx, i.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return false, err
	}
	var lead *string
	if err == nil && !last.CreatedAt.Before(i.ActiveSince) {
		if last.Status.Live() || last.Status == domain.PageExhausted {
			return false, nil
		}
		if last.Status == domain.PageAcked {
			lead = last.AckedBy
		}
	}
	policyID, err := s.d.Store.IncidentPolicyID(ctx, i.ID)
	if err != nil {
		return false, err
	}
	policy := r.policy(policyID)
	people := r.onCall(policy, lead, now)
	for at := until; !at.After(until.Add(lateness + lasts(policy, lead))); at = at.Add(time.Minute) {
		if !reflect.DeepEqual(people, r.onCall(policy, lead, at)) {
			return false, nil
		}
	}
	return true, nil
}

// lasts is how long a page takes to go through all rounds of a policy, a day at most.
func lasts(p domain.EscalationPolicy, lead *string) time.Duration {
	minutes := 0
	if lead != nil {
		minutes = p.Steps[0].WaitMinutes
	}
	for _, step := range p.Steps {
		minutes += step.WaitMinutes
	}
	return time.Duration(min(minutes*p.Repeat, 24*60)) * time.Minute
}

// look decides about waiting questions whose time has come, or all of them once the incident is
// urgent. If every check has recovered they need no page, like any that's asked after that. It
// reports whether to page for the others, and when to look again.
func (s *Service) look(ctx context.Context, i domain.Incident, cfg domain.PagingSettings, now time.Time) (bool, time.Time, error) {
	var next time.Time
	waiting, err := s.d.Store.WaitingQuestions(ctx, i.ID)
	if err != nil || len(waiting) == 0 {
		return false, next, err
	}
	urgent, err := s.urgent(ctx, i, cfg)
	if err != nil {
		return false, next, err
	}
	recovered, err := s.d.Store.ChecksRecovered(ctx, i.ID)
	if err != nil {
		return false, next, err
	}
	page := false
	for _, q := range waiting {
		switch {
		case !urgent && now.Before(*q.PageAt):
			next = earlier(next, *q.PageAt)
		case !recovered:
			page = true
		default:
			if err := s.d.Store.QuietQuestion(ctx, q.ID); err != nil {
				return false, next, err
			}
			if err := s.d.Publisher.Publish(ctx, core.EventQuestionChanged, i.ID, q.ID, nil); err != nil {
				return false, next, err
			}
		}
	}
	return page, next, nil
}

// take ends the wait of an incident's questions, because somebody hears about it now anyway.
func (s *Service) take(ctx context.Context, i domain.Incident, now time.Time) ([]domain.PageReason, error) {
	waiting, err := s.d.Store.WaitingQuestions(ctx, i.ID)
	if err != nil {
		return nil, err
	}
	var reasons []domain.PageReason
	for _, q := range waiting {
		if err := s.d.Store.PageQuestionAt(ctx, q.ID, nil); err != nil {
			return nil, err
		}
		reasons = append(reasons, domain.PageReason{Kind: domain.ReasonQuestion, Text: redact.Secrets(q.Body), RefID: q.ID, At: now})
	}
	return reasons, nil
}
