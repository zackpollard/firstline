package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
)

// A runner that's merely offline may come back. Check its last advertised
// tools without connecting to it or to any tool server.
func (s *Service) changedTool(ctx context.Context, call domain.ToolCall) error {
	if isExternal(call.Tool) {
		return s.sameServer(ctx, call)
	}
	if isRequest(call.Tool) || domain.IsWebTool(call.Tool) {
		_, err := s.recall(ctx, call)
		return err
	}
	if call.RunnerID == nil {
		if isRepository(call.Tool) {
			return s.sameRepository(ctx, call)
		}
		if s.isPlatform(call.Tool) {
			return nil
		}
		if call.Tool == findKey {
			return s.sameStore(ctx, call)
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
			if err := s.sameScript(ctx, call, spec, r); err != nil {
				return err
			}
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
	if !slices.ContainsFunc(p.Reasons, func(r domain.PageReason) bool {
		return r.Kind == domain.ReasonApproval && r.RefID == call.ID
	}) {
		return nil
	}
	settled, err := s.Store.PageRequestsSettled(ctx, p)
	if err != nil || !settled {
		return err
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

func (s *Service) sameScript(ctx context.Context, call domain.ToolCall, spec domain.ToolSpec, runner domain.Runner) error {
	if !domain.IsCommand(call.Tool) && !strings.HasPrefix(call.Tool, scriptPrefix) {
		return s.sameList(ctx, call, runner)
	}
	v, err := s.Store.CallServerVersion(ctx, call.ID)
	if err != nil {
		return err
	}
	if !domain.IsCommand(call.Tool) {
		if v != spec.ScriptRevision {
			return refused("the script changed")
		}
		return nil
	}
	if v == "" || v != call.RunnerVersion(spec.ScriptRevision) {
		return refused("the command, runner session or host settings changed")
	}
	if call.Tool != "run_command" {
		return nil
	}
	a, err := runnerproto.Builtins[call.Tool].Arguments(call.Args)
	if err != nil {
		return err
	}
	if !a.HasSecrets() {
		return nil
	}
	if s.Requests == nil || !spec.CommandSecrets {
		return refused("the runner doesn't take secrets any more")
	}
	return asRefused(s.Requests.CommandUnchanged(ctx, runner.Name, a))
}

func (s *Service) WithdrawMerged(ctx context.Context, source, keeper domain.Incident) error {
	calls, err := s.Store.PendingApprovals(ctx, source.ID)
	if err != nil {
		return err
	}
	for _, c := range calls {
		if _, err := s.drop(ctx, c, domain.CallCancelled, fmt.Sprintf("Merged into #%d", keeper.Number)); err != nil {
			return err
		}
	}
	return nil
}
