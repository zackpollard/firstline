package ingest

import (
	"context"
	"errors"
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
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		src, err := s.Store.LockSource(ctx, sourceID)
		if err != nil {
			return err
		}
		if !src.Enabled {
			return domain.ErrNotFound
		}
		return s.record(ctx, src, payload, signals)
	})
}

func (s *Service) record(ctx context.Context, src domain.Source, payload string, signals []domain.Signal) error {
	if err := s.touch(ctx, src); err != nil {
		return err
	}
	payload = strings.ToValidUTF8(payload[:min(len(payload), 64<<10)], "")
	var components []string
	var rules []domain.CheckRule

	// Signals apply in the order they came, but their checks are locked by ID.
	if len(signals) > 1 {
		keys := make([]string, len(signals))
		for i, sig := range signals {
			keys[i] = sig.ExternalKey
		}
		if _, err := s.Store.LockSourceChecks(ctx, src.ID, keys...); err != nil {
			return err
		}
	}
	for _, sig := range signals {
		if sig.Heartbeat {
			continue
		}
		if sig.ExternalKey == "" || (sig.State != domain.CheckOK && sig.State != domain.CheckFiring && sig.State != domain.CheckUnknown) {
			return domain.Invalid("signal", "needs a key and a valid state")
		}
		if sig.Name == "" {
			sig.Name = sig.ExternalKey
		}
		c, err := s.Store.CheckByKey(ctx, src.ID, sig.ExternalKey)
		if errors.Is(err, domain.ErrNotFound) {
			if rules == nil {
				rules, err = s.Store.CheckRules(ctx)
				if err != nil {
					return err
				}
			}
			c = domain.Check{SourceID: src.ID, ExternalKey: sig.ExternalKey, Name: sig.Name, Labels: sig.Labels}
			applyRule(&c, rules)
			err = s.Store.CreateCheck(ctx, &c)
		}
		if err != nil {
			return err
		}
		applied, err := s.observe(ctx, &c, sig, payload)
		if err != nil {
			return err
		}
		if !applied {
			continue
		}
		if err := s.changed(ctx, c); err != nil {
			return err
		}
		if c.ComponentID != nil {
			components = append(components, *c.ComponentID)
		}
	}
	if len(components) == 0 {
		return nil
	}
	slices.Sort(components)
	return s.Projector.Recompute(ctx, slices.Compact(components)...)
}

func eventKey(sig domain.Signal) string {
	return id.Hash(sig.ExternalKey + "\x00" + string(sig.State) + "\x00" + sig.OccurredAt.UTC().Format(time.RFC3339Nano))
}

func (s *Service) observe(ctx context.Context, c *domain.Check, sig domain.Signal, payload string) (bool, error) {
	sig.OccurredAt = sig.OccurredAt.UTC().Truncate(time.Millisecond)
	if sig.IdempotencyKey == "" {
		if sig.OccurredAt.IsZero() {
			last, err := s.Store.LatestAlertIdentity(ctx, c.ID)
			if err != nil {
				return false, err
			}
			sig.IdempotencyKey = last.IdempotencyKey
			if last.State != sig.State {
				sig.IdempotencyKey = id.Hash(eventKey(sig) + last.ID)
			}
		} else {
			sig.IdempotencyKey = eventKey(sig)
		}
	}
	// A source whose clock runs ahead mustn't put off when its check comes due.
	if now := s.Clock.Now(); sig.OccurredAt.IsZero() || sig.OccurredAt.After(now) {
		sig.OccurredAt = now
	}
	alert := domain.Alert{
		SourceID: c.SourceID, CheckID: c.ID, IdempotencyKey: sig.IdempotencyKey,
		State: sig.State, Title: sig.Name, Summary: sig.Summary, Payload: payload, OccurredAt: sig.OccurredAt,
	}
	if _, err := s.Store.InsertAlert(ctx, &alert); err != nil {
		return false, err
	}
	// Only the newest thing a source said counts, whether this is a repeat or a
	// message that was held up on the way.
	if latest, err := s.Store.LatestAlertKey(ctx, c.ID); err != nil || latest != sig.IdempotencyKey {
		return false, err
	}
	if c.State != sig.State {
		if err := s.transition(ctx, c, sig); err != nil {
			return false, err
		}
	}
	if sig.State == domain.CheckFiring {
		c.ReportedImpact = sig.Impact
		if c.ReportedImpact == "" {
			c.ReportedImpact = domain.ImpactOutage
		}
	}
	c.Summary, c.Labels, c.URL = sig.Summary, sig.Labels, sig.URL
	return true, s.Store.ObserveCheck(ctx, c)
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
