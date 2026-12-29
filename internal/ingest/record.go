package ingest

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func applyRule(c *domain.Check, rules []domain.CheckRule) {
	for _, r := range rules {
		if r.Matches(*c) {
			r.Apply(c)
			return
		}
	}
	domain.CheckRule{}.Apply(c)
}

func (s *Service) ApplyRules(ctx context.Context) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		checks, err := s.Store.LockRuleChecks(ctx)
		if err != nil {
			return err
		}
		rules, err := s.Store.CheckRules(ctx)
		if err != nil {
			return err
		}
		for _, c := range checks {
			applyRule(&c, rules)
			if err := s.Store.ConfigureCheck(ctx, &c); err != nil {
				return err
			}
			if err := s.changed(ctx, c); err != nil {
				return err
			}
		}
		return s.Projector.Recompute(ctx)
	})
}

func (s *Service) Record(ctx context.Context, sourceID, payload string, signals []domain.Signal) error {
	return s.Store.RetryTx(ctx, func(ctx context.Context) error {
		src, err := s.Store.LockSource(ctx, sourceID)
		if err != nil {
			return err
		}
		if !src.Enabled {
			return domain.ErrNotFound
		}
		_, err = s.record(ctx, src, payload, signals)
		return err
	})
}

func (s *Service) record(ctx context.Context, src domain.Source, payload string, signals []domain.Signal) (droppedAll bool, err error) {
	if err := s.touch(ctx, src); err != nil {
		return false, err
	}
	signals = slices.DeleteFunc(slices.Clone(signals), func(sig domain.Signal) bool { return sig.Heartbeat })
	keys := make([]string, len(signals))
	for i, sig := range signals {
		if sig.ExternalKey == "" || (sig.State != domain.CheckOK && sig.State != domain.CheckFiring && sig.State != domain.CheckUnknown) {
			return false, domain.Invalid("signal", "needs a key and a valid state")
		}
		keys[i] = sig.ExternalKey
	}
	checks, err := s.Store.LockChecksByKey(ctx, src.ID, keys)
	if err != nil {
		return false, err
	}
	signals, droppedAll, err = s.limitChecks(ctx, src, checks, signals)
	if err != nil || droppedAll {
		return droppedAll, err
	}
	var components []string
	var rules []domain.CheckRule
	for _, sig := range signals {
		c, known := checks[sig.ExternalKey]
		if !known {
			if rules == nil {
				if rules, err = s.Store.CheckRules(ctx); err != nil {
					return false, err
				}
			}
			c = domain.Check{SourceID: src.ID, ExternalKey: sig.ExternalKey, Name: cmp.Or(sig.Name, sig.ExternalKey), Labels: sig.Labels}
			applyRule(&c, rules)
			if err := s.Store.CreateCheck(ctx, &c); err != nil {
				return false, err
			}
		}
		before := c
		if err := s.observe(ctx, &c, sig, payload); err != nil {
			return false, err
		}
		checks[sig.ExternalKey] = c
		if known && same(before, c) {
			continue
		}
		if err := s.changed(ctx, c); err != nil {
			return false, err
		}
		if c.ComponentID != nil {
			components = append(components, *c.ComponentID)
		}
	}
	if len(components) == 0 {
		return false, nil
	}
	slices.Sort(components)
	return false, s.Projector.Recompute(ctx, slices.Compact(components)...)
}

// same reports whether an observation left a check as it was. Sources and monitors
// repeat themselves all day, which mustn't wake every loop and console.
func same(a, b domain.Check) bool {
	return a.State == b.State && a.StateSince.Equal(b.StateSince) && a.ReportedImpact == b.ReportedImpact &&
		a.Name == b.Name && a.Summary == b.Summary && a.URL == b.URL && maps.Equal(a.Labels, b.Labels)
}

func eventKey(sig domain.Signal) string {
	return id.Hash(sig.ExternalKey + "\x00" + string(sig.State) + "\x00" + sig.OccurredAt.UTC().Format(time.RFC3339Nano))
}

// observe logs what a source said about a check, and applies it unless the source has
// said something newer.
func (s *Service) observe(ctx context.Context, c *domain.Check, sig domain.Signal, payload string) error {
	last, err := s.Store.LatestAlert(ctx, c.ID)
	if err != nil {
		return err
	}
	sig.OccurredAt = sig.OccurredAt.UTC().Truncate(time.Millisecond)
	switch {
	case sig.IdempotencyKey != "":
	case !sig.OccurredAt.IsZero():
		sig.IdempotencyKey = eventKey(sig)
	case last.State == sig.State:
		sig.IdempotencyKey = last.IdempotencyKey
	default:
		sig.IdempotencyKey = id.Hash(eventKey(sig) + last.ID)
	}
	// Our clock stands in when the source gives no time. It also does when the source's
	// clock runs ahead, which mustn't put off when its check comes due. The last alert may
	// carry the time of a replica whose clock is ahead of ours, and this one came after it.
	if now := s.Clock.Now(); sig.OccurredAt.IsZero() || sig.OccurredAt.After(now) {
		sig.OccurredAt = now
		if !now.After(last.OccurredAt) {
			sig.OccurredAt = last.OccurredAt.Add(time.Millisecond)
		}
	}
	// A source that repeats itself with the same time says since when it's so. With another time, that's
	// when it looked.
	looked := s.Clock.Now()
	if sig.IdempotencyKey != last.IdempotencyKey {
		looked = sig.OccurredAt
		inserted, err := s.Store.InsertAlert(ctx, &domain.Alert{
			SourceID: c.SourceID, CheckID: c.ID, IdempotencyKey: sig.IdempotencyKey, State: sig.State,
			Title: cmp.Or(sig.Name, c.Name), Summary: sig.Summary, Payload: short(cmp.Or(sig.Payload, payload)), OccurredAt: sig.OccurredAt,
		})
		// A late repeat, or a message that was held up on the way, says nothing new. But if somebody cleared
		// the check while it fired, any word from its source that it does brings it back.
		late := !inserted || sig.OccurredAt.Before(last.OccurredAt)
		back := sig.State == domain.CheckFiring && c.State == domain.CheckUnknown && last.State == domain.CheckFiring
		if err != nil || late && !back {
			return err
		}
	}
	if c.State != sig.State {
		if err := s.transition(ctx, c, sig); err != nil {
			return err
		}
	}
	if sig.State == domain.CheckFiring {
		c.ReportedImpact = cmp.Or(sig.Impact, domain.ImpactOutage)
	}
	if sig.Name != "" && !c.Configured && !c.Managed {
		c.Name = sig.Name
	}
	if sig.Labels != nil {
		c.Labels = sig.Labels
	}
	c.Summary, c.URL = sig.Summary, sig.URL
	return s.Store.ObserveCheckAt(ctx, c, looked)
}

func short(payload string) string {
	return strings.ToValidUTF8(payload[:min(len(payload), 64<<10)], "")
}

func (s *Service) transition(ctx context.Context, c *domain.Check, sig domain.Signal) error {
	switch sig.State {
	case domain.CheckFiring:
		keep := false
		if c.State == domain.CheckOK && c.BadSince != nil {
			var cfg domain.Settings
			if c.GraceSeconds == nil {
				var err error
				cfg, err = s.Settings.Settings(ctx)
				if err != nil {
					return err
				}
			}
			keep = sig.OccurredAt.Sub(c.StateSince) < c.Grace(cfg.Correlation)
		}
		if !keep {
			c.BadSince = &sig.OccurredAt
		}
	case domain.CheckUnknown:
		c.BadSince = nil
	}
	c.State, c.StateSince = sig.State, sig.OccurredAt
	return nil
}
