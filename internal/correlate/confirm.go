package correlate

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// confirm locks the checks a transaction is about to change, and returns
// ErrConflict if any of them no longer looks as it did when the pass decided.
// Signals and edits arrive while other groups commit. The incident's other
// checks are locked too, because the incident service needs them next and
// taking them in a second step can deadlock with ingest.
func (p *pass) confirm(ctx context.Context, incidentID string, checks []domain.Check) error {
	if len(checks) == 0 {
		return nil
	}
	var joining []string
	for _, c := range checks {
		if c.IncidentID == nil {
			joining = append(joining, c.ID)
		}
	}
	locked, err := p.d.Store.IncidentChecksForChange(ctx, incidentID, joining)
	if err != nil {
		return err
	}
	current := make(map[string]domain.Check, len(locked))
	for _, c := range locked {
		current[c.ID] = c
	}
	for _, c := range checks {
		if now, ok := current[c.ID]; !ok || !p.same(c, now) {
			return domain.ErrConflict
		}
	}
	return nil
}

// same ignores what a repeated signal changes, such as the summary.
func (p *pass) same(a, b domain.Check) bool {
	return a.Name == b.Name && a.State == b.State && a.StateSince.Equal(b.StateSince) &&
		a.Muted == b.Muted && a.EffectiveImpact() == b.EffectiveImpact() &&
		a.Grace(p.settings) == b.Grace(p.settings) && equal(a.BadSince, b.BadSince) &&
		equal(a.ComponentID, b.ComponentID) && equal(a.IncidentID, b.IncidentID) &&
		equal(a.LastIncidentID, b.LastIncidentID) && equal(a.SuppressedBy, b.SuppressedBy) &&
		equal(a.SuppressedUntil, b.SuppressedUntil)
}

func equal[T comparable](a, b *T) bool {
	return a == b || a != nil && b != nil && *a == *b
}
