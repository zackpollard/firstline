// Package clock is the only place that reads the time.
package clock

import (
	"sync"
	"time"
)

type Clock interface{ Now() time.Time }

type system struct{}

// Now is UTC at millisecond precision, the same precision the database keeps.
func (system) Now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }

var System Clock = system{}

// Fake is a clock that tests move by hand.
type Fake struct {
	mu  sync.Mutex
	now time.Time
}

func NewFake(now time.Time) *Fake { return &Fake{now: now.UTC().Truncate(time.Millisecond)} }

func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *Fake) Advance(d time.Duration) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	return f.now
}

func (f *Fake) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = t.UTC().Truncate(time.Millisecond)
}
