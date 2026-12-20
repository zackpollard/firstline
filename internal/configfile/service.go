package configfile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/url"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type Deps struct {
	Store     *store.Store
	Publisher core.Publisher
	Projector core.Projector
	Incidents core.Incidents
	Signals   core.SignalSink
	Box       *secretbox.Box
	Clock     clock.Clock
	Log       *slog.Logger
	PublicURL *url.URL
	// Lookup reads the environment, for ${VAR}.
	Lookup func(string) (string, bool)
	// OIDCIssuer is who signs people in, or empty when that's off.
	OIDCIssuer string
	// What the console lets through: monitor.Validate, ingest.ValidateSource and
	// paging.ValidateChannel. The first also fills in defaults; the last returns a summary.
	ValidateMonitor func(*domain.Monitor) error
	ValidateSource  func(domain.Source) error
	ValidateChannel func(domain.ChannelKind, json.RawMessage) (string, error)
}

type Service struct{ Deps }

func New(d Deps) *Service {
	if d.ValidateMonitor == nil || d.ValidateSource == nil || d.ValidateChannel == nil {
		panic("configfile: Deps needs ValidateMonitor, ValidateSource and ValidateChannel")
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{d}
}

// Plan lists what an apply changes, or would change, in words.
type Plan []string

func (p Plan) Lines() []string { return p }

func (s *Service) Apply(ctx context.Context, dir string, dryRun bool) (Plan, error) {
	data, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	return s.apply(ctx, dir, data, dryRun)
}

// Watch applies the files when it starts and whenever they change, until the context
// ends. Files it can't use leave everything as it is.
func (s *Service) Watch(ctx context.Context, dir string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	same := func(a, b map[string]string) bool { return a != nil && b != nil && maps.Equal(a, b) }
	var seen, tried, applied map[string]string
	var complaint string
	for n := 0; ; n++ {
		data, err := readDir(dir)
		// Files that differ from a second ago may still be half written. One that was
		// refused can become right without changing, when its runner enrols.
		ready := same(data, seen) && !same(data, applied) && (!same(data, tried) || n%30 == 0)
		seen = data
		if err == nil && ready {
			var plan Plan
			tried = data
			if plan, err = s.apply(ctx, dir, data, false); err == nil {
				applied, complaint = data, ""
				s.Log.Info("Applied configuration files", "changes", plan)
			}
		}
		if err != nil && ctx.Err() == nil && err.Error() != complaint {
			complaint = err.Error()
			s.Log.Error("Could not apply configuration files, so nothing was changed", "error", err)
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
	plan Plan
	// adopted remembers who made an object, by ID: true for one the console made, which
	// goes back to it when it leaves the files, and false for one the files made and
	// left behind, which is theirs again if it returns.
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

func (s *Service) apply(ctx context.Context, dir string, data map[string]string, dry bool) (Plan, error) {
	var a *apply
	err := s.Store.RetryTx(ctx, func(ctx context.Context) error {
		f := parse(data)
		if !f.defined && len(f.errors) == 0 {
			return fmt.Errorf("%s defines nothing, which is also what a failed mount looks like. To remove everything the files created, leave one file that says components: []", dir)
		}
		a = &apply{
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
		if s.Incidents != nil {
			if err := s.Incidents.RefreshComponents(ctx, nil); err != nil {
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
		if _, left := a.adopted[key]; left {
			delete(a.adopted, key)
		} else {
			a.adopted[key] = true
		}
	case changed:
		a.plan = append(a.plan, "Update "+label)
	default:
		return false
	}
	return true
}

// remove reports whether to delete an object that left the files. One that came from
// the console, or that has history, stays.
func (a *apply) remove(label, key string, history bool) bool {
	switch {
	case a.adopted[key]:
		delete(a.adopted, key)
	case history:
		a.adopted[key] = false
	default:
		a.plan = append(a.plan, "Remove "+label)
		return true
	}
	a.plan = append(a.plan, "Keep "+label+" and stop managing it")
	return false
}

// disable notes that the files made an object that stays but is switched off.
func (a *apply) disable(label, key string) {
	a.adopted[key] = false
	a.plan = append(a.plan, "Disable "+label)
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
