package correlate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (p *pass) dueChecks(ctx context.Context, checks []domain.Check, windows []domain.Maintenance) []dueCheck {
	covered := make(map[string]*domain.Maintenance)
	for i := range windows {
		m := &windows[i]
		if !m.EndsAt.After(p.now) {
			continue
		}
		p.schedule(m.EndsAt)
		for _, id := range m.ComponentIDs {
			if later(m, covered[id]) {
				covered[id] = m
			}
		}
	}
	windowOf := func(id string) *domain.Maintenance {
		window := covered[id]
		for up := range p.graph.upstream(id) {
			if later(covered[up], window) {
				window = covered[up]
			}
		}
		return window
	}
	var due []dueCheck
	ended := make(map[string]time.Time)
	for _, c := range checks {
		if c.IncidentID != nil || (!c.Counts() && c.SuppressedBy == nil) {
			continue
		}
		id := componentID(c)
		window := windowOf(id)
		if runnerID, ok := strings.CutSuffix(c.ExternalKey, domain.RunnerCheckSuffix); ok && c.Derived() {
			window = first(p.behind[runnerID], windowOf)
		}
		if window != nil || c.SuppressedBy != nil {
			if err := p.suppress(ctx, &c, window, ended); err != nil {
				if errors.Is(err, domain.ErrConflict) {
					p.d.Log.DebugContext(ctx, "Check changed during correlation, trying again on the next tick", "id", c.ID)
					continue
				}
				p.errs = append(p.errs, fmt.Errorf("update suppression for %s: %w", c.ID, err))
				continue
			}
		}
		at, ok := c.DueAt(p.settings, p.history[c.ID].LastResolvedAt)
		if !ok || (id == "" && p.settings.Unmapped == "ignore" && !c.Derived()) {
			continue
		}
		if at.After(p.now) {
			p.schedule(at)
			continue
		}
		due = append(due, dueCheck{c, at})
	}
	return due
}

// first is the window that's over before the others when each component has one, or nil.
func first(components []string, windowOf func(string) *domain.Maintenance) *domain.Maintenance {
	var found *domain.Maintenance
	for _, id := range components {
		window := windowOf(id)
		if window == nil {
			return nil
		}
		if found == nil || later(found, window) {
			found = window
		}
	}
	return found
}

func later(a, b *domain.Maintenance) bool {
	return a != nil && (b == nil || a.EndsAt.After(b.EndsAt) || a.EndsAt.Equal(b.EndsAt) && a.ID < b.ID)
}

func (p *pass) suppress(ctx context.Context, c *domain.Check, window *domain.Maintenance, ended map[string]time.Time) error {
	before := *c
	if window != nil {
		if c.SuppressedBy != nil && *c.SuppressedBy == window.ID {
			return nil
		}
		c.SuppressedBy, c.SuppressedUntil = &window.ID, nil
	} else {
		id := *c.SuppressedBy
		at, ok := ended[id]
		if !ok {
			m, err := p.d.Store.Maintenance(ctx, id)
			if err != nil {
				return err
			}
			// After a missed wake, count grace from the end of the window.
			// A change of dependencies can also lift suppression early.
			at = p.now
			if m.EndsAt.Before(at) {
				at = m.EndsAt
			}
			if m.CompletedAt != nil && m.CompletedAt.Before(at) {
				at = *m.CompletedAt
			}
			ended[id] = at
		}
		c.SuppressedBy, c.SuppressedUntil = nil, &at
	}
	return p.d.Store.Tx(ctx, func(ctx context.Context) error {
		if err := p.confirm(ctx, "", []domain.Check{before}); err != nil {
			return err
		}
		if err := p.d.Store.SuppressCheck(ctx, c.ID, c.SuppressedBy, c.SuppressedUntil); err != nil {
			return err
		}
		return p.d.Publisher.Publish(ctx, core.EventCheckChanged, "", c.ID, nil)
	})
}
