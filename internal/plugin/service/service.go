// Package service installs, updates and removes plugins, and copies what somebody picks from them.
package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/mcp"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/vault"
)

type Service struct {
	Store     *store.Store
	Box       *secretbox.Box
	Vault     *vault.Vault
	Requests  requests.Service
	Servers   *mcp.Admin
	Publisher core.Publisher
	Clock     clock.Clock
	// ApplyRules gives the checks what the check rules say now.
	ApplyRules func(context.Context) error
}

// Summary is one line of the list. Everybody who's signed in may see it.
type Summary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	By        string    `json:"by"`
	Home      string    `json:"home"`
	Enabled   bool      `json:"enabled"`
	Managed   bool      `json:"managed"`
	Problem   string    `json:"problem" doc:"Why its file can't be used any more"`
	Items     int       `json:"items" doc:"How many things came from it"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Line is something to agree to. New ones weren't there the last time somebody agreed.
type Line struct {
	content.Line
	New bool `json:"new"`
}

// Field is something to enter, with what was entered the last time.
type Field struct {
	file.Field
	Value  string `json:"value" doc:"What's entered now. For a secret, the name of the stored one"`
	Choose bool   `json:"choose" doc:"For a secret: the stored one can be used again"`
}

// Where an item of a file stands in this installation.
const (
	StateNew     = "new"     // it isn't here, and this file is the first with it
	StateOffered = "offered" // it isn't here, and wasn't wanted before
	StateSame    = "same"
	StateNewer   = "newer" // the file has another version of it than the one that was copied
)

// Item is an item of a file, and what became of it here.
type Item struct {
	content.Item
	State   string `json:"state" enum:"new,offered,same,newer"`
	ItemID  string `json:"itemId" doc:"The ID of the copy, or its name if it's a request"`
	Changed bool   `json:"changed" doc:"Somebody changed the copy"`
	Draft   bool   `json:"draft" doc:"A runbook that nobody has taken over"`
	Problem string `json:"problem" doc:"Why it can't be added"`
	// Before is what an earlier file said.
	Before string `json:"before" doc:"The preview of the one that was copied, if it's another version"`
	// For check rules.
	Checks []string `json:"checks" doc:"Checks that a rule would be for now"`
	Others int      `json:"others" doc:"Checks that it fits as well, but that follow an earlier rule or their own settings"`
}

// Left is a copy whose item isn't in the file any more.
type Left struct {
	content.Key
	ItemID  string `json:"itemId"`
	Changed bool   `json:"changed"`
}

// Looked is what somebody sees before they agree to a file.
type Looked struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Version   string  `json:"version"`
	By        string  `json:"by"`
	Home      string  `json:"home"`
	Origin    string  `json:"origin"`
	SHA256    string  `json:"sha256"`
	Agreement string  `json:"agreement" doc:"Stands for the lines. Send it back with the file to agree to them"`
	Lines     []Line  `json:"lines"`
	Fields    []Field `json:"fields"`
	Items     []Item  `json:"items"`
	Left      []Left  `json:"left" doc:"What came from an earlier file, and isn't in this one"`
	// Installed is the version that's here now.
	Installed       string `json:"installed" doc:"The version that's installed, or empty"`
	InstalledSHA256 string `json:"installedSha256" doc:"The file that's installed. An update has to name it"`
	Managed         bool   `json:"managed"`
}

// Detail is the page of an installed plugin.
type Detail struct {
	Looked
	Enabled   bool         `json:"enabled"`
	Problem   string       `json:"problem"`
	AgreedBy  domain.Actor `json:"agreedBy"`
	AgreedAt  *time.Time   `json:"agreedAt,omitempty"`
	Before    string       `json:"before" doc:"The version that it can go back to"`
	UpdatedAt time.Time    `json:"updatedAt"`
}

// grant is what somebody agreed to, sealed. Whoever can write to the database but doesn't have the
// key can't make one for another file.
type grant struct {
	SHA256  string            `json:"sha256"`
	Lines   []content.Line    `json:"lines"`
	By      domain.Actor      `json:"by"`
	At      time.Time         `json:"at"`
	Values  map[string]string `json:"values,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"`
}

func sealContext(id string) string { return "plugin/" + id }

const tampered = "This isn't the file that was installed. Install it again."

// opened is an installed plugin whose file was compared with what was agreed to.
type opened struct {
	domain.Plugin
	file    *file.File
	grant   grant
	problem string
}

func (s *Service) open(p domain.Plugin) opened {
	o := opened{Plugin: p}
	o.file, o.grant, o.problem = s.check(p.ID, p.File, p.GrantEnc)
	if o.problem == "" && (p.SHA256 != o.grant.SHA256 || p.Version != o.file.Version) {
		o.file, o.problem = nil, tampered
	}
	return o
}

func (s *Service) check(id, raw, sealed string) (*file.File, grant, string) {
	var g grant
	if err := s.Box.OpenJSON(sealContext(id), sealed, &g); err != nil || g.SHA256 != file.Digest([]byte(raw)) {
		return nil, grant{}, tampered
	}
	f, err := content.Read([]byte(raw))
	if err != nil {
		return nil, g, "This Firstline can't read its file any more. " + firstLine(err)
	}
	if f.ID != id {
		return nil, grant{}, tampered
	}
	return f, g, ""
}

func firstLine(err error) string {
	if p, ok := errors.AsType[file.Problems](err); ok && len(p) > 0 {
		return p[0]
	}
	return err.Error()
}

func (s *Service) List(ctx context.Context) ([]Summary, error) {
	plugins, err := s.Store.Plugins(ctx)
	if err != nil {
		return nil, err
	}
	have, err := s.installed(ctx)
	if err != nil {
		return nil, err
	}
	items, err := s.Store.PluginItems(ctx, "")
	if err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, p := range plugins {
		o := s.open(p)
		v := Summary{ID: p.ID, Name: p.ID, Version: p.Version, Enabled: p.Enabled, Managed: p.Managed, Problem: o.problem, UpdatedAt: p.UpdatedAt}
		if o.file != nil {
			v.Name, v.By, v.Home = o.file.Name, o.file.By, o.file.Home
		}
		for _, it := range items {
			if _, here := have.sum(it.Kind, it.ItemID); here && it.PluginID == p.ID && it.Kind != secretItem {
				v.Items++
			}
		}
		out = append(out, v)
	}
	return out, nil
}

// Look says what a file would bring. It changes nothing.
func (s *Service) Look(ctx context.Context, raw []byte, origin string) (*Looked, error) {
	f, err := read(raw)
	if err != nil {
		return nil, err
	}
	var before *opened
	p, err := s.Store.Plugin(ctx, f.ID)
	if err == nil {
		o := s.open(p)
		before = &o
	} else if !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	v, err := s.look(ctx, f, raw, before)
	if v != nil {
		v.Origin = origin
	}
	return v, err
}

func read(raw []byte) (*file.File, error) {
	f, err := content.Read(raw)
	if err != nil {
		return nil, domain.Invalid("file", "%s", err)
	}
	return f, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Detail, error) {
	p, err := s.Store.Plugin(ctx, id)
	if err != nil {
		return nil, err
	}
	o := s.open(p)
	d := &Detail{Enabled: p.Enabled, Problem: o.problem, AgreedBy: o.grant.By, UpdatedAt: p.UpdatedAt}
	if !o.grant.At.IsZero() {
		d.AgreedAt = &o.grant.At
	}
	if before, _, problem := s.check(id, p.BeforeFile, p.BeforeGrantEnc); p.BeforeFile != "" && problem == "" && !p.Managed {
		d.Before = before.Version
	}
	d.Looked = Looked{ID: p.ID, Name: p.ID, Lines: []Line{}, Fields: []Field{}, Items: []Item{}, Left: []Left{}, Version: p.Version, Installed: p.Version, InstalledSHA256: p.SHA256, SHA256: p.SHA256, Managed: p.Managed}
	if o.file != nil {
		v, err := s.look(ctx, o.file, []byte(p.File), &o)
		if err != nil {
			return nil, err
		}
		d.Looked = *v
	}
	d.Origin = p.Origin
	return d, nil
}

// Source is the file as it was installed.
func (s *Service) Source(ctx context.Context, id string) (string, error) {
	p, err := s.Store.Plugin(ctx, id)
	if err != nil {
		return "", err
	}
	if s.open(p).problem == tampered {
		return "", domain.Conflict(tampered)
	}
	return p.File, nil
}

func (s *Service) look(ctx context.Context, f *file.File, raw []byte, before *opened) (*Looked, error) {
	lines := content.Lines(f)
	v := &Looked{
		ID: f.ID, Name: f.Name, Version: f.Version, By: f.By, Home: f.Home, SHA256: file.Digest(raw), Agreement: content.Digest(lines),
		Lines: []Line{}, Fields: []Field{}, Items: []Item{}, Left: []Left{},
	}
	var agreed []content.Line
	var g grant
	if before != nil {
		v.Installed, v.InstalledSHA256, v.Managed = before.Version, before.SHA256, before.Managed
		agreed, g = before.grant.Lines, before.grant
	}
	for _, l := range lines {
		v.Lines = append(v.Lines, Line{l, before != nil && !slices.Contains(agreed, l)})
	}
	have, err := s.installed(ctx)
	if err != nil {
		return nil, err
	}
	for _, field := range f.Content.Fields {
		in := Field{Field: field, Value: g.Values[field.Name]}
		if field.Type == file.FieldSecret {
			if _, here := have.secret(g.Secrets[field.Name]); here {
				in.Value, in.Choose = g.Secrets[field.Name], true
			}
		}
		v.Fields = append(v.Fields, in)
	}
	copied := map[content.Key]domain.PluginItem{}
	old := map[content.Key]content.Item{}
	if before != nil {
		rows, err := s.Store.PluginItems(ctx, f.ID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			copied[content.Key{Kind: row.Kind, Name: row.Name}] = row
		}
		if before.file != nil {
			for _, it := range content.Items(before.file) {
				old[it.Key] = it
			}
		}
	}
	checks, err := s.Store.Checks(ctx, store.CheckFilter{})
	if err != nil {
		return nil, err
	}
	for _, it := range content.Items(f) {
		view := Item{Item: it, State: StateNew, Checks: []string{}}
		if _, known := old[it.Key]; known {
			view.State = StateOffered
		}
		row, wasCopied := copied[it.Key]
		delete(copied, it.Key)
		sum, here := have.sum(it.Kind, row.ItemID)
		if wasCopied && here {
			view.ItemID, view.Changed, view.State = row.ItemID, sum != row.SHA256, StateSame
			if row.SourceSHA256 != it.Sum {
				view.State, view.Before = StateNewer, old[it.Key].Preview
			}
			if it.Kind == content.Runbook {
				view.Draft = have.runbooks[row.ItemID].Draft
			}
			if have.managed(it.Kind, row.ItemID) {
				view.Problem = "The config files have it, so change it there."
			}
		} else {
			view.Problem = have.taken(it.Key)
		}
		if it.Kind == content.CheckRule && view.ItemID == "" {
			view.Checks, view.Others = have.matches(ruleOf(f, it.Name), checks)
		}
		v.Items = append(v.Items, view)
	}
	for key, row := range copied {
		if sum, here := have.sum(key.Kind, row.ItemID); here && key.Kind != secretItem {
			v.Left = append(v.Left, Left{Key: key, ItemID: row.ItemID, Changed: sum != row.SHA256})
		}
	}
	slices.SortFunc(v.Left, func(a, b Left) int { return content.Compare(a.Key, b.Key) })
	return v, nil
}

func ruleOf(f *file.File, name string) domain.CheckRule {
	for _, r := range f.Content.CheckRules {
		if r.Name == name {
			return content.ToRule(r)
		}
	}
	return domain.CheckRule{}
}

// most is how many checks are named for a rule.
const most = 20

func (h *installed) matches(rule domain.CheckRule, checks []domain.Check) ([]string, int) {
	names, others := []string{}, 0
	for _, c := range checks {
		switch {
		case !rule.Matches(c):
		case c.Configured || c.Managed || slices.ContainsFunc(h.rules, func(r domain.CheckRule) bool { return r.Matches(c) }):
			others++
		default:
			names = append(names, c.Name)
		}
	}
	slices.Sort(names)
	if len(names) > most {
		names = append(names[:most:most], fmt.Sprintf("and %d more", len(names)-most))
	}
	return names, others
}

// installed is everything that an item could have become here.
type installed struct {
	requests requests.Settings
	runbooks map[string]domain.Runbook
	rules    []domain.CheckRule
	servers  map[string]domain.MCPServer
}

// secretItem is the row of a secret that was entered for a plugin. It isn't an item of the file.
const secretItem = "secret"

func (s *Service) installed(ctx context.Context) (*installed, error) {
	h := &installed{runbooks: map[string]domain.Runbook{}, servers: map[string]domain.MCPServer{}}
	var err error
	if h.requests, err = s.Requests.Load(ctx); err != nil {
		return nil, err
	}
	books, err := s.Store.Runbooks(ctx)
	if err != nil {
		return nil, err
	}
	for _, r := range books {
		h.runbooks[r.ID] = r
	}
	if h.rules, err = s.Store.CheckRules(ctx); err != nil {
		return nil, err
	}
	servers, err := s.Store.MCPServers(ctx)
	for _, m := range servers {
		h.servers[m.ID] = m
	}
	return h, err
}

func (h *installed) request(name string) (requests.Request, bool) {
	i := slices.IndexFunc(h.requests.Requests, func(r requests.Request) bool { return r.Name == name })
	if i < 0 {
		return requests.Request{}, false
	}
	return h.requests.Requests[i], true
}

func (h *installed) secret(name string) (requests.RequestSecret, bool) {
	i := slices.IndexFunc(h.requests.Secrets, func(r requests.RequestSecret) bool { return r.Name == name })
	if i < 0 || name == "" {
		return requests.RequestSecret{}, false
	}
	return h.requests.Secrets[i], true
}

func (h *installed) rule(id string) (domain.CheckRule, bool) {
	i := slices.IndexFunc(h.rules, func(r domain.CheckRule) bool { return r.ID == id })
	if i < 0 {
		return domain.CheckRule{}, false
	}
	return h.rules[i], true
}

// sum is the digest of a copy as it is now, and whether it's still here.
func (h *installed) sum(kind, id string) (string, bool) {
	var item any
	var here bool
	switch kind {
	case content.Request:
		item, here = h.request(id)
	case content.Runbook:
		item, here = found(h.runbooks, id)
	case content.CheckRule:
		item, here = h.rule(id)
	case content.ToolServer:
		item, here = found(h.servers, id)
	case secretItem:
		_, here = h.secret(id)
		return "", here
	}
	if !here {
		return "", false
	}
	return content.Sum(item), true
}

func found[T any](m map[string]T, id string) (any, bool) {
	v, ok := m[id]
	return v, ok
}

func (h *installed) managed(kind, id string) bool {
	switch kind {
	case content.Request:
		return h.requests.Managed["request/"+id]
	case content.Runbook:
		return h.runbooks[id].Managed
	case content.CheckRule:
		r, _ := h.rule(id)
		return r.Managed
	case content.ToolServer:
		return h.servers[id].Managed
	}
	return false
}

// taken says why an item that isn't here can't be added.
func (h *installed) taken(key content.Key) string {
	const rename = " Rename it first, or leave this one out."
	switch key.Kind {
	case content.Request:
		if _, there := h.request(key.Name); there {
			return "You already have a request called " + key.Name + "." + rename
		}
	case content.Runbook:
		for _, r := range h.runbooks {
			if r.Slug == key.Name {
				return "You already have a runbook called " + key.Name + "." + rename
			}
		}
	case content.ToolServer:
		for _, m := range h.servers {
			if m.Slug == key.Name {
				return "You already have a tool server called " + key.Name + "." + rename
			}
		}
	}
	return ""
}

// previous is a copy as it was before an update, so that going back can restore it.
type previous struct {
	Added   bool              `json:"added,omitempty"` // the update brought it
	SHA256  string            `json:"sha256,omitempty"`
	Source  string            `json:"source,omitempty"`
	Request *requests.Request `json:"request,omitempty"`
	Runbook *domain.Runbook   `json:"runbook,omitempty"`
	Rule    *domain.CheckRule `json:"rule,omitempty"`
	Server  *domain.MCPServer `json:"server,omitempty"`
}

func (h *installed) remember(row domain.PluginItem, replaced bool) string {
	v := previous{SHA256: row.SHA256, Source: row.SourceSHA256}
	if replaced {
		switch row.Kind {
		case content.Request:
			r, _ := h.request(row.ItemID)
			v.Request = &r
		case content.Runbook:
			r := h.runbooks[row.ItemID]
			v.Runbook = &r
		case content.CheckRule:
			r, _ := h.rule(row.ItemID)
			v.Rule = &r
		case content.ToolServer:
			m := h.servers[row.ItemID]
			v.Server = &m
		}
	}
	raw, _ := json.Marshal(v) // nothing in it that JSON can't hold
	return string(raw)
}

// audit records a change of a plugin and tells the consoles.
func (s *Service) audit(ctx context.Context, by domain.Actor, action string, p domain.Plugin, items []content.Key) error {
	names := []string{}
	for _, key := range items {
		names = append(names, key.Kind+" "+key.Name)
	}
	about := map[string]any{"version": p.Version, "sha256": p.SHA256}
	if len(names) > 0 {
		about["items"] = names
	}
	if err := s.Store.AppendAudit(ctx, by, "plugin."+action, "plugin", p.ID, cmp.Or(p.ID, "plugin"), about); err != nil {
		return err
	}
	return s.Publisher.Publish(ctx, core.EventSettingsChanged, "", p.ID, map[string]string{"kind": "plugin"})
}
