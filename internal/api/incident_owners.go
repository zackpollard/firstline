package api

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// changeOwnerAccount disables or deletes an account and releases its incidents in one
// commit. It holds the same rows, in the same order, as an edit from files.
func (a *API) changeOwnerAccount(ctx context.Context, userID string, edit func(context.Context) error) error {
	return a.Store.RetryTx(ctx, func(ctx context.Context) error {
		if err := a.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		ids, err := a.Store.OpenIncidentsOwnedBy(ctx, userID)
		if err != nil {
			return err
		}
		if err := edit(ctx); err != nil || len(ids) == 0 {
			return err
		}
		return a.Incidents.RefreshComponents(ctx, ids)
	})
}

func (a *API) takeOwnership(ctx context.Context, incidentID, userID string) (inc *domain.Incident, err error) {
	err = a.Store.Tx(ctx, func(ctx context.Context) error {
		if err := a.Store.LockIncident(ctx, incidentID); err != nil {
			return err
		}
		u, err := a.Store.User(ctx, userID)
		if err != nil {
			return err
		}
		if u.Disabled {
			return domain.ErrForbidden
		}
		inc, err = a.Incidents.SetOwner(ctx, actor(ctx), incidentID, domain.OwnerUser, userID)
		return err
	})
	return inc, err
}
