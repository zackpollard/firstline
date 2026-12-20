package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// A runner that's merely offline may come back. Check its last advertised
// tools without connecting to it or to any tool server.
func (s *Service) changedTool(ctx context.Context, call domain.ToolCall) error {
	if isExternal(call.Tool) {
		return s.sameServer(ctx, call)
	}
	if call.RunnerID == nil {
		if s.isPlatform(call.Tool) {
			return nil
		}
		return refused("the runner was deleted")
	}
	r, err := s.Store.Runner(ctx, *call.RunnerID)
	if errors.Is(err, domain.ErrNotFound) {
		return refused("the runner was deleted")
	}
	if err != nil {
		return err
	}
	if r.RevokedAt != nil {
		return refused("the runner was revoked")
	}
	for _, spec := range r.Tools {
		if spec.Name == call.Tool {
			if spec.Class != call.Class {
				return refused(fmt.Sprintf("the tool's class changed from %s to %s", call.Class, spec.Class))
			}
			return nil
		}
	}
	return refused("the runner no longer offers this tool")
}

func (s *Service) withdraw(ctx context.Context, call domain.ToolCall, why refused) error {
	reason := "The request was withdrawn because " + why.Error() + "."
	name, err := s.drop(ctx, call, domain.CallCancelled, reason)
	if err != nil {
		return err
	}
	if err := s.tell(ctx, call, "", fmt.Sprintf("%s (call %s) wasn't run. %s", name, call.ID, reason), argumentsOf(call)); err != nil {
		return err
	}
	incidentID := deref(call.IncidentID)
	p, err := s.Store.LatestPage(ctx, incidentID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil || !p.Status.Live() && p.Status != domain.PageExhausted {
		return err
	}
	carried := false
	for _, r := range p.Reasons {
		switch r.Kind {
		case domain.ReasonApproval:
			if r.RefID == call.ID {
				carried = true
				continue
			}
			other, err := s.Store.ToolCall(ctx, r.RefID)
			if err != nil || other.Status == domain.CallPendingApproval {
				return err
			}
		case domain.ReasonQuestion:
			q, err := s.Store.Question(ctx, r.RefID)
			if err != nil || q.Status == domain.QuestionOpen {
				return err
			}
		default:
			return nil
		}
	}
	if !carried {
		return nil
	}
	return s.Pager.CancelForIncident(ctx, incidentID, reason)
}

func (s *Service) withdrawGrants(ctx context.Context) error {
	grants, err := s.Store.ToolGrants(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, g := range grants {
		why, err := s.Store.GrantChanged(ctx, g)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if why == "" {
			continue
		}
		err = s.Store.Tx(ctx, func(ctx context.Context) error {
			if err := s.Store.LockToolCalls(ctx, g.IncidentID); err != nil {
				return err
			}
			return s.endGrant(ctx, g, why)
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Service) endGrant(ctx context.Context, g store.ToolGrant, why string) error {
	err := s.Store.DeleteGrant(ctx, g.ID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.Incidents.Note(ctx, domain.System, g.IncidentID, core.TimelineNote{
		Kind: domain.TimelineApproval, Title: "Standing approval for " + domain.Visible(g.Tool) + " ended because " + why,
		Data: map[string]any{"grantId": g.ID, "runnerId": g.RunnerID},
	})
	return err
}
