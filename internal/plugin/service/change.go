package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
)

// What to do with an item.
const (
	Add     = "add"
	Replace = "replace"
	Keep    = "keep"
)

// Pick is one decision about an item.
type Pick struct {
	content.Key
	Do        string `json:"do" enum:"add,replace,keep"`
	Overwrite bool   `json:"overwrite,omitempty" doc:"Replace it although somebody changed it here"`
	// For a check rule.
	ComponentID *string `json:"componentId,omitempty" doc:"The component that a check rule's checks belong to"`
	// For a request.
	Monitors []string `json:"monitors,omitempty" maxItems:"500" doc:"The app reports that send it, as they were shown"`
	// For a monitor.
	Running    bool   `json:"running,omitempty" doc:"The monitor was on when shown"`
	RequestSum string `json:"requestSum,omitempty" doc:"The digest of the request as shown for the monitor"`
	// For a tool server.
	Suggested bool `json:"suggested,omitempty" doc:"Let its tools do what the plugin suggests. Otherwise each one counts as dangerous, and the policy decides about those"`
}

// SecretAnswer is what somebody gave for a secret field: one that's stored already, or a value.
type SecretAnswer struct {
	Use   string `json:"use,omitempty" doc:"The name of a stored secret"`
	Value string `json:"value,omitempty" doc:"A new one. It's never returned"`
}

// Order is a file that somebody agreed to, and what they want of it.
type Order struct {
	File      string                  `json:"file"`
	SHA256    string                  `json:"sha256" doc:"As it was shown"`
	Agreement string                  `json:"agreement" doc:"As it was shown"`
	Origin    string                  `json:"origin,omitempty" maxLength:"300" doc:"Where the file came from"`
	Picks     []Pick                  `json:"picks,omitempty"`
	Values    map[string]string       `json:"values,omitempty" doc:"What was entered for the fields that aren't secret"`
	Secrets   map[string]SecretAnswer `json:"secrets,omitempty"`
}

// Changed is what a removal or going back left alone.
type Changed struct {
	Kept []Kept `json:"kept" doc:"What stays as it is"`
}

type Kept struct {
	content.Key
	Title string `json:"title" doc:"What the copy is called here"`
	Why   string `json:"why"`
}

const (
	whyChanged = "somebody changed it"
	whyManaged = "the config files have it"
	whySetUp   = "somebody has set it up since"
)

// kept says why a copy has to stay, or nothing.
func (h *installed) kept(row domain.PluginItem) string {
	switch sum, _ := h.sum(row.Kind, row.ItemID); {
	case h.managed(row.Kind, row.ItemID):
		return whyManaged
	case sum != row.SHA256:
		return whyChanged
	}
	return ""
}

// setUp reports whether somebody uses a copy that came with an update: a request that they let run or
// gave a runner, a runbook they took over, a monitor they turned on or a server they set up. That
// isn't a change of the copy, but going back mustn't take it from them.
func (h *installed) setUp(kind, id string) bool {
	switch kind {
	case content.Request:
		r, _ := h.request(id)
		return r.Runner != "" || r.Ask == "policy"
	case content.Runbook:
		r := h.runbooks[id]
		return r.ID != "" && (!r.Draft || len(r.Components) > 0)
	case content.Monitor:
		m, _ := h.monitor(id)
		return m.Enabled || m.LastRunAt != nil
	case content.ToolServer:
		m := h.servers[id]
		return m.Enabled || m.HeadersEnc != ""
	}
	return false
}

// settle gives what's restored the settings that an update never touches, as they are now.
func (h *installed) settle(v previous) {
	switch {
	case v.Request != nil:
		if now, here := h.request(v.Request.Name); here {
			v.Request.Runner = now.Runner
		}
	case v.Runbook != nil:
		if now, here := h.runbooks[v.Runbook.ID]; here {
			v.Runbook.Components = now.Components
		}
	case v.Rule != nil:
		if now, at := h.rule(v.Rule.ID); at >= 0 {
			v.Rule.SourceID, v.Rule.ComponentID = now.SourceID, now.ComponentID
		}
	}
}

// agreed reads the file again, and refuses one that isn't what was shown.
func (o Order) agreed() (*file.File, []content.Line, error) {
	f, err := read([]byte(o.File))
	if err != nil {
		return nil, nil, err
	}
	lines := content.Lines(f)
	if o.SHA256 != file.Digest([]byte(o.File)) || o.Agreement != content.Digest(lines) {
		return nil, nil, domain.Conflict("This isn't the file that you were shown. Look at it again before you install it.")
	}
	return f, lines, nil
}

// change runs one change of a plugin, and then has this process follow it. It takes turns with config files and with
// every other edit.
func (s *Service) change(ctx context.Context, do func(context.Context) error) error {
	err := s.Store.RetryTx(ctx, func(ctx context.Context) error {
		if err := s.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		return do(ctx)
	})
	if err != nil {
		return err
	}
	// It's saved, so whoever asked hears of that. The next look at the database makes up for one that fails.
	if err := s.Sync(ctx); err != nil && s.Code != nil {
		s.Code.log.Warn("Could not look which plugins are installed", "error", err)
	}
	return nil
}

// ready says why a file can't be installed here.
func (s *Service) ready(ctx context.Context, f *file.File) error {
	err := s.fits(ctx, f)
	if errors.Is(err, run.ErrUnlocked) {
		return domain.Conflict("%s", cannotRun)
	}
	return err
}

func (s *Service) Install(ctx context.Context, by domain.Actor, o Order) (*Detail, error) {
	f, lines, err := o.agreed()
	if err != nil {
		return nil, err
	}
	if err := s.ready(ctx, f); err != nil {
		return nil, err
	}
	err = s.change(ctx, func(ctx context.Context) error {
		if _, err := s.Store.Plugin(ctx, f.ID); err == nil {
			return domain.Conflict("%s is installed already. Update it on its page.", f.ID)
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		p := domain.Plugin{ID: f.ID, Enabled: true}
		return s.put(ctx, by, "install", p, nil, f, lines, o)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, f.ID)
}

// Update puts another file in the place of the installed one, or picks more from the same one.
func (s *Service) Update(ctx context.Context, by domain.Actor, id, installed string, o Order) (*Detail, error) {
	f, lines, err := o.agreed()
	if err != nil {
		return nil, err
	}
	if f.ID != id {
		return nil, domain.Invalid("file", "is another plugin, %s. Install it on its own.", f.ID)
	}
	if o.SHA256 != installed {
		if err := s.ready(ctx, f); err != nil {
			return nil, err
		}
	}
	err = s.change(ctx, func(ctx context.Context) error {
		p, err := s.Store.Plugin(ctx, id)
		if err != nil {
			return err
		}
		if p.SHA256 != installed {
			return domain.Conflict("Somebody changed %s meanwhile. Look at it again.", id)
		}
		if p.Managed && o.SHA256 != p.SHA256 {
			return domain.ErrManaged
		}
		have := s.open(p)
		return s.put(ctx, by, "update", p, &have, f, lines, o)
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// put stores the file with what was agreed to, and carries out the picks.
func (s *Service) put(ctx context.Context, by domain.Actor, action string, p domain.Plugin, before *opened, f *file.File, lines []content.Line, o Order) error {
	g := s.grantFor(f, o.SHA256, lines, by)
	g.Values, g.Secrets = map[string]string{}, map[string]string{}
	other := before != nil && before.SHA256 != o.SHA256
	if before != nil {
		maps.Copy(g.Values, before.grant.Values)
		maps.Copy(g.Secrets, before.grant.Secrets)
		if !other && before.problem == "" {
			g.Who, g.At = before.grant.Who, before.grant.At // nothing new was agreed to
		}
	}
	if other {
		p.BeforeFile, p.BeforeGrantEnc = p.File, p.GrantEnc
		if before.problem != "" {
			p.BeforeFile, p.BeforeGrantEnc = "", ""
		}
	}
	var err error
	if g.Lineage, err = s.lineage(ctx, f, o.SHA256, before); err != nil {
		return err
	}
	if g.Lineage == "" {
		g.Lineage = id.New("lin")
	}
	origin := o.Origin
	if origin == "" {
		origin = "upload"
	}
	if before == nil || other || before.problem != "" {
		p.Origin = domain.Visible(origin)
	}
	g.Origin = p.Origin
	p.Version, p.SHA256, p.File, p.GrantEnc = f.Version, o.SHA256, o.File, ""
	// The items refer to it, so it has to be there first.
	if err := s.Store.PutPlugin(ctx, &p); err != nil {
		return err
	}
	c, err := s.begin(ctx, by, p, f, &g)
	if err != nil {
		return err
	}
	if other {
		if err := s.suits(c.have, f, before.grant.Lineage); err != nil {
			return err
		}
		c.updating = p.BeforeFile != ""
		if err := c.rememberAll(ctx); err != nil {
			return err
		}
	}
	if err := c.pick(ctx, o); err != nil {
		return err
	}
	if err := c.finish(ctx); err != nil {
		return err
	}
	if p.GrantEnc, err = s.Box.SealJSON(sealContext(p.ID), g); err != nil {
		return err
	}
	if err := s.Store.PutPlugin(ctx, &p); err != nil {
		return err
	}
	return s.audit(ctx, by, action, p, c.did)
}

// Back restores the file from before the last update, and the copies that nobody changed since. What
// somebody added after the update stays. installed and before are the two files as they were shown.
func (s *Service) Back(ctx context.Context, by domain.Actor, id, installed, before string) (*Changed, error) {
	out := &Changed{}
	err := s.change(ctx, func(ctx context.Context) error {
		p, err := s.Store.Plugin(ctx, id)
		if err != nil {
			return err
		}
		if p.Managed {
			return domain.ErrManaged
		}
		f, earlier, problem := s.check(id, p.BeforeFile, p.BeforeGrantEnc)
		if p.BeforeFile == "" || problem != "" {
			return domain.Conflict("There's no earlier version of %s to go back to.", id)
		}
		if p.SHA256 != installed || earlier.SHA256 != before {
			return domain.Conflict("Somebody changed %s meanwhile. Look at it again.", id)
		}
		c, err := s.begin(ctx, by, p, f, nil)
		if err != nil {
			return err
		}
		if err := s.suits(c.have, f, s.open(p).grant.Lineage); err != nil {
			return err
		}
		if out.Kept, err = c.back(ctx); err != nil {
			return err
		}
		if err := c.finish(ctx); err != nil {
			return err
		}
		p.Version, p.SHA256, p.Origin = f.Version, earlier.SHA256, earlier.Origin
		p.File, p.GrantEnc, p.BeforeFile, p.BeforeGrantEnc = p.BeforeFile, p.BeforeGrantEnc, "", ""
		if err := s.Store.PutPlugin(ctx, &p); err != nil {
			return err
		}
		return s.audit(ctx, by, "back", p, c.did)
	})
	return out, err
}

// Enable switches a plugin on or off. What came from it stays, but doesn't count while it's off.
func (s *Service) Enable(ctx context.Context, by domain.Actor, id string, on bool) error {
	return s.change(ctx, func(ctx context.Context) error {
		p, err := s.Store.Plugin(ctx, id)
		if err != nil {
			return err
		}
		if p.Managed {
			return domain.ErrManaged
		}
		if p.Enabled == on {
			return nil
		}
		p.Enabled = on
		if err := s.Store.PutPlugin(ctx, &p); err != nil {
			return err
		}
		if err := s.ApplyRules(ctx); err != nil {
			return err
		}
		action := "disable"
		if on {
			action = "enable"
		}
		return s.audit(ctx, by, action, p, nil)
	})
}

// Remove forgets a plugin, and deletes the copies that are named, unless somebody changed them.
// The others stay, and count again if the plugin was switched off.
// installed is the file as it was shown, and updated is when the plugin last changed: what somebody
// added since from the same file would stay, and count again if the plugin was off.
func (s *Service) Remove(ctx context.Context, by domain.Actor, id, installed string, updated time.Time, remove []content.Key) (*Changed, error) {
	out := &Changed{}
	err := s.change(ctx, func(ctx context.Context) error {
		p, err := s.Store.Plugin(ctx, id)
		if err != nil {
			return err
		}
		if p.Managed {
			return domain.ErrManaged
		}
		if p.SHA256 != installed || p.UpdatedAt.UnixMilli() != updated.UnixMilli() {
			return domain.Conflict("Somebody changed %s meanwhile. Look at it again.", id)
		}
		c, err := s.begin(ctx, by, p, nil, nil)
		if err != nil {
			return err
		}
		out.Kept = []Kept{}
		// A request may go only after the last monitor that sends it.
		slices.SortStableFunc(remove, monitorsFirst)
		for _, key := range remove {
			row, ok := c.rows[key]
			if !ok || key.Kind == secretItem {
				return domain.Invalid("delete", "names %s, which didn't come from %s", file.Quote(key.Name), id)
			}
			item, here := c.have.copy(row.Kind, row.ItemID)
			if !here {
				continue
			}
			if why := cmp.Or(c.have.kept(row), c.have.sentBy(row.Kind, row.ItemID)); why != "" {
				out.Kept = append(out.Kept, c.stays(row, why))
				continue
			}
			if m, ok := item.(domain.Monitor); ok {
				history, err := s.Store.MonitorTreeInIncidents(ctx, m.ID)
				if err != nil {
					return err
				}
				if history {
					if m.Enabled {
						m.Enabled = false
						if _, err := c.monitors().Update(ctx, by, m, nil, nil); err != nil {
							return err
						}
					}
					out.Kept = append(out.Kept, c.stays(row, "it's part of past incidents, and is turned off now"))
					continue
				}
			}
			if err := c.delete(ctx, row); err != nil {
				return err
			}
		}
		if err := c.dropSecrets(ctx, slices.Collect(maps.Values(c.rows))); err != nil {
			return err
		}
		c.rulesChanged = c.rulesChanged || !p.Enabled
		if err := s.drop(ctx, p, c.have); err != nil {
			return err
		}
		if err := c.finish(ctx); err != nil {
			return err
		}
		return s.audit(ctx, by, "remove", p, c.did)
	})
	return out, err
}

func decode(raw string) (previous, error) {
	var v previous
	err := json.Unmarshal([]byte(raw), &v)
	return v, err
}
