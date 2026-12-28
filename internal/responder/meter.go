package responder

import (
	"context"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/responder/engines"
	"github.com/zackpollard/firstline/internal/store"
)

// record saves what a turn has used so far onto its run.
func (s *Service) record(ctx context.Context, t *turn, total engines.TurnResult) error {
	return t.used.record(s.d.Clock.Now(), total, func(part store.TurnUsage) error {
		return s.d.Store.AddRunUsage(ctx, t.run.ID, part)
	})
}

// usage tracks how much of a turn has been recorded against its run. The turn and
// the tick both record, so each part is saved once.
type usage struct {
	mu            sync.Mutex
	since         time.Time
	ended         time.Time // when the engine did; zero while it works
	input, output int64
	cost          float64
}

// record saves what the turn has used since the last time that worked. The tick, which
// only knows the time, passes the zero result. So does an engine that panicked. A total can be
// lower than the one before, because an engine may start with an estimate.
func (u *usage) record(now time.Time, total engines.TurnResult, save func(store.TurnUsage) error) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	now = u.worked(now)
	input, output, cost := total.InputTokens, total.OutputTokens, total.CostUSD
	if total.InputTokens == 0 && total.OutputTokens == 0 && total.CostUSD == 0 {
		input, output, cost = u.input, u.output, u.cost
	}
	err := save(store.TurnUsage{Active: now.Sub(u.since), InputTokens: input - u.input, OutputTokens: output - u.output, CostUSD: cost - u.cost})
	if err != nil {
		return err
	}
	u.since, u.input, u.output, u.cost = now, input, output, cost
	return nil
}

// running is how long the turn has worked since it was last recorded.
func (u *usage) running(now time.Time) time.Duration {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.worked(now).Sub(u.since)
}

// stop ends the time that counts as work. Writing the turn down comes after it.
func (u *usage) stop(now time.Time) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.ended = now
}

func (u *usage) worked(now time.Time) time.Time {
	if u.ended.IsZero() {
		return now
	}
	return u.ended
}
