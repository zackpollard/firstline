package correlate

import (
	"context"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// recorder hands every call to the real incident service and remembers which
// ones the correlator made. Faults happen after the writes.
type recorder struct {
	core.Incidents
	db        *store.Store
	afterOpen func()
	opens     []core.OpenIncident
	calls     []string
	fail      func(method, id string) error
}

func (r *recorder) record(method string, inc *domain.Incident, err error) (*domain.Incident, error) {
	r.calls = append(r.calls, method)
	if err == nil && r.fail != nil {
		err = r.fail(method, inc.ID)
	}
	return inc, err
}

func (r *recorder) Open(ctx context.Context, by domain.Actor, in core.OpenIncident) (*domain.Incident, error) {
	r.opens = append(r.opens, in)
	inc, err := r.Incidents.Open(ctx, by, in)
	if err == nil && r.afterOpen != nil {
		r.db.AfterCommit(ctx, r.afterOpen)
	}
	return r.record("open", inc, err)
}

func (r *recorder) AttachChecks(ctx context.Context, id string, checks []domain.Check, root string) (*domain.Incident, error) {
	inc, err := r.Incidents.AttachChecks(ctx, id, checks, root)
	return r.record("attach", inc, err)
}

func (r *recorder) ClearChecks(ctx context.Context, id string, checks []domain.Check) (*domain.Incident, error) {
	inc, err := r.Incidents.ClearChecks(ctx, id, checks)
	return r.record("clear", inc, err)
}

func (r *recorder) Reopen(ctx context.Context, by domain.Actor, id, reason string) (*domain.Incident, error) {
	inc, err := r.Incidents.Reopen(ctx, by, id, reason)
	return r.record("reopen", inc, err)
}

func (r *recorder) SetStatus(ctx context.Context, by domain.Actor, id string, change core.StatusChange) (*domain.Incident, error) {
	inc, err := r.Incidents.SetStatus(ctx, by, id, change)
	return r.record("resolve", inc, err)
}
