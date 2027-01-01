package service

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/monitor"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
)

func (h *installed) monitor(id string) (domain.Monitor, int) {
	i := slices.IndexFunc(h.monitors, func(m domain.Monitor) bool { return m.ID == id })
	if i < 0 {
		return domain.Monitor{}, -1
	}
	return h.monitors[i], i
}

func (h *installed) monitorTaken(name, id string) string {
	for _, m := range h.monitors {
		if m.Name == name && m.ID != id {
			return "You already have a monitor called " + name + ". Rename it first, or leave this one out."
		}
	}
	return ""
}

func monitorOf(f *file.File, name string) file.Monitor {
	i := slices.IndexFunc(f.Content.Monitors, func(m file.Monitor) bool { return m.Name == name })
	return f.Content.Monitors[i]
}

func (h *installed) reviewMonitor(it *Item, f *file.File, fill file.Filling, items []Item) {
	id := it.ItemID
	m := monitorOf(f, it.Name)
	if old, at := h.monitor(id); at >= 0 {
		it.Title, it.Running = old.Name, old.Enabled
		if old.Enabled && it.State == StateNewer {
			it.Notes = append(it.Notes, "This monitor is on. If you replace it, it sends the request and reads the answer by the new rules at once, without asking.")
		}
	}
	// Requests come first. A copy can have another name here.
	for _, r := range items {
		if r.Kind != content.Request || r.Name != m.Request {
			continue
		}
		if r.ItemID != "" && r.ItemID != m.Request {
			it.Notes = append(it.Notes, "The request "+m.Request+" is called "+r.ItemID+" here. The monitor sends that one.")
		}
		if r.ItemID == "" && r.Problem != "" || h.managed(content.Request, r.ItemID) {
			it.Problem = "This monitor needs the request " + m.Request + " from this plugin."
		} else if local, here := h.request(r.ItemID); here {
			// A copy that somebody kept through an update can differ from the file as well.
			if r.Changed || it.Running && it.State == StateNewer {
				it.Notes = append(it.Notes, "Here the request "+local.Name+" sends "+local.Method+" "+domain.Visible(local.URL)+".")
			}
			if why := requests.ForMonitor(local); r.State != StateNewer && why != "" {
				it.Problem = "It can't use this request because " + why + "."
			}
			if it.Running && it.State == StateNewer && it.Problem == "" {
				it.RequestSum = content.Sum(local)
			}
		}
		break
	}
	// On a first look the installer hasn't entered the fields yet.
	for _, name := range it.Fields {
		if _, ok := fill.Values[name]; !ok && strings.Contains(m.Name, "${"+name+"}") {
			return
		}
	}
	if why := h.monitorTaken(fill.Monitor(m).Name, id); why != "" {
		it.Problem = why
		it.RequestSum = ""
	}
}

func monitorsFirst(a, b content.Key) int {
	switch {
	case a.Kind == content.Monitor && b.Kind != content.Monitor:
		return -1
	case b.Kind == content.Monitor && a.Kind != content.Monitor:
		return 1
	default:
		return 0
	}
}

// afterBack lets the page say which of the requests an update brought would go too.
func (h installed) afterBack(rows map[content.Key]domain.PluginItem) installed {
	h.monitors = slices.Clone(h.monitors)
	for _, key := range inOrder(rows) {
		row := rows[key]
		if row.Kind != content.Monitor || row.Previous == "" || h.kept(row) != "" {
			continue
		}
		_, i := h.monitor(row.ItemID)
		if i < 0 {
			continue
		}
		if row.Previous == added && !h.setUp(row.Kind, row.ItemID) {
			h.monitors = slices.Delete(h.monitors, i, i+1)
		} else if v, err := decode(row.Previous); err == nil && v.Monitor != nil && h.cannotRestore(*v.Monitor, rows) == "" {
			h.monitors[i] = *v.Monitor
		}
	}
	return h
}

// Somebody may have taken the name or deleted the request since the update.
func (h *installed) cannotRestore(m domain.Monitor, rows map[content.Key]domain.PluginItem) string {
	if why := h.monitorTaken(m.Name, m.ID); why != "" {
		return why
	}
	r, here := h.request(m.Config.Request)
	if !here {
		return "the request " + m.Config.Request + " is gone"
	}
	now, _ := h.monitor(m.ID)
	if now.Enabled && now.Config.Request != r.Name {
		if h.requests.Plugins[r.Name].Plugin != now.Plugin {
			return "the request " + r.Name + " isn't from this plugin any more"
		}
		for _, row := range rows {
			if row.Kind == content.Request && row.ItemID == r.Name && h.kept(row) == whyChanged {
				return "the request " + r.Name + " was changed here"
			}
		}
	}
	return requests.ForMonitor(r)
}

// Requests have already been picked, but their catalog isn't saved until finish.
func (c *copier) writeMonitor(ctx context.Context, src file.Monitor, id string) (written, error) {
	m := content.ToMonitor(c.fill.Monitor(src))
	m.ID = id
	if utf8.RuneCountInString(m.Name) > 100 {
		return written{}, domain.Invalid("picks", "the monitor name can have up to 100 characters with what you entered")
	}
	if why := c.have.monitorTaken(m.Name, id); why != "" {
		return written{}, domain.Conflict("%s", why)
	}
	row := c.rows[content.Key{Kind: content.Request, Name: src.Request}]
	i := slices.IndexFunc(c.catalog.Requests, func(r requests.Request) bool { return r.Name == row.ItemID })
	if i < 0 || c.have.managed(content.Request, row.ItemID) {
		return written{}, domain.Invalid("picks", "pick the request %s from this plugin too", src.Request)
	}
	if why := requests.ForMonitor(c.catalog.Requests[i]); why != "" {
		return written{}, domain.Invalid("picks", "%s", why)
	}
	m.Config.Request = row.ItemID
	return c.putMonitor(ctx, m)
}

// Use the console's edits for the checks, the audit and the event. The request was checked
// against the catalog being saved in this transaction.
func (c *copier) monitors() *monitor.Service {
	return monitor.New(monitor.Deps{Store: c.Store, Clock: c.Clock, Publisher: c.Publisher})
}

func (c *copier) putMonitor(ctx context.Context, m domain.Monitor) (written, error) {
	old, i := c.have.monitor(m.ID)
	var saved *domain.Monitor
	var err error
	if i < 0 {
		saved, _, err = c.monitors().Create(ctx, c.by, m, core.CheckSettings{})
	} else {
		m.Enabled, m.FailuresToFire = old.Enabled, old.FailuresToFire
		saved, err = c.monitors().Update(ctx, c.by, m, nil, nil)
	}
	if err != nil {
		return written{}, err
	}
	if i < 0 {
		c.have.monitors = append(c.have.monitors, *saved)
	} else {
		c.have.monitors[i] = *saved
	}
	return written{saved.ID, *saved}, nil
}

func (c *copier) deleteMonitor(ctx context.Context, id string) error {
	if err := c.monitors().Delete(ctx, c.by, id); err != nil {
		return err
	}
	_, i := c.have.monitor(id)
	c.have.monitors = slices.Delete(c.have.monitors, i, i+1)
	return nil
}
