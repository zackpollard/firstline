package correlate

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// Signals and edits can arrive while other groups commit. Lock only the
// checks about to change and ignore repeat observations of the same state.
func (p *pass) confirm(ctx context.Context, checks []domain.Check) error {
	if len(checks) == 0 {
		return nil
	}
	ids := make([]string, len(checks))
	expected := make(map[string]domain.Check, len(checks))
	for i, c := range checks {
		ids[i], expected[c.ID] = c.ID, c
	}
	current, err := p.d.Store.LockCorrelationChecks(ctx, ids)
	if err != nil {
		return err
	}
	if len(current) != len(checks) {
		return domain.ErrConflict
	}
	for _, c := range current {
		before := expected[c.ID]
		if before.Name != c.Name || before.State != c.State || before.StateSince != c.StateSince ||
			before.Muted != c.Muted || before.EffectiveImpact() != c.EffectiveImpact() ||
			before.Grace(p.settings) != c.Grace(p.settings) || !equal(before.BadSince, c.BadSince) ||
			!equal(before.ComponentID, c.ComponentID) || !equal(before.IncidentID, c.IncidentID) ||
			!equal(before.LastIncidentID, c.LastIncidentID) || !equal(before.SuppressedBy, c.SuppressedBy) ||
			!equal(before.SuppressedUntil, c.SuppressedUntil) {
			return domain.ErrConflict
		}
	}
	return nil
}

func equal[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}
