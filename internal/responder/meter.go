package responder

import (
	"context"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/store"
)

// record saves what a turn has used so far onto its run.
func (s *Service) record(ctx context.Context, t *turn, total TurnResult) error {
	return t.used.record(s.d.Clock.Now(), total, func(part store.TurnUsage) error {
		return s.d.Store.AddRunUsage(ctx, t.run.ID, part)
	})
}

// Meter is a Sink that also takes what a turn has used so far, so a long turn can be
// stopped at the cost limit and a crash doesn't hide what it spent. Engines that
// know before the turn is over report running totals.
type Meter interface {
	Used(ctx context.Context, total TurnResult) error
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
// only knows the time, passes the zero result. So does an engine that panicked.
func (u *usage) record(now time.Time, total TurnResult, save func(store.TurnUsage) error) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	now = u.worked(now)
	input, output, cost := max(total.InputTokens, u.input), max(total.OutputTokens, u.output), max(total.CostUSD, u.cost)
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
