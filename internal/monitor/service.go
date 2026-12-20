// Package monitor schedules network checks and accepts heartbeat pings.
package monitor

import (
	"context"
	"log/slog"
	"net/url"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Sink      core.SignalSink
	Publisher core.Publisher
	// Secrets fills {{secret.name}} in HTTP headers.
	Secrets   core.Secrets
	Clock     clock.Clock
	Log       *slog.Logger
	PublicURL *url.URL
}

type Service struct {
	Deps
	slots chan struct{}
	// Only Tick uses these. Its context ends with this replica's time as leader, so a new
	// one gives heartbeats their head start again.
	term         <-chan struct{}
	leadingSince time.Time
}

var _ core.Ticker = (*Service)(nil)

func New(d Deps) *Service {
	return &Service{Deps: d, slots: make(chan struct{}, 16)}
}

func (s *Service) List(ctx context.Context) ([]domain.Monitor, error) { return s.Store.Monitors(ctx) }

func (s *Service) Create(ctx context.Context, by domain.Actor, m domain.Monitor, settings core.CheckSettings) (*domain.Monitor, string, error) {
	if err := validate(&m); err != nil {
		return nil, "", err
	}
	if settings.Impact != nil && !settings.Impact.Valid() {
		return nil, "", domain.Invalid("impact", "expected none, degraded or outage")
	}
	if g := settings.GraceSeconds; g != nil && (*g < 0 || *g > 86400) {
		return nil, "", domain.Invalid("graceSeconds", "must be between 0 and 86400")
	}
	now := s.Clock.Now()
	m = domain.Monitor{
		ID: id.New("mon"), Name: m.Name, Kind: m.Kind, Config: m.Config,
		IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds, FailuresToFire: m.FailuresToFire,
		Enabled: m.Enabled, CreatedAt: now, UpdatedAt: now, NextRunAt: now,
	}
	var hash *string
	var link string
	if m.Kind == domain.MonitorHeartbeat {
		token := id.Token("flhb_")
		m.TokenHint = id.Hint(token)
		hash = new(id.Hash(token))
		link = s.PublicURL.JoinPath("hb", token).String()
		m.NextRunAt = heartbeatDeadline(m, now)
	}
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		c := domain.Check{
			ExternalKey: m.ID, Name: m.Name, SourceID: domain.BuiltinSourceID,
			ComponentID: settings.ComponentID, Impact: settings.Impact, GraceSeconds: settings.GraceSeconds,
			Configured: settings != (core.CheckSettings{}),
		}
		if !c.Configured {
			if _, err := s.Store.LockSource(ctx, c.SourceID); err != nil {
				return err
			}
			rules, err := s.Store.CheckRules(ctx)
			if err != nil {
				return err
			}
			for _, rule := range rules {
				if rule.Matches(c) {
					rule.Apply(&c)
					break
				}
			}
		}
		if err := s.Store.CreateCheck(ctx, &c); err != nil {
			return err
		}
		m.CheckID = c.ID
		if err := s.Store.CreateMonitor(ctx, m, hash); err != nil {
			return err
		}
		return s.audit(ctx, by, "create", m)
	})
	if err != nil {
		return nil, "", err
	}
	return &m, link, nil
}

func (s *Service) audit(ctx context.Context, by domain.Actor, action string, m domain.Monitor) error {
	if err := s.Store.AppendAudit(ctx, by, "monitor."+action, "monitor", m.ID, m.Name, nil); err != nil {
		return err
	}
	return s.Publisher.Publish(ctx, core.EventCheckChanged, "", m.CheckID, nil)
}

func (s *Service) edit(ctx context.Context, by domain.Actor, monitorID, action string, fn func(context.Context, *domain.Monitor) error) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		m, err := s.Store.Monitor(ctx, monitorID)
		if err != nil {
			return err
		}
		if m.Managed {
			return domain.ErrManaged
		}
		if err := fn(ctx, &m); err != nil {
			return err
		}
		return s.audit(ctx, by, action, m)
	})
}

func (s *Service) Update(ctx context.Context, by domain.Actor, in domain.Monitor) (*domain.Monitor, error) {
	var result *domain.Monitor
	err := s.edit(ctx, by, in.ID, "update", func(ctx context.Context, m *domain.Monitor) error {
		if in.Kind != m.Kind {
			return domain.Invalid("kind", "cannot change the monitor type")
		}
		if err := validate(&in); err != nil {
			return err
		}
		now := s.Clock.Now()
		if m.Name != in.Name {
			if err := s.Store.RenameMonitorCheck(ctx, m.CheckID, in.Name); err != nil {
				return err
			}
		}
		wasEnabled := m.Enabled
		if !in.Enabled {
			if err := s.Store.MarkCheckUnknown(ctx, m.CheckID, now); err != nil {
				return err
			}
			m.Failures = 0
		}
		m.Name, m.Config, m.Enabled = in.Name, in.Config, in.Enabled
		m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire = in.IntervalSeconds, in.TimeoutSeconds, in.FailuresToFire
		m.NextRunAt = now
		if m.Kind == domain.MonitorHeartbeat {
			from := now
			if m.LastRunAt != nil && wasEnabled && m.Enabled {
				from = *m.LastRunAt
			}
			m.NextRunAt = heartbeatDeadline(*m, from)
		}
		// An edit in the same millisecond must also invalidate in-flight probes.
		if !now.After(m.UpdatedAt) {
			now = m.UpdatedAt.Add(time.Millisecond)
		}
		m.UpdatedAt = now
		result = m
		return s.Store.UpdateMonitor(ctx, *m)
	})
	return result, err
}

func (s *Service) Delete(ctx context.Context, by domain.Actor, monitorID string) error {
	return s.edit(ctx, by, monitorID, "delete", func(ctx context.Context, m *domain.Monitor) error {
		return s.Store.DeleteCheck(ctx, m.CheckID)
	})
}

func (s *Service) Rotate(ctx context.Context, by domain.Actor, monitorID string) (string, error) {
	token := id.Token("flhb_")
	err := s.edit(ctx, by, monitorID, "rotate", func(ctx context.Context, m *domain.Monitor) error {
		if m.Kind != domain.MonitorHeartbeat {
			return domain.Invalid("kind", "only heartbeats have a ping URL")
		}
		return s.Store.RotateMonitorToken(ctx, m.ID, id.Hash(token), id.Hint(token))
	})
	if err != nil {
		return "", err
	}
	return s.PublicURL.JoinPath("hb", token).String(), nil
}
