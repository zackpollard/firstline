package policy

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// seededKey marks that the question of default rules is settled for this install.
const seededKey = "policy.seeded"

const restartsPerIncident = 3

// DefaultRules are what a new install starts with.
func DefaultRules() []domain.PolicyRule {
	limit := restartsPerIncident
	return []domain.PolicyRule{
		{Name: "Look around and keep records", Classes: []domain.ToolClass{domain.ClassPlatform, domain.ClassRead}, Effect: domain.EffectAllow, Enabled: true},
		{Name: "Restarts, a few times", Classes: []domain.ToolClass{domain.ClassOperate}, Effect: domain.EffectAllow, MaxPerIncident: &limit, Enabled: true},
		{Name: "Changes to data or configuration", Classes: []domain.ToolClass{domain.ClassWrite}, Effect: domain.EffectAsk, Enabled: true,
			Reason: "Anything that changes data or configuration needs a person's approval"},
		{Name: "Arbitrary commands", Classes: []domain.ToolClass{domain.ClassDangerous}, Effect: domain.EffectDeny, Enabled: true,
			Reason: "Arbitrary commands are turned off; an admin can allow specific ones"},
	}
}

// EnsureDefaults writes the default rules only when there has never been a rule. An
// admin who deletes them all doesn't get them back on the next start.
func (e *Engine) EnsureDefaults(ctx context.Context) error {
	return e.store.Tx(ctx, func(ctx context.Context) error {
		first, err := e.store.ClaimOnce(ctx, seededKey)
		if err != nil || !first {
			return err
		}
		rules, err := e.store.PolicyRules(ctx)
		if err != nil || len(rules) > 0 {
			return err
		}
		return e.store.ReplacePolicyRules(ctx, DefaultRules())
	})
}
