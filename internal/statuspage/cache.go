package statuspage

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
)

const (
	// freshFor is how long a page is served before it's built again.
	freshFor = 5 * time.Second
	// buildWithin limits one build, so a stuck database can't hold visitors for long.
	buildWithin = 10 * time.Second
	// unusedFor is how long a page nobody asks for stays in memory.
	unusedFor = time.Hour
)

// cache builds each page at most once every freshFor, however many people ask. When a
// build fails it goes on serving the last good page, marked with its age.
type cache struct {
	clock clock.Clock
	log   *slog.Logger

	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	expires time.Time
	done    chan struct{} // closed once everything below is set
	content content
	builtAt time.Time
	ready   response
	err     error
}

func newCache(clk clock.Clock, log *slog.Logger) *cache {
	return &cache{clock: clk, log: log, entries: map[string]*entry{}}
}

type buildFunc func(ctx context.Context) (content, error)

// get returns the page stored under key, building it if needed.
func (c *cache) get(ctx context.Context, key string, build buildFunc) (response, error) {
	now := c.clock.Now()
	c.mu.Lock()
	current := c.entries[key]
	if current != nil && (current.building() || now.Before(current.expires)) {
		c.mu.Unlock()
		select {
		case <-current.done:
			return current.ready, current.err
		case <-ctx.Done():
			return response{}, ctx.Err()
		}
	}
	next := &entry{expires: now.Add(freshFor), done: make(chan struct{}), err: errors.New("the build stopped halfway")}
	maps.DeleteFunc(c.entries, func(_ string, e *entry) bool { return !e.building() && now.Sub(e.expires) > unusedFor && e != current })
	c.entries[key] = next
	c.mu.Unlock()

	defer close(next.done)
	// Others wait for this build, so it carries on if the visitor who started it leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), buildWithin)
	defer cancel()
	if err := next.fill(ctx, now, current, build); err != nil {
		c.log.Error("status page: couldn't build a page", "page", key, "error", err, "servingOld", next.err == nil)
	}
	if next.err != nil {
		// Made-up addresses mustn't fill the memory, and while the database is gone
		// there's no telling which those are.
		c.mu.Lock()
		delete(c.entries, key)
		c.mu.Unlock()
	}
	return next.ready, next.err
}

func (e *entry) building() bool {
	select {
	case <-e.done:
		return false
	default:
		return true
	}
}

// fill sets the entry and returns what went wrong, even if an old page covers for it.
func (e *entry) fill(ctx context.Context, now time.Time, last *entry, build buildFunc) error {
	made, err := build(ctx)
	if err == nil {
		e.content, e.builtAt = made, now
		e.ready, e.err = made.respond(nil)
		return e.err
	}
	if errors.Is(err, domain.ErrNotFound) {
		e.err = err
		return nil
	}
	if last == nil {
		e.err = err
		return err
	}
	e.content, e.builtAt = last.content, last.builtAt
	e.ready, e.err = last.content.respond(&last.builtAt)
	return err
}
