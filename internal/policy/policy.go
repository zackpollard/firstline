// Package policy decides whether a tool call runs, waits for a person, or is refused.
package policy

import (
	"context"
	"log/slog"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store *store.Store
	Clock clock.Clock
	Log   *slog.Logger
}

type Engine struct {
	store *store.Store
	log   *slog.Logger
}

var _ core.Policy = (*Engine)(nil)

func New(d Deps) *Engine { return &Engine{store: d.Store, log: d.Log} }

// Evaluate judges one call. The order matters and is fixed: the rule, its limit,
// observe mode, whether it just failed, then grants. Nothing after the rule can undo a deny.
//
// The limit counts calls already recorded, so it only holds against a racing call
// when the caller evaluates and records in one transaction under LockToolCalls.
func (e *Engine) Evaluate(ctx context.Context, req core.PolicyRequest) (core.PolicyDecision, error) {
	rules, err := e.store.PolicyRules(ctx)
	if err != nil {
		return core.PolicyDecision{}, err
	}
	d, rule := e.byRule(rules, req)
	if d.Effect == domain.EffectAllow && rule != nil && rule.MaxPerIncident != nil && req.Incident != nil {
		ran, err := e.timesRun(ctx, req)
		if err != nil {
			return core.PolicyDecision{}, err
		}
		if ran >= *rule.MaxPerIncident {
			d.Effect, d.Why = domain.EffectAsk, whyLimit(req, ran)
		}
	}
	if d.Effect == domain.EffectAllow && req.Mode == domain.ModeObserve && req.Tool.Class.Acts() {
		d.Effect, d.Why = domain.EffectAsk, whyObserve(req)
	}
	if d.Effect == domain.EffectAllow && req.JustFailed {
		d.Effect, d.Why = domain.EffectAsk, whyFailed
	}
	if d.Effect != domain.EffectAsk || req.Incident == nil {
		return d, nil
	}
	grants, err := e.store.Grants(ctx, req.Incident.ID)
	if err != nil {
		return core.PolicyDecision{}, err
	}
	for _, g := range grants {
		if covers(g, req) {
			valid, err := e.store.GrantCurrent(ctx, g)
			if err != nil {
				return core.PolicyDecision{}, err
			}
			if !valid {
				continue
			}
			d.Effect, d.GrantID, d.Why = domain.EffectAllow, g.ID, whyGrant
			break
		}
	}
	return d, nil
}

// byRule applies the first rule that matches, and the built-in answer when none does.
func (e *Engine) byRule(rules []domain.PolicyRule, req core.PolicyRequest) (core.PolicyDecision, *domain.PolicyRule) {
	for i := range rules {
		rule := &rules[i]
		if !rule.Enabled {
			continue
		}
		if err := rule.Validate(); err != nil {
			// Skipping it could let through what it was meant to stop.
			e.log.Error("a policy rule can't be read, so it denies everything that reaches it", "rule", rule.ID, "error", err)
			return core.PolicyDecision{Effect: domain.EffectDeny, RuleID: rule.ID, Why: whyBroken(*rule)}, nil
		}
		if !matches(*rule, req) {
			continue
		}
		effect := rule.Effect
		if req.Mode == domain.ModeAutonomous && rule.AutonomousEffect != nil {
			effect = *rule.AutonomousEffect
		}
		return core.PolicyDecision{Effect: effect, RuleID: rule.ID, Why: whyRule(*rule, effect, req)}, rule
	}
	if req.Tool.Class == domain.ClassPlatform || req.Tool.Class == domain.ClassRead {
		return core.PolicyDecision{Effect: domain.EffectAllow, Why: whyNoRule(domain.EffectAllow, req)}, nil
	}
	return core.PolicyDecision{Effect: domain.EffectAsk, Why: whyNoRule(domain.EffectAsk, req)}, nil
}

// timesRun counts calls with the same tool, runner and target that ran or are running.
func (e *Engine) timesRun(ctx context.Context, req core.PolicyRequest) (int, error) {
	calls, err := e.store.RanToolArgs(ctx, req.Incident.ID, req.Tool.Name, req.RunnerID, req.CallID)
	if err != nil || req.Tool.TargetArg == "" {
		return len(calls), err
	}
	n := 0
	for _, raw := range calls {
		same, err := SameTarget(raw, req)
		if err != nil {
			return 0, err
		}
		if same {
			n++
		}
	}
	return n, nil
}
