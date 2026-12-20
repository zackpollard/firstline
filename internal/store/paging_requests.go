package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// PageRequestsSettled requires a recorded outcome for every reason. Hold the
// incident lock when ending a page so it can't acquire another reason.
func (s *Store) PageRequestsSettled(ctx context.Context, p domain.Page) (bool, error) {
	for _, r := range p.Reasons {
		var query string
		switch r.Kind {
		case domain.ReasonQuestion:
			query = "SELECT EXISTS (SELECT 1 FROM questions WHERE id=? AND incident_id=? AND status<>'open')"
		case domain.ReasonApproval:
			query = "SELECT EXISTS (SELECT 1 FROM tool_calls WHERE id=? AND incident_id=? AND status<>'pending_approval')"
		default:
			return false, nil
		}
		settled, err := one(ctx, s, scanBool, query, r.RefID, p.IncidentID)
		if err != nil || !settled {
			return false, err
		}
	}
	return len(p.Reasons) > 0, nil
}
