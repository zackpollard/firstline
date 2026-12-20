package incident

import (
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
)

// Account edits refresh owned incidents before committing. A resolved incident
// keeps its history and checks that the owner is still available on reopening.
func (s *Service) releaseMissingOwner(ctx context.Context, c *change) error {
	if c.OwnerKind != domain.OwnerUser {
		return nil
	}
	owner, err := s.d.Store.User(ctx, c.OwnerID)
	reason := "disabled"
	if errors.Is(err, domain.ErrNotFound) {
		reason = "deleted"
	} else if err != nil || !owner.Disabled {
		return err
	}
	c.record(domain.TimelineOwner, "Ownership released because the owner's account was "+reason, "", map[string]any{
		"from": c.OwnerKind, "fromId": c.OwnerID, "to": domain.OwnerNone, "ownerId": "",
	})
	c.OwnerKind, c.OwnerID = domain.OwnerNone, ""
	return nil
}
