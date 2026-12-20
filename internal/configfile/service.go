package configfile

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Publisher core.Publisher
	Projector core.Projector
	Signals   core.SignalSink
	Box       *secretbox.Box
	Clock     clock.Clock
	Log       *slog.Logger
	PublicURL *url.URL
	Lookup    func(string) (string, bool)
}

type Service struct{ Deps }

func New(d Deps) *Service { return &Service{d} }

type Plan []string

func (s *Service) Apply(ctx context.Context, dir string, dryRun bool) (Plan, error) {
	data, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	return s.apply(ctx, parse(data), dryRun)
}

func (s *Service) Watch(ctx context.Context, dir string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var last map[string]string
	for {
		data, err := readDir(dir)
		if err == nil && (last == nil || !maps.Equal(data, last)) {
			if _, err = s.apply(ctx, parse(data), false); err == nil {
				last = data
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if last == nil {
				return err
			}
			if s.Log != nil {
				s.Log.Error("Could not apply configuration files. The previous configuration is still active.")
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

type apply struct {
	*Service
	*files
	plan       Plan
	adopted    map[string]bool
	runners    map[string]string
	groups     map[string]string
	components map[string]string
	sources    map[string]string
	users      map[string]string
	rotas      map[string]string
	hashes     map[string]string
}

const adoptionKey = "configfile.adopted"

var errDryRollback = errors.New("dry run completed")

func (s *Service) apply(ctx context.Context, f *files, dry bool) (Plan, error) {
	a := &apply{
		Service:    s,
		files:      f,
		adopted:    map[string]bool{},
		runners:    map[string]string{},
		groups:     map[string]string{},
		components: map[string]string{},
		sources:    map[string]string{},
		users:      map[string]string{},
		rotas:      map[string]string{},
	}
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		if err := s.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		runners, err := s.Store.Runners(ctx)
		if err != nil {
			return err
		}
		for _, r := range runners {
			if r.RevokedAt == nil {
				a.runners[r.Name] = r.ID
			}
		}
		f.validate(s.Deps, a.runners)
		if err := errors.Join(f.errors...); err != nil {
			return err
		}
		raw, _, err := s.Store.Setting(ctx, adoptionKey)
		if err != nil {
			return err
		}
		if raw != nil {
			if err := json.Unmarshal(raw, &a.adopted); err != nil {
				return err
			}
		}
		a.hashes, err = s.Store.ConfigTokenHashes(ctx)
		if err != nil {
			return err
		}
		for _, fn := range []func(context.Context) error{a.infrastructure, a.setSources, a.setMonitors, a.setRules, a.setUsers, a.onCall, a.knowledge, a.sectionsAndSettings} {
			if err := fn(ctx); err != nil {
				return err
			}
		}
		if dry {
			return errDryRollback
		}
		if len(a.plan) == 0 {
			return nil
		}
		if err := s.Store.PutSetting(ctx, adoptionKey, a.adopted, true); err != nil {
			return err
		}
		if s.Signals != nil {
			if err := s.Signals.ApplyRules(ctx); err != nil {
				return err
			}
		}
		if s.Projector != nil {
			if err := s.Projector.Recompute(ctx); err != nil {
				return err
			}
		}
		if s.Publisher != nil {
			for _, event := range []string{core.EventComponentsChanged, core.EventSettingsChanged, core.EventCheckChanged} {
				if err := s.Publisher.Publish(ctx, event, "", "", nil); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDryRollback) {
		return nil, err
	}
	slices.Sort(a.plan)
	return a.plan, nil
}

func (a *apply) change(label, key string, managed, changed bool) bool {
	switch {
	case key == "":
		a.plan = append(a.plan, "Create "+label)
	case !managed:
		a.plan = append(a.plan, "Adopt "+label)
		a.adopted[key] = true
	case changed:
		a.plan = append(a.plan, "Update "+label)
	default:
		return false
	}
	return true
}

func (a *apply) remove(label, key string, keep bool) bool {
	if a.adopted[key] || keep {
		delete(a.adopted, key)
		a.plan = append(a.plan, "Keep "+label+" and stop managing it")
		return false
	}
	a.plan = append(a.plan, "Remove "+label)
	return true
}

func index[T any](rows []T, key func(T) string) map[string]T {
	m := map[string]T{}
	for _, row := range rows {
		m[key(row)] = row
	}
	return m
}

func ref(m map[string]string, key string) *string {
	if key == "" {
		return nil
	}
	v := m[key]
	return &v
}
