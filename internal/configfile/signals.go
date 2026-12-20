package configfile

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (a *apply) setSources(ctx context.Context) error {
	rows, err := a.Store.Sources(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(s domain.Source) string { return s.Name })
	for _, x := range a.files.sources {
		v := x.v
		old := existing[v.Name]
		if old.ID != "" && old.Kind != v.Kind {
			return fmt.Errorf("%s:%d: Cannot change the source kind", x.pos.file, x.pos.line)
		}
		src := old
		if v.Config == nil {
			v.Config = map[string]any{}
		}
		src.Config, err = json.Marshal(v.Config)
		if err != nil {
			return err
		}
		src.Name, src.Kind, src.TokenHint, src.Enabled, src.Managed = v.Name, v.Kind, id.Hint(v.Token), enabled(v.Enabled), true
		hash := id.Hash(v.Token)
		if a.change("source "+src.Name, src.ID, old.Managed, !reflect.DeepEqual(old, src) || a.hashes[src.ID] != hash) {
			if src.ID == "" {
				err = a.Store.CreateSource(ctx, &src, hash)
			} else {
				err = a.Store.ConfigSource(ctx, src, hash)
			}
			if err != nil {
				return fmt.Errorf("%s:%d: Save source: %w", x.pos.file, x.pos.line, err)
			}
		}
		a.sources[src.Name] = src.ID
		delete(existing, src.Name)
	}
	for _, src := range existing {
		if !src.Managed || src.ID == domain.BuiltinSourceID {
			continue
		}
		if a.remove("source "+src.Name, src.ID, false) {
			err = a.Store.DeleteSource(ctx, src.ID)
		} else {
			src.Managed = false
			err = a.Store.UpdateSource(ctx, &src)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) setMonitors(ctx context.Context) error {
	rows, err := a.Store.ConfigMonitors(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(m domain.Monitor) string { return m.Name })
	for _, x := range a.files.monitors {
		v := x.v
		old := existing[v.Name]
		var check domain.Check
		if old.ID != "" {
			if old.Kind != v.Kind {
				return fmt.Errorf("%s:%d: Cannot change the monitor kind", x.pos.file, x.pos.line)
			}
			check, err = a.Store.Check(ctx, old.CheckID)
			if err != nil {
				return err
			}
		}
		if v.Timeout == 0 {
			v.Timeout = 10
		}
		if v.Failures == 0 {
			v.Failures = v.Kind.DefaultFailures()
		}
		// The JSON stored for optional empty collections omits these fields.
		if len(v.Config.Headers) == 0 {
			v.Config.Headers = nil
		}
		if len(v.Config.ExpectStatus) == 0 {
			v.Config.ExpectStatus = nil
		}
		m := domain.Monitor{
			ID:              old.ID,
			CheckID:         old.CheckID,
			Kind:            v.Kind,
			Name:            v.Name,
			Config:          v.Config,
			IntervalSeconds: v.Interval,
			TimeoutSeconds:  v.Timeout,
			FailuresToFire:  v.Failures,
			Enabled:         enabled(v.Enabled),
			Managed:         true,
			TokenHint:       id.Hint(v.Token),
		}
		c := check
		c.Name, c.Managed, c.ComponentID, c.GraceSeconds, c.Impact, c.Muted = m.Name, true, ref(a.components, v.Component), v.GraceSeconds, v.Impact, v.Muted
		changed := !reflect.DeepEqual(old, m) || !reflect.DeepEqual(check, c) || v.Token != "" && a.hashes[m.ID] != id.Hash(v.Token)
		if a.change("monitor "+m.Name, m.ID, old.Managed, changed) {
			if err := a.Store.ConfigPutMonitor(ctx, m, c, v.Token, a.Clock.Now()); err != nil {
				return err
			}
		}
		delete(existing, m.Name)
	}
	for _, m := range existing {
		if !m.Managed {
			continue
		}
		if a.remove("monitor "+m.Name, m.ID, false) {
			err = a.Store.DeleteCheck(ctx, m.CheckID)
		} else {
			err = a.Store.ConfigReleaseMonitor(ctx, m)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) setRules(ctx context.Context) error {
	checks, err := a.Store.CheckRules(ctx)
	if err != nil {
		return err
	}
	var desired, console []domain.CheckRule
	for _, x := range a.checks {
		v := x.v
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
