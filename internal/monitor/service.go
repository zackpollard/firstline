// Package monitor schedules network checks and takes what jobs report about themselves.
package monitor

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/limit"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Sink      core.SignalSink
	Publisher core.Publisher
	// Secrets fills {{secret.name}} in HTTP headers.
	Secrets core.Secrets
	Runners core.RunnerProbes
	// Apps asks an app what's wrong with it, for an app report.
	Apps      core.AppReports
	Clock     clock.Clock
	Log       *slog.Logger
	PublicURL *url.URL
	// Client names who sent a request, for the limit on pings.
	Client func(*http.Request) string
	// DataDir is where an uploaded file goes until it's read.
	DataDir string
}

type Service struct {
	Deps
	// Checks the server makes itself share 32 slots. App reports have 16 of their own, so
	// that slow apps — also ones that only wait for a slot on their runner — stop no web check.
	slots               chan struct{}
	appSlots            chan struct{}
	clients, heartbeats limit.Counter
	bodyTime            time.Duration
	fileLimit           int64
	// TryWait is how long trying a monitor before it's saved may wait at most; empty means
	// tryWait. A test shortens it so the wait doesn't have to be waited out.
	TryWait time.Duration
	// tryMu guards the tries running now: which requests are being tried, and how many in all.
	tryMu    sync.Mutex
	trying   map[string]int
	tryTotal int
	// asking has the app reports being asked now, by monitor ID.
	asking sync.Map
	// Only Tick uses these. Its context ends with this replica's time as leader, so a new
	// one gives heartbeats their head start again.
	term         <-chan struct{}
	leadingSince time.Time
}

var _ core.Ticker = (*Service)(nil)

func New(d Deps) *Service {
	return &Service{Deps: d, slots: make(chan struct{}, 32), appSlots: make(chan struct{}, 16), bodyTime: 10 * time.Second, fileLimit: fileLimit,
		clients: limit.Counter{Every: time.Minute}, heartbeats: limit.Counter{Every: time.Minute}}
}

func (s *Service) List(ctx context.Context) ([]domain.Monitor, error) { return s.Store.Monitors(ctx) }

func (s *Service) Create(ctx context.Context, by domain.Actor, m domain.Monitor, settings core.CheckSettings) (*domain.Monitor, string, error) {
	if m.Kind != domain.MonitorHeartbeat {
		made, err := s.create(ctx, by, m, settings, "")
		return made, "", err
	}
	token := id.Token("flhb_")
	made, err := s.create(ctx, by, m, settings, token)
	if err != nil {
		return nil, "", err
	}
	return made, s.PublicURL.JoinPath("hb", token).String(), nil
}

func (s *Service) create(ctx context.Context, by domain.Actor, m domain.Monitor, settings core.CheckSettings, token string) (*domain.Monitor, error) {
	if err := validate(&m); err != nil {
		return nil, err
	}
	if s.Apps != nil {
		if err := s.Apps.Usable(ctx, m); err != nil {
			return nil, err
		}
	}
	if settings.Impact != nil && !settings.Impact.Valid() {
		return nil, domain.Invalid("impact", "expected none, degraded or outage")
	}
	if g := settings.GraceSeconds; g != nil && (*g < 0 || *g > 86400) {
		return nil, domain.Invalid("graceSeconds", "must be between 0 and 86400")
	}
	m = s.fresh(m)
	// A name or slug that's taken waits for whoever holds that monitor, who may want what this has.
	err := s.Store.RetryTx(ctx, func(ctx context.Context) error {
		if err := s.runnerExists(ctx, m.RunnerID); err != nil {
			return err
		}
		c := ownedBy(m, settings)
		if c.Configured = settings != (core.CheckSettings{}); !c.Configured {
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
		return s.add(ctx, by, "create", &m, c, token)
	})
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// fresh is a new monitor with the settings of m.
func (s *Service) fresh(m domain.Monitor) domain.Monitor {
	now := s.Clock.Now()
	m = domain.Monitor{
		ID: id.New("mon"), Name: m.Name, Kind: m.Kind, Config: m.Config, Slug: m.Slug, RunnerID: m.RunnerID,
		IntervalSeconds: m.IntervalSeconds, TimeoutSeconds: m.TimeoutSeconds, FailuresToFire: m.FailuresToFire,
		Enabled: m.Enabled, CreatedAt: now, UpdatedAt: now, NextRunAt: now,
	}
	if m.Kind == domain.MonitorHeartbeat {
		m.NextRunAt = m.DueAfter(now)
	}
	return m
}

// ownedBy is the check of a new monitor.
func ownedBy(m domain.Monitor, settings core.CheckSettings) domain.Check {
	return domain.Check{
		ExternalKey: m.ID, Name: m.Name, SourceID: domain.BuiltinSourceID,
		ComponentID: settings.ComponentID, Impact: settings.Impact, GraceSeconds: settings.GraceSeconds,
	}
}

// add stores a new monitor with its check. token is what a job's address ends with.
func (s *Service) add(ctx context.Context, by domain.Actor, action string, m *domain.Monitor, c domain.Check, token string) error {
	if err := s.Store.CreateCheck(ctx, &c); err != nil {
		return err
	}
	m.CheckID = c.ID
	var hash *string
	if token != "" {
		m.TokenHint, hash = id.Hint(token), new(id.Hash(token))
	}
	if err := s.Store.CreateMonitor(ctx, *m, hash); err != nil {
		return err
	}
	return s.audit(ctx, by, action, *m)
}

func (s *Service) audit(ctx context.Context, by domain.Actor, action string, m domain.Monitor) error {
	if err := s.Store.AppendAudit(ctx, by, "monitor."+action, "monitor", m.ID, m.Name, nil); err != nil {
		return err
	}
	return s.Publisher.Publish(ctx, core.EventCheckChanged, "", m.CheckID, nil)
}

func (s *Service) edit(ctx context.Context, by domain.Actor, monitorID, action string, fn func(context.Context, *domain.Monitor) error) error {
	return s.Store.Tx(ctx, func(ctx context.Context) error {
		m, err := s.Store.LockMonitor(ctx, monitorID)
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

// runnerExists refuses a runner that could never check anything.
func (s *Service) runnerExists(ctx context.Context, runnerID *string) error {
	if runnerID == nil {
		return nil
	}
	r, err := s.Store.Runner(ctx, *runnerID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && r.RevokedAt != nil {
		return domain.Invalid("runnerId", "there's no such runner")
	}
	return err
}

// Update keeps the stored slug when slug is nil, and the runner when that is.
func (s *Service) Update(ctx context.Context, by domain.Actor, in domain.Monitor, slug, runner *string) (*domain.Monitor, error) {
	var result *domain.Monitor
	err := s.edit(ctx, by, in.ID, "update", func(ctx context.Context, m *domain.Monitor) error {
		if in.Kind != m.Kind {
			return domain.Invalid("kind", "cannot change the monitor type")
		}
		in.Slug = m.Slug
		if slug != nil {
			in.Slug = *slug
		}
		in.RunnerID = m.RunnerID
		if runner != nil {
			if in.RunnerID = runner; *runner == "" {
				in.RunnerID = nil
			}
		}
		if in.Config.IgnoreUnfinished == nil {
			in.Config.IgnoreUnfinished = m.Config.IgnoreUnfinished
		}
		if err := validate(&in); err != nil {
			return err
		}
		if s.Apps != nil {
			if err := s.Apps.Usable(ctx, in); err != nil {
				return err
			}
		}
		if in.RunnerID != nil && (m.RunnerID == nil || *in.RunnerID != *m.RunnerID) {
			if err := s.runnerExists(ctx, in.RunnerID); err != nil {
				return err
			}
		}
		now := s.Clock.Now()
		if m.Name != in.Name {
			if err := s.Store.RenameMonitorCheck(ctx, m.CheckID, in.Name); err != nil {
				return err
			}
		}
		old := *m
		if !in.Enabled {
			m.Failures = 0
		}
		m.Name, m.Config, m.Slug, m.RunnerID, m.Enabled = in.Name, in.Config, in.Slug, in.RunnerID, in.Enabled
		m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire = in.IntervalSeconds, in.TimeoutSeconds, in.FailuresToFire
		m.NextRunAt = now
		if m.Kind == domain.MonitorHeartbeat {
			m.NextRunAt = m.DueAfterEdit(old, now)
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
		return s.Store.DeleteMonitor(ctx, *m)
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
