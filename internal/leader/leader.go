// Package leader elects one replica to run the background work.
package leader

import (
	"context"
	"log/slog"
	"sync/atomic"
	"time"
)

type Store interface {
	AcquireLease(ctx context.Context, name, holder string, ttl time.Duration) (term int64, held bool, err error)
	ReleaseLease(ctx context.Context, name, holder string) error
}

const (
	TTL   = 15 * time.Second
	renew = 5 * time.Second
	// Stop leading this long before the lease runs out, so work has ended by then.
	margin = 4 * time.Second
)

type Elector struct {
	store   Store
	holder  string
	log     *slog.Logger
	leading atomic.Bool
	ttl     time.Duration
	renew   time.Duration
	margin  time.Duration
}

func New(store Store, holder string, log *slog.Logger) *Elector {
	return &Elector{store: store, holder: holder, log: log, ttl: TTL, renew: renew, margin: margin}
}

func (e *Elector) Leading() bool { return e.leading.Load() }

// Run calls lead each time this replica becomes leader. lead must return soon
// after its context ends, which happens when the lease can't be renewed.
func (e *Elector) Run(ctx context.Context, lead func(ctx context.Context, term int64)) error {
	defer func() {
		release, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := e.store.ReleaseLease(release, "leader", e.holder); err != nil {
			e.log.Warn("couldn't release leadership", "error", err)
		}
	}()
	for ctx.Err() == nil {
		asked := time.Now()
		term, held, err := e.store.AcquireLease(ctx, "leader", e.holder, e.ttl)
		if err != nil && ctx.Err() == nil {
			e.log.Warn("couldn't ask for leadership", "error", err)
		}
		if held {
			e.hold(ctx, term, asked, lead)
			continue
		}
		select {
		case <-ctx.Done():
		case <-time.After(e.renew):
		}
	}
	return nil
}

func (e *Elector) hold(ctx context.Context, term int64, renewed time.Time, lead func(ctx context.Context, term int64)) {
	e.log.Info("leading", "term", term)
	leading, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	e.leading.Store(true)
	go func() { defer close(done); lead(leading, term) }()
	defer func() {
		stop()
		<-done
		e.leading.Store(false)
		e.log.Info("no longer leading", "term", term)
	}()

	ticker := time.NewTicker(e.renew)
	defer ticker.Stop()
	for {
		// Measured with the local monotonic clock from before each request, so a slow
		// or unreachable database can't make us believe we still lead.
		expiry := time.NewTimer(time.Until(renewed.Add(e.ttl - e.margin)))
		select {
		case <-leading.Done():
			expiry.Stop()
			return
		case <-expiry.C:
			e.log.Warn("lost leadership: couldn't renew in time")
			return
		case <-ticker.C:
			expiry.Stop()
			asked := time.Now()
			attempt, cancel := context.WithDeadline(leading, renewed.Add(e.ttl-e.margin))
			newTerm, held, err := e.store.AcquireLease(attempt, "leader", e.holder, e.ttl)
			cancel()
			switch {
			case err != nil:
				e.log.Warn("couldn't renew leadership", "error", err)
			case !held || newTerm != term:
				e.log.Warn("another replica took over")
				return
			default:
				renewed = asked
			}
		}
	}
}
