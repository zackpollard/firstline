package paging

import (
	"context"
	"errors"
	"fmt"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Merge runs after questions and approvals have been withdrawn. The keeper's own tick handles
// severity and reminders, including earlier acknowledgements. Call what it returns once the keeper
// has the source's components, since those decide whom to page.
func (s *Service) Merge(ctx context.Context, source, keeper domain.Incident) (func(context.Context) error, error) {
	p, err := s.d.Store.LatestPage(ctx, source.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil
	}
	if err != nil || !p.Status.Live() && p.Status != domain.PageExhausted {
		return nil, err
	}
	if err := s.cancel(ctx, p, fmt.Sprintf("Merged into #%d", keeper.Number)); err != nil {
		return nil, err
	}
	if p.CreatedAt.Before(source.ActiveSince) {
		return nil, nil
	}
	var requests []core.PageRequest
	for _, r := range p.Reasons {
		switch r.Kind {
		case domain.ReasonRequested, domain.ReasonHandover, domain.ReasonUnavailable:
			requests = append(requests, core.PageRequest{
				IncidentID: keeper.ID, Kind: r.Kind, Urgent: p.Urgency == domain.UrgencyUrgent,
				Text: fmt.Sprintf("From #%d %s: %s", source.Number, source.Title, asks(r)),
			})
		}
	}
	if len(requests) == 0 {
		return nil, nil
	}
	return func(ctx context.Context) error {
		if err := s.replace(ctx, keeper); err != nil {
			return err
		}
		for _, req := range requests {
			if _, err := s.Page(ctx, domain.System, req); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// An answer to an earlier delivery can't acknowledge a new request or severity. An unsent
// page can take it on unless the merge changed whom to page.
func (s *Service) replace(ctx context.Context, keeper domain.Incident) error {
	p, err := s.d.Store.LatestPage(ctx, keeper.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil || !p.Status.Live() {
		return err
	}
	if reason, err := s.cancellationReason(ctx, keeper, p); err != nil {
		return err
	} else if reason != "" {
		return s.cancel(ctx, p, reason)
	}
	sent, err := s.d.Store.PageDeliveries(ctx, p.ID)
	if err != nil {
		return err
	}
	if len(sent) == 0 {
		policy, err := s.d.Store.IncidentPolicyID(ctx, keeper.ID)
		if err != nil || policy == p.PolicyID || policy != nil && p.PolicyID != nil && *policy == *p.PolicyID {
			return err
		}
	}
	// raise takes over the reasons and urgency of an exhausted page.
	return s.endPage(ctx, p, domain.PageExhausted, "")
}
