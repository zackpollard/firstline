// Package limit counts what somebody does in a stretch of time. It counts in memory, so every
// process has its own numbers and starts again from zero.
package limit

import (
	"sync"
	"time"
)

// Counter begins again with every minute, day or whatever Every is.
type Counter struct {
	Every time.Duration

	mu     sync.Mutex
	now    int64
	counts map[string]int
}

// Allow counts one more for key and reports whether that's still within the limit.
func (c *Counter) Allow(now time.Time, key string, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if stretch := now.UnixNano() / int64(c.Every); c.counts == nil || c.now != stretch {
		c.now, c.counts = stretch, map[string]int{}
	}
	c.counts[key]++
	return c.counts[key] <= limit
}

// Seen reports whether key was counted in this stretch, without counting it.
func (c *Counter) Seen(now time.Time, key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now == now.UnixNano()/int64(c.Every) && c.counts[key] > 0
}

// Left is how long it takes until counting begins again.
func (c *Counter) Left(now time.Time) time.Duration {
	return c.Every - time.Duration(now.UnixNano()%int64(c.Every))
}
