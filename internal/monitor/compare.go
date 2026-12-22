package monitor

import (
	"context"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// settled is how long two tools have to say different things before that's worth a word. They
// don't look at the same moment.
const settled = 2 * time.Minute

// others finds what monitors are compared with. It reads the checks of each kind of tool once.
type others struct {
	*Service
	kinds map[string]tool
}

func (o others) of(ctx context.Context, m domain.Monitor) (tool, *domain.Check, error) {
	kind := m.ComparedWith.Kind
	t, ok := o.kinds[kind]
	if !ok {
		var err error
		if t, err = o.tool(ctx, kind); err != nil {
			return t, nil, err
		}
		o.kinds[kind] = t
	}
	c, err := o.oldCheck(ctx, t, *m.ComparedWith)
	return t, c, err
}

// Comparisons returns every monitor that still runs beside the tool it came from.
func (s *Service) Comparisons(ctx context.Context) ([]core.Comparison, error) {
	list, err := s.Store.Monitors(ctx)
	if err != nil {
		return nil, err
	}
	now, find, out := s.Clock.Now(), others{s, map[string]tool{}}, []core.Comparison{}
	for _, m := range list {
		if !m.Comparing {
			continue
		}
		ours, err := s.Store.Check(ctx, m.CheckID)
		if err != nil {
			return nil, err
		}
		v := core.Comparison{
			MonitorID: m.ID, State: ours.State, Since: ours.StateSince, Kind: domain.SourceKind(m.ComparedWith.Kind),
			NoReport: m.Kind == domain.MonitorHeartbeat && m.LastRunAt == nil,
		}
		from, c, err := find.of(ctx, m)
		if err != nil {
			return nil, err
		}
		if c != nil {
			v.Other = &core.OtherCheck{ID: c.ID, Name: c.Name, Source: from.sources[c.SourceID].Name, State: c.State, Since: c.StateSince, Muted: c.Muted, InIncident: c.IncidentID != nil}
			since := ours.StateSince
			if c.StateSince.After(since) {
				since = c.StateSince
			}
			known := ours.State != domain.CheckUnknown && c.State != domain.CheckUnknown
			if known && ours.State != c.State && now.Sub(since) >= settled {
				v.DifferSince = &since
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// Use has monitors count that ran beside another tool. With muteOld, the tool's own checks no
// longer do, and what can't change places yet stays as it is. The caller holds the lock for
// edits, and works out the state of the components afterwards.
func (s *Service) Use(ctx context.Context, by domain.Actor, ids []string, muteOld bool) ([]core.UsedMonitor, error) {
	find, out := others{s, map[string]tool{}}, make([]core.UsedMonitor, len(ids))
	err := s.Store.Tx(ctx, func(ctx context.Context) error {
		for i, monitorID := range ids {
			m, err := s.Store.LockMonitor(ctx, monitorID)
			if err != nil {
				return err
			}
			if out[i], err = s.use(ctx, by, find, m, muteOld); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *Service) use(ctx context.Context, by domain.Actor, find others, m domain.Monitor, muteOld bool) (core.UsedMonitor, error) {
	v := core.UsedMonitor{ID: m.ID, Name: m.Name}
	switch {
	case !m.Comparing:
		v.Note = "It isn't compared with anything any more."
		return v, nil
	case m.Managed:
		v.Note = "It comes from your config files. Take muted: true out there."
		return v, nil
	}
	c, err := s.Store.Check(ctx, m.CheckID)
	if err != nil {
		return v, err
	}
	if muteOld {
		name := m.ComparedWith.Kind
		if d, err := importerOf(name); err == nil {
			name = d.Name
		}
		_, old, err := find.of(ctx, m)
		switch {
		case err != nil:
			return v, err
		case !m.Enabled:
			v.Note = fmt.Sprintf("It's switched off, so nothing would watch this without %s.", name)
			return v, nil
		case c.State == domain.CheckUnknown:
			v.Note = fmt.Sprintf("Firstline doesn't know yet how it is, so nothing would watch this without %s.", name)
			return v, nil
		case old == nil:
			v.Note = fmt.Sprintf("%s hasn't told Firstline about it yet, so there was nothing to switch off. Stop it there, or both will alert.", name)
		case old.IncidentID != nil:
			v.Note = fmt.Sprintf("The check from %s is part of an open incident, and switching it off would look like a recovery.", name)
			return v, nil
		default:
			old.Muted, old.Configured = true, true
			if err := s.Store.ConfigureCheck(ctx, old); err != nil {
				return v, err
			}
			if err := s.Store.AppendAudit(ctx, by, "check.configure", "check", old.ID, old.Name, map[string]bool{"muted": true}); err != nil {
				return v, err
			}
			if err := s.Publisher.Publish(ctx, core.EventCheckChanged, "", old.ID, nil); err != nil {
				return v, err
			}
		}
	}
	c.Muted = false
	if err := s.Store.ConfigureCheck(ctx, &c); err != nil {
		return v, err
	}
	v.Used = true
	return v, s.audit(ctx, by, "use", m)
}
