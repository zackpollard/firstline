package configfile

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
)

func (a *apply) setSources(ctx context.Context) error {
	rows, err := a.Store.Sources(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(s domain.Source) string { return s.Name })
	renamed := renames(a.files.sources, func(v source) (string, []string) { return v.Name, []string{tokenHash(v.Token)} },
		rows, func(s domain.Source) (string, []string) { return s.Name, []string{a.hashes[s.ID]} })
	for _, x := range a.files.sources {
		v := x.v
		old, ok := existing[v.Name]
		if !ok {
			old = existing[renamed[v.Name]]
		}
		if x.skip {
			a.sources[v.Name] = old.ID
			delete(existing, old.Name)
			continue
		}
		if old.ID != "" && old.Kind != v.Kind {
			return fmt.Errorf("%s:%d: Source %s can't change its kind from %s: give the new one another name and token", x.pos.file, x.pos.line, v.Name, old.Kind)
		}
		want, err := v.source()
		if err != nil {
			return err
		}
		src := old
		src.Name, src.Kind, src.Config, src.Enabled, src.Managed = want.Name, want.Kind, want.Config, want.Enabled, true
		src.TokenHint = id.Hint(v.Token)
		hash := id.Hash(v.Token)
		if a.change(called("source", v.Name, old.Name), src.ID, old.Managed, !reflect.DeepEqual(old, src) || a.hashes[src.ID] != hash) {
			if src.ID == "" {
				err = a.Store.CreateSource(ctx, &src, hash)
			} else {
				err = a.Store.ConfigSource(ctx, src, hash)
			}
			if err != nil {
				return saveError(x.pos, "source "+v.Name, err)
			}
		}
		a.sources[src.Name] = src.ID
		delete(existing, old.Name)
	}
	for _, src := range existing {
		if !src.Managed || src.ID == domain.BuiltinSourceID {
			continue
		}
		if err := a.dropSource(ctx, src); err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) dropSource(ctx context.Context, src domain.Source) error {
	history, err := a.Store.ConfigSourceInIncidents(ctx, src.ID)
	if err != nil {
		return err
	}
	src.Managed = false
	if history && !a.adopted[src.ID] {
		a.disable("source "+src.Name+", which is part of past incidents", src.ID)
		src.Enabled = false
		return a.Store.ConfigSource(ctx, src, a.hashes[src.ID])
	}
	if a.remove("source "+src.Name, src.ID, false) {
		return a.Store.DeleteSource(ctx, src.ID)
	}
	return a.Store.UpdateSource(ctx, &src)
}

func tokenHash(token string) string {
	if token == "" {
		return ""
	}
	return id.Hash(token)
}

// renames finds objects whose token or slug moved to a new name in the files, and maps the new
// name to the old one. They're the same object, so what they saw stays with them.
func renames[F, R any](files []item[F], file func(F) (name string, marks []string), rows []R, row func(R) (name string, marks []string)) map[string]string {
	named, byMark := map[string]bool{}, map[string]string{}
	for _, x := range files {
		name, _ := file(x.v)
		named[name] = true
	}
	for _, r := range rows {
		name, marks := row(r)
		if named[name] {
			continue
		}
		for _, mark := range marks {
			byMark[mark] = name
		}
	}
	delete(byMark, "")
	out := map[string]string{}
	for _, x := range files {
		name, marks := file(x.v)
		for _, mark := range marks {
			if old := byMark[mark]; old != "" {
				out[name] = old
				break
			}
		}
	}
	return out
}

func called(kind, name, old string) string {
	if old != "" && old != name {
		return kind + " " + name + ", called " + old + " before"
	}
	return kind + " " + name
}

func (a *apply) setMonitors(ctx context.Context) error {
	rows, err := a.Store.Monitors(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(m domain.Monitor) string { return m.Name })
	renamed := renames(a.files.monitors, func(v monitor) (string, []string) { return v.Name, []string{tokenHash(v.Token), v.Slug} },
		rows, func(m domain.Monitor) (string, []string) { return m.Name, []string{a.hashes[m.ID], m.Slug} })
	for _, x := range a.files.monitors {
		v := x.v
		old, ok := existing[v.Name]
		if !ok {
			old = existing[renamed[v.Name]]
		}
		var check domain.Check
		if old.ID != "" {
			if old.Kind != v.Kind {
				return fmt.Errorf("%s:%d: Monitor %s can't change its kind from %s: give the new one another name", x.pos.file, x.pos.line, v.Name, old.Kind)
			}
			check, err = a.Store.Check(ctx, old.CheckID)
			if err != nil {
				return err
			}
		}
		want := v.monitor()
		m := old
		m.Kind, m.Name, m.Config, m.Slug, m.Enabled, m.Managed = want.Kind, want.Name, want.Config, want.Slug, want.Enabled, true
		m.IntervalSeconds, m.TimeoutSeconds, m.FailuresToFire = want.IntervalSeconds, want.TimeoutSeconds, want.FailuresToFire
		m.RunnerID = ref(a.runners, v.Runner)
		if m.Config.IgnoreUnfinished == nil {
			m.Config.IgnoreUnfinished = old.Config.IgnoreUnfinished
		}
		c := check
		c.Name, c.Managed, c.ComponentID, c.GraceSeconds, c.Impact, c.Muted = m.Name, true, ref(a.components, v.Component), v.GraceSeconds, v.Impact, v.Muted
		var hash *string
		if v.Token != "" { // without one, jobs that use an old address still get through
			m.TokenHint, hash = id.Hint(v.Token), new(id.Hash(v.Token))
		}
		changed := !reflect.DeepEqual(old, m) || !reflect.DeepEqual(check, c) || hash != nil && a.hashes[m.ID] != *hash
		if a.change(called("monitor", v.Name, old.Name), m.ID, old.Managed, changed) {
			if err := a.saveMonitor(ctx, old, m, c, hash); err != nil {
				return saveError(x.pos, "monitor "+v.Name, err)
			}
		}
		delete(existing, old.Name)
	}
	for _, m := range existing {
		if !m.Managed {
			continue
		}
		if err := a.dropMonitor(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

func saveError(pos position, what string, err error) error {
	if errors.Is(err, domain.ErrConflict) {
		return fmt.Errorf("%s:%d: The name, slug or token of %s already belongs to another one: %w", pos.file, pos.line, what, err)
	}
	return fmt.Errorf("%s:%d: Save %s: %w", pos.file, pos.line, what, err)
}

// saveMonitor also sets when the monitor runs next.
func (a *apply) saveMonitor(ctx context.Context, old, m domain.Monitor, c domain.Check, hash *string) error {
	now := a.Clock.Now()
	m.UpdatedAt, m.NextRunAt = now, now
	if !m.Enabled {
		m.Failures = 0
	}
	if m.Kind == domain.MonitorHeartbeat {
		m.NextRunAt = m.DueAfterEdit(old, now)
	}
	return a.Store.ConfigPutMonitor(ctx, m, c, hash)
}

func (a *apply) dropMonitor(ctx context.Context, m domain.Monitor) error {
	history, err := a.Store.MonitorInIncidents(ctx, m.ID, m.CertificateKey())
	if err != nil {
		return err
	}
	if history && !a.adopted[m.ID] {
		a.disable("monitor "+m.Name+", which is part of past incidents", m.ID)
		c, err := a.Store.Check(ctx, m.CheckID)
		if err != nil {
			return err
		}
		old := m
		m.Enabled, m.Managed, c.Managed, c.Configured = false, false, false, true
		m.Slug = "" // another one can have it
		return a.saveMonitor(ctx, old, m, c, nil)
	}
	if a.remove("monitor "+m.Name, m.ID, false) {
		return a.Store.DeleteMonitor(ctx, m)
	}
	return a.Store.ConfigReleaseMonitor(ctx, m)
}

func (a *apply) setPingKey(ctx context.Context) error {
	current, hash, err := a.Store.PingKey(ctx)
	if err != nil {
		return err
	}
	if a.pingKey != nil {
		name := store.PingKeySetting
		if hash == "" {
			name = ""
		}
		if a.change("ping key", name, current.Managed, hash != id.Hash(a.pingKey.v)) {
			return a.Store.PutPingKey(ctx, a.pingKey.v, true)
		}
		return nil
	}
	if !current.Managed {
		return nil
	}
	if a.remove("ping key", store.PingKeySetting, false) {
		return a.Store.ConfigRemoveSetting(ctx, store.PingKeySetting)
	}
	return a.Store.ReleasePingKey(ctx)
}

func (a *apply) setRules(ctx context.Context) error {
	checks, err := a.Store.CheckRules(ctx)
	if err != nil {
		return err
	}
	var desired, console []domain.CheckRule
	for _, x := range a.checks {
		v := x.v
		if v.Source != "" && a.sources[v.Source] == "" {
			continue // it was skipped, and never existed here
		}
		if v.MatchLabels == nil {
			v.MatchLabels = map[string]string{}
		}
		desired = append(desired, domain.CheckRule{
			SourceID:     ref(a.sources, v.Source),
			ComponentID:  ref(a.components, v.Component),
			MatchName:    v.MatchName,
			MatchLabels:  v.MatchLabels,
			Impact:       v.Impact,
			GraceSeconds: v.GraceSeconds,
			Muted:        v.Muted,
			Managed:      true,
		})
	}
	var managed []domain.CheckRule
	for _, r := range checks {
		if !r.Managed {
			console = append(console, r)
			continue
		}
		r.ID, r.Position, r.CreatedAt, r.UpdatedAt = "", 0, time.Time{}, time.Time{}
		managed = append(managed, r)
	}
	if !reflect.DeepEqual(managed, desired) {
		a.rulesPlan("check rules", len(managed), len(desired))
		if err := a.Store.ReplaceCheckRules(ctx, append(desired, console...)); err != nil {
			return err
		}
	}
	return a.policyRules(ctx)
}

func (a *apply) rulesPlan(name string, old, count int) {
	action := "Update "
	if old == 0 {
		action = "Create "
	} else if count == 0 {
		action = "Remove "
	}
	a.plan = append(a.plan, action+name)
}
