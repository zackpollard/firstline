package paging

import (
	"context"
	"errors"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// automatic is what an incident is paged for by itself. active is when a person last did something
// about it: whoever is there knows that it's still open.
func automatic(i domain.Incident, pages []domain.Page, cfg domain.PagingSettings, covered bool, active, now time.Time) ([]domain.PageReason, time.Time) {
	threshold := domain.Severity(cfg.OnOpenSeverity)
	if threshold == "auto" {
		threshold = domain.SeverityCritical
		if !covered {
			threshold = domain.SeverityMajor
		}
	}
	severity := threshold.Valid() && i.Severity.AtLeast(threshold)
	unresolved := cfg.UnresolvedMinutes > 0
	for _, p := range pages {
		for _, r := range p.Reasons {
			if p.IncidentID == i.ID && r.At.Before(i.ActiveSince) {
				continue
			}
			if r.Kind == domain.ReasonSeverity && r.Severity.AtLeast(i.Severity) {
				severity = false
			}
			if r.Kind == domain.ReasonUnresolved {
				unresolved = false
			}
		}
	}
	var result []domain.PageReason
	if severity {
		result = append(result, domain.PageReason{Kind: domain.ReasonSeverity, Severity: i.Severity, Text: "The incident is " + string(i.Severity) + ".", At: now})
	}
	if unresolved {
		if active.Before(i.ActiveSince) {
			active = i.ActiveSince
		}
		due := active.Add(time.Duration(cfg.UnresolvedMinutes) * time.Minute)
		if now.Before(due) {
			return result, due
		}
		result = append(result, domain.PageReason{Kind: domain.ReasonUnresolved, Text: "The incident is still open.", At: now})
	}
	return result, time.Time{}
}

func (s *Service) cancellationReason(ctx context.Context, i domain.Incident, p domain.Page) (string, error) {
	if !p.Status.Live() && p.Status != domain.PageExhausted {
		return "", nil
	}
	if !i.Status.Open() || p.CreatedAt.Before(i.ActiveSince) {
		return "The incident was resolved.", nil
	}
	settled, err := s.d.Store.PageRequestsSettled(ctx, p)
	if err != nil || !settled {
		return "", err
	}
	return "All requests on this page have been settled.", nil
}

func (s *Service) openRequest(ctx context.Context, incidentID string, r domain.PageReason) (bool, error) {
	switch r.Kind {
	case domain.ReasonQuestion:
		q, err := s.d.Store.Question(ctx, r.RefID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return q.IncidentID == incidentID && q.Status == domain.QuestionOpen, err
	case domain.ReasonApproval:
		c, err := s.d.Store.ToolCall(ctx, r.RefID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, nil
		}
		return c.IncidentID != nil && *c.IncidentID == incidentID && c.Status == domain.CallPendingApproval, err
	}
	return false, nil
}

func (s *Service) reminders(ctx context.Context, i domain.Incident, pages []domain.Page, delay time.Duration, now time.Time) ([]domain.PageReason, time.Time, error) {
	if delay <= 0 || len(pages) == 0 {
		return nil, time.Time{}, nil
	}
	var next, activity time.Time
	seen := map[string]bool{}
	for _, p := range pages {
		if p.RemindedAt != nil {
			for _, r := range p.Reasons {
				if r.RefID != "" {
					seen[r.RefID] = true
				}
			}
		}
	}
	var reasons []domain.PageReason
	for _, p := range pages {
		if p.Status != domain.PageAcked || p.RemindedAt != nil || p.CreatedAt.Before(i.ActiveSince) {
			continue
		}
		if activity.IsZero() {
			var err error
			activity, err = s.d.Store.LastPagingActivity(ctx, i.ID)
			if err != nil {
				return nil, next, err
			}
		}
		from := *p.AckedAt
		if activity.After(from) {
			from = activity
		}
		due := from.Add(delay)
		if now.Before(due) {
			next = earlier(next, due)
			continue
		}
		before := len(reasons)
		if p.Urgency == domain.UrgencyUrgent && i.Status != domain.IncidentMonitoring {
			reasons = append(reasons, domain.PageReason{Kind: domain.ReasonUnresolved, Text: "The urgent incident is still open.", At: now})
		}
		for _, r := range p.Reasons {
			if r.RefID == "" || seen[r.RefID] {
				continue
			}
			open, err := s.openRequest(ctx, i.ID, r)
			if err != nil {
				return nil, next, err
			}
			if open {
				seen[r.RefID] = true
				r.At = now
				reasons = append(reasons, r)
			}
		}
		if len(reasons) > before {
			old := p
			p.RemindedAt, p.UpdatedAt = &now, now
			if err := s.d.Store.SavePage(ctx, old, p); err != nil {
				return nil, next, err
			}
			if err := s.changed(ctx, p); err != nil {
				return nil, next, err
			}
		}
	}
	return reasons, next, nil
}
