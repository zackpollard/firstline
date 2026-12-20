// Package loop runs reconcilers: at the time they ask for, when an event wakes
// them, and at least every 30 seconds.
package loop

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

const (
	maxWait  = 30 * time.Second
	minWait  = 50 * time.Millisecond
	maxDelay = time.Minute
)

type Subscriber interface {
	Subscribe(types ...string) (<-chan domain.Event, func())
}

// Health is the last outcome of every loop, for /watch.
type Health struct {
	mu   sync.Mutex
	seen map[string]State
}

type State struct {
	LastOK    time.Time `json:"lastOk"`
	LastError string    `json:"lastError,omitempty"`
	Failures  int       `json:"failures"`
}

func NewHealth() *Health { return &Health{seen: map[string]State{}} }

func (h *Health) Snapshot() map[string]State {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[string]State, len(h.seen))
	for k, v := range h.seen {
		out[k] = v
	}
	return out
}

func (h *Health) record(name string, now time.Time, err error) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.seen[name]
	if err == nil {
		s = State{LastOK: now}
	} else {
		s.LastError, s.Failures = err.Error(), s.Failures+1
	}
	h.seen[name] = s
	return s.Failures
}

// Run drives every ticker until the context ends.
func Run(ctx context.Context, clk clock.Clock, bus Subscriber, log *slog.Logger, health *Health, tickers ...core.Ticker) {
	var wg sync.WaitGroup
	for _, t := range tickers {
		wg.Go(func() { drive(ctx, clk, bus, log.With("loop", t.Name()), health, t) })
	}
	wg.Wait()
}

func drive(ctx context.Context, clk clock.Clock, bus Subscriber, log *slog.Logger, health *Health, t core.Ticker) {
	var wake <-chan domain.Event
	cancel := func() {}
	defer func() { cancel() }()
	for ctx.Err() == nil {
		if types := t.Wakes(); wake == nil && len(types) > 0 {
			wake, cancel = bus.Subscribe(types...)
		}
		next, err := tick(ctx, t)
		if ctx.Err() != nil {
			return
		}
		wait := maxWait
		if failures := health.record(t.Name(), clk.Now(), err); err != nil {
			log.Error("loop failed", "error", err, "failures", failures)
			wait = min(time.Second<<min(failures-1, 6), maxDelay)
		} else if !next.IsZero() {
			wait = min(max(next.Sub(clk.Now()), minWait), maxWait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-timer.C:
		case _, open := <-wake:
			if !open {
				wake = nil // fell behind; subscribe again
			}
			wake = drain(wake)
		}
		timer.Stop()
	}
}

// drain swallows a burst of wake-ups, since one tick handles them all.
func drain(wake <-chan domain.Event) <-chan domain.Event {
	for {
		select {
		case _, open := <-wake:
			if !open {
				return nil
			}
		default:
			return wake
		}
	}
}

// tick turns a panic into an error, so one bad row can't stop paging.
func tick(ctx context.Context, t core.Ticker) (next time.Time, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return t.Tick(ctx)
}
