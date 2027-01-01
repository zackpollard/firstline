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
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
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
	// Plugins installs the plugins that the files name. Without it they can't have code.
	Plugins *plugins.Service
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

type Service struct {
	Deps
	found          atomic.Pointer[findings]
	checked        map[string]string
	problemPending bool
}

func New(d Deps) *Service {
	if d.ValidateMonitor == nil || d.ValidateSource == nil || d.ValidateChannel == nil {
		panic("configfile: Deps needs ValidateMonitor, ValidateSource and ValidateChannel")
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &Service{Deps: d}
}

// Plan lists what an apply changes, or would change, in words.
type Plan []string

func (p Plan) Lines() []string { return p }

func (s *Service) Apply(ctx context.Context, dir string, dryRun bool) (Plan, error) {
	data, err := readDir(dir)
	if err != nil {
		return nil, err
	}
	plan, _, err := s.apply(ctx, dir, data, dryRun, true)
	return plan, err
}

// findings is what an apply had to say, for the console.
type findings struct{ problem, skipped string }

func (s *Service) findings() findings {
	if v := s.found.Load(); v != nil {
		return *v
	}
	return findings{}
}

// Problem is read by the console while Watch runs.
func (s *Service) Problem() string { return s.findings().problem }

// Skipped names what the files want from integrations that this version doesn't have. The rest
// of the files was applied.
func (s *Service) Skipped() string { return s.findings().skipped }

// Load checks the files before setup is announced. Watch continues from here.
func (s *Service) Load(ctx context.Context, dir string) {
	data, err := readDir(dir)
	s.check(ctx, dir, data, err)
}

func (s *Service) check(ctx context.Context, dir string, data map[string]string, err error) {
	s.checked = data
	previous := s.findings()
	var plan Plan
	var now findings
	if err == nil {
		plan, now.skipped, err = s.apply(ctx, dir, data, false, false)
	}
	if ctx.Err() != nil && err != nil {
		return
	}
	if err != nil {
		// What was skipped before still is.
		now = findings{err.Error(), previous.skipped}
	}
	s.found.Store(&now)
	if now.problem != "" && now.problem != previous.problem {
		s.Log.Error("Could not apply configuration files, so nothing was changed", "error", err)
	}
	if now.skipped != "" && now.skipped != previous.skipped {
		s.Log.Error("Firstline doesn't have everything that the configuration files name. The rest was applied", "skipped", now.skipped)
	}
	if len(plan) > 0 {
		s.Log.Info("Applied configuration files", "changes", plan)
		// The apply already published settings.changed in its transaction.
		s.problemPending = false
		return
	}
	if now == previous && !s.problemPending || s.Publisher == nil {
		return
	}
	// Only admins may read the problem. The event just prompts a refresh.
	err = s.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", nil)
	s.problemPending = err != nil
	if err != nil {
		s.Log.Warn("Could not announce the configuration problem change", "error", err)
	}
}

// Watch waits for two identical reads before accepting an edit. Every 30
// seconds compare the desired rows again: another apply may have changed
// them, or a missing runner may have enrolled.
func (s *Service) Watch(ctx context.Context, dir string) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	return s.watch(ctx, dir, ticker.C)
}

func (s *Service) watch(ctx context.Context, dir string, ticks <-chan time.Time) error {
	var seen map[string]string
	for n := 0; ; n++ {
		data, err := readDir(dir)
		stable := seen != nil && maps.Equal(data, seen)
		if err != nil || stable && (s.checked == nil || !maps.Equal(data, s.checked) || n%30 == 0) {
			s.check(ctx, dir, data, err)
		}
		seen = data
		select {
		case <-ctx.Done():
			return nil
		case <-ticks:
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
	adopted map[string]bool
	// released are the components that go back to the console in this apply.
	released   []string
	runners    map[string]string
	groups     map[string]string
	components map[string]string
	sources    map[string]string
	users      map[string]string
	rotas      map[string]string
	hashes     map[string]string
	pinned     []pluginFile
	// requestUsableBefore says which requests a monitor could use before this apply, by name.
	// A monitor that's on and not in the files fails the apply only when this apply takes its
	// usable request away.
	requestUsableBefore map[string]bool
	changed             []pluginFile // the pinned ones that this apply installs or updates
	// kinds are the secret stores of the pinned plugins. They come before those that run in this process.
	kinds map[string]secretstores.Definition
}

const adoptionKey = "configfile.adopted"

var errDryRollback = errors.New("dry run completed")

// apply also returns what it skipped. With strict, that's an error instead.
func (s *Service) apply(ctx context.Context, dir string, data map[string]string, dry, strict bool) (plan Plan, skipped string, err error) {
	var a *apply
	// This can take a while, and nobody else can write during a transaction.
	pinned, problems := s.pluginFiles(ctx, dir, parse(data, strict).plugins)
	err = s.Store.RetryTx(ctx, func(ctx context.Context) error {
		f := parse(data, strict)
		f.errors = append(f.errors, problems...)
		if !f.defined && len(f.errors) == 0 {
			return fmt.Errorf("%s defines nothing, which is also what a failed mount looks like. To remove everything the files created, leave one file that says components: []", dir)
		}
		a = &apply{
			Service:             s,
			files:               f,
			adopted:             map[string]bool{},
			runners:             map[string]string{},
			groups:              map[string]string{},
			components:          map[string]string{},
			sources:             map[string]string{},
			users:               map[string]string{},
			rotas:               map[string]string{},
			requestUsableBefore: map[string]bool{},
			pinned:              pinned,
		}
		if err := s.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		// A preview may run before the first server has created the monitor source.
		if dry {
			if err := s.Store.EnsureBuiltinSource(ctx); err != nil {
				return err
			}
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
		if a.kinds, err = storesOf(ctx, s.installs(), pinned); err != nil {
			return err
		}
		f.validate(s.Deps, a.requestService(), a.runners)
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
		shown, err := a.publicNames(ctx)
		if err != nil {
			return err
		}
		for _, fn := range []func(context.Context) error{a.setPlugins, a.infrastructure, a.setSources, a.setMonitors, a.setPingKey, a.setRules, a.setUsers, a.onCall, a.knowledge, a.repositories, a.namedRequests, a.pluginsSuit, a.checkAppReports, a.sectionsAndSettings} {
			if err := fn(ctx); err != nil {
				return err
			}
		}
		if err := a.keepPrivate(ctx, shown); err != nil {
			return err
		}
		if dry {
			return errDryRollback
		}
		if len(a.plan) == 0 {
			return nil
		}
		if err := s.Store.PutSetting(ctx, adoptionKey, a.adopted, false); err != nil {
			return err
		}
		// Set the findings before waking subscribers to the apply events.
		now := findings{skipped: a.said()}
		s.Store.AfterCommit(ctx, func() { s.found.Store(&now) })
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
		return nil, "", err
	}
	if !dry && len(a.plan) > 0 {
		// It's saved. Whatever looks at the plugins next makes up for a failure.
		if err := s.installs().Sync(ctx); err != nil {
			s.Log.Warn("Could not look which plugins are installed", "error", err)
		}
	}
	slices.Sort(a.plan)
	return a.plan, a.said(), nil
}

func (f *files) said() string {
	if err := errors.Join(f.skipped...); err != nil {
		return err.Error()
	}
	return ""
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
