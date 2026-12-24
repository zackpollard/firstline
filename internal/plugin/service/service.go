// Package service installs, updates and removes plugins, and copies what somebody picks from them.
package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/vault"
)

// Servers saves tool servers the way the console does.
type Servers interface {
	Put(ctx context.Context, by domain.Actor, s domain.MCPServer, headers *map[string]string) (*domain.MCPServer, error)
	Delete(ctx context.Context, by domain.Actor, serverID string) error
}

type Service struct {
	Store     *store.Store
	Box       *secretbox.Box
	Vault     *vault.Vault
	Requests  requests.Service
	Servers   Servers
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
	Requests  []string  `json:"requests" doc:"The named requests among them"`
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
	// Before is what an earlier file said. Its title is there too, because the responder reads the one of a request.
	Before string `json:"before" doc:"The title and the preview of the one in the installed file, if the copy was made from that and this is another version"`
	Now    string `json:"now" doc:"What the copy says, if somebody changed it"`
	Added  bool   `json:"added" doc:"The last update brought it, so going back deletes it"`
	// For check rules.
	Checks []string `json:"checks" doc:"Checks that a rule would be for now"`
	Others int      `json:"others" doc:"Checks that it fits as well, but that follow an earlier rule or their own settings"`
}

// Made is what a file says about where it's from. Nobody checks that, so it can only show a difference.
type Made struct {
	Name   string `json:"name"`
	By     string `json:"by"`
	Home   string `json:"home"`
	Origin string `json:"origin"`
}

// Left is a copy whose item isn't in the file any more.
type Left struct {
	content.Key
	Title   string `json:"title" doc:"What the copy is called here"`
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
	// Anybody can write the ID of another plugin into a file.
	Replaces *Made    `json:"replaces,omitempty" doc:"What the installed one says about itself, if this file would take its place"`
	Doubts   []string `json:"doubts" doc:"Why this file may not be the installed one's next version"`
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
	// BeforeSHA256 is the file of that version.
	BeforeSHA256 string `json:"beforeSha256" doc:"The file that it can go back to. Going back has to name it"`
}

// grant is what somebody agreed to, sealed. Whoever can write to the database but doesn't have the
// key can't make one for another file.
type grant struct {
	SHA256  string            `json:"sha256"`
	Name    string            `json:"name"` // this and the next three are for lists, which don't read the file
	Version string            `json:"version"`
	By      string            `json:"by"`
	Home    string            `json:"home"`
	Origin  string            `json:"origin"` // the plugin's own, once it's in place again
	Lines   []content.Line    `json:"lines"`
	Who     domain.Actor      `json:"who"`
	At      time.Time         `json:"at"`
	Values  map[string]string `json:"values,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"`
}

// grantFor is for a file that's agreed to now.
func (s *Service) grantFor(f *file.File, sha256 string, lines []content.Line, by domain.Actor) grant {
	return grant{SHA256: sha256, Name: f.Name, Version: f.Version, By: f.By, Home: f.Home, Lines: lines, Who: by, At: s.Clock.Now()}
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

func (o *opened) canGoBack() bool { return o.BeforeFile != "" && !o.Managed }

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

// List doesn't read the files. One that was changed is noticed when somebody opens its plugin.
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
		v := Summary{ID: p.ID, Name: p.ID, Enabled: p.Enabled, Managed: p.Managed, UpdatedAt: p.UpdatedAt, Requests: []string{}}
		var g grant
		if err := s.Box.OpenJSON(sealContext(p.ID), p.GrantEnc, &g); err != nil || g.SHA256 != p.SHA256 {
			v.Problem = tampered
		} else {
			v.Name, v.Version, v.By, v.Home = g.Name, g.Version, g.By, g.Home
		}
		for _, it := range items {
			if _, here := have.sum(it.Kind, it.ItemID); here && it.PluginID == p.ID && it.Kind != secretItem {
				v.Items++
				if it.Kind == content.Request {
					v.Requests = append(v.Requests, it.ItemID)
				}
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
	d := &Detail{Enabled: p.Enabled, Problem: o.problem, AgreedBy: o.grant.Who, UpdatedAt: p.UpdatedAt}
	if !o.grant.At.IsZero() {
		d.AgreedAt = &o.grant.At
	}
	if before, _, problem := s.check(id, p.BeforeFile, p.BeforeGrantEnc); p.BeforeFile != "" && problem == "" && !p.Managed {
		d.Before, d.BeforeSHA256 = before.Version, file.Digest([]byte(p.BeforeFile))
	}
	d.Looked = Looked{ID: p.ID, Name: p.ID, Lines: []Line{}, Fields: []Field{}, Items: []Item{}, Left: []Left{}, Doubts: []string{}, Version: p.Version, Installed: p.Version, InstalledSHA256: p.SHA256, SHA256: p.SHA256, Managed: p.Managed}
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
		Lines: []Line{}, Fields: []Field{}, Items: []Item{}, Left: []Left{}, Doubts: []string{},
	}
	var agreed []content.Line
	var g grant
	if before != nil {
		v.Installed, v.InstalledSHA256, v.Managed = before.Version, before.SHA256, before.Managed
		agreed, g = before.grant.Lines, before.grant
		if v.SHA256 != before.SHA256 {
			if g.Name != "" {
				v.Replaces = &Made{g.Name, g.By, g.Home, before.Origin}
			}
			v.Doubts = doubts(f, before)
		}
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
		rule, others := domain.CheckRule{}, have.rules
		if it.Kind == content.CheckRule {
			rule = ruleOf(f, it.Name)
		}
		if _, known := old[it.Key]; known {
			view.State = StateOffered
		}
		row, wasCopied := copied[it.Key]
		delete(copied, it.Key)
		sum, here := have.sum(it.Kind, row.ItemID)
		if wasCopied && here {
			view.ItemID, view.Changed, view.State = row.ItemID, sum != row.SHA256, StateSame
			view.Added = before.canGoBack() && row.Previous == added
			if view.Changed {
				is, _ := have.copy(it.Kind, row.ItemID)
				view.Now = content.Now(is)
			}
			if row.SourceSHA256 != it.Sum {
				view.State = StateNewer
				// Config files can bring a file without anybody deciding about its items. Then the copy is from
				// a file that isn't here any more.
				if was := old[it.Key]; was.Sum == row.SourceSHA256 {
					view.Before = strings.TrimSpace(was.Title + "\n" + was.Preview)
				}
			}
			if it.Kind == content.Runbook {
				view.Draft = have.runbooks[row.ItemID].Draft
			}
			if it.Kind == content.CheckRule {
				old, at := have.rule(row.ItemID)
				rule.SourceID, others = old.SourceID, have.rules[:at]
			}
			if have.managed(it.Kind, row.ItemID) {
				view.Problem = "The config files have it, so change it there."
			}
		} else {
			view.Problem = have.taken(it.Key)
		}
		if it.Kind == content.CheckRule && (view.State != StateSame || view.Changed) {
			view.Checks, view.Others = matches(rule, others, checks)
		}
		v.Items = append(v.Items, view)
	}
	for key, row := range copied {
		if sum, here := have.sum(key.Kind, row.ItemID); here && key.Kind != secretItem {
			v.Left = append(v.Left, Left{Key: key, Title: have.title(key.Kind, row.ItemID), ItemID: row.ItemID, Changed: sum != row.SHA256})
		}
	}
	slices.SortFunc(v.Left, func(a, b Left) int { return content.Compare(a.Key, b.Key) })
	return v, nil
}

// doubts compares a file with the installed one that it says it's the next version of.
func doubts(f *file.File, before *opened) []string {
	out := []string{}
	if was := before.grant; was.Name != "" && (was.Name != f.Name || was.By != f.By || was.Home != f.Home) {
		out = append(out, fmt.Sprintf("You have %s, and this file calls itself %s. Anybody can write a file with the ID %s, so make sure that it's from the same people.", called(was.Name, was.By, was.Home), called(f.Name, f.By, f.Home), f.ID))
	}
	switch {
	case file.Before(f.Version, before.Version):
		out = append(out, fmt.Sprintf("This is an older version. You have %s, and this is %s.", before.Version, f.Version))
	case f.Version == before.Version:
		out = append(out, fmt.Sprintf("You have %s already, and this is another file with the same version.", f.Version))
	}
	return out
}

func called(name, by, home string) string {
	if by != "" {
		name += " by " + by
	}
	if home != "" {
		name += " (" + home + ")"
	}
	return name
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

// matches says which checks would follow a rule, and how many would if the earlier rules didn't decide.
func matches(rule domain.CheckRule, earlier []domain.CheckRule, checks []domain.Check) ([]string, int) {
	names, others := []string{}, 0
	for _, c := range checks {
		switch {
		case !rule.Matches(c):
		case c.Configured || c.Managed || slices.ContainsFunc(earlier, func(r domain.CheckRule) bool { return r.Matches(c) }):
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

// rule also says where in the list it is, or -1.
func (h *installed) rule(id string) (domain.CheckRule, int) {
	i := slices.IndexFunc(h.rules, func(r domain.CheckRule) bool { return r.ID == id })
	if i < 0 {
		return domain.CheckRule{}, i
	}
	return h.rules[i], i
}

// copy is what an item became here, and whether it's still there.
func (h *installed) copy(kind, id string) (any, bool) {
	switch kind {
	case content.Request:
		return h.request(id)
	case content.Runbook:
		return found(h.runbooks, id)
	case content.CheckRule:
		r, at := h.rule(id)
		return r, at >= 0
	case content.ToolServer:
		return found(h.servers, id)
	case secretItem:
		return h.secret(id)
	}
	return nil, false
}

// sum is the digest of a copy as it is now, and whether it's still here.
func (h *installed) sum(kind, id string) (string, bool) {
	is, here := h.copy(kind, id)
	if !here || kind == secretItem {
		return "", here
	}
	return content.Sum(is), true
}

func found[T any](m map[string]T, id string) (any, bool) {
	v, ok := m[id]
	return v, ok
}

func (h *installed) title(kind, id string) string {
	switch kind {
	case content.Runbook:
		return h.runbooks[id].Title
	case content.CheckRule:
		r, _ := h.rule(id)
		return content.Matching(r.MatchName, r.MatchLabels)
	case content.ToolServer:
		return h.servers[id].Name
	}
	return id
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

// added is what's remembered of a copy that an update brought.
const added = `{"added":true}`

// previous is a copy as it was before an update, so that going back can restore it.
type previous struct {
	Added   bool              `json:"added,omitempty"`
	SHA256  string            `json:"sha256,omitempty"`
	Source  string            `json:"source,omitempty"`
	Request *requests.Request `json:"request,omitempty"`
	Runbook *domain.Runbook   `json:"runbook,omitempty"`
	Rule    *domain.CheckRule `json:"rule,omitempty"`
	Server  *domain.MCPServer `json:"server,omitempty"`
}

// replaced reports whether the copy itself was replaced, and not only the file that it came from.
func (v previous) replaced() bool {
	return v.Request != nil || v.Runbook != nil || v.Rule != nil || v.Server != nil
}

func (v previous) String() string {
	raw, _ := json.Marshal(v) // nothing in it that JSON can't hold
	return string(raw)
}

// remember adds the copy as it is to what's remembered of it, when it's replaced for the first time
// since the update. One that the update brought, or that was added later, has nothing to go back to.
func (h *installed) remember(row domain.PluginItem) (string, error) {
	if row.Previous == "" || row.Previous == added {
		return row.Previous, nil
	}
	v, err := decode(row.Previous)
	if err != nil || v.replaced() {
		return row.Previous, err
	}
	is, _ := h.copy(row.Kind, row.ItemID)
	switch is := is.(type) {
	case requests.Request:
		v.Request = &is
	case domain.Runbook:
		v.Runbook = &is
	case domain.CheckRule:
		v.Rule = &is
	case domain.MCPServer:
		v.Server = &is
	}
	return v.String(), nil
}

// audit records a change of a plugin and tells the consoles.
func (s *Service) audit(ctx context.Context, by domain.Actor, action string, p domain.Plugin, items []content.Key) error {
	names := []string{}
	for _, key := range items {
		names = append(names, key.Kind+" "+key.Name)
	}
	about := map[string]any{"version": p.Version, "sha256": p.SHA256}
	if len(names) > 0 {
		about["items"] = strings.Join(names, ", ")
	}
	if err := s.Store.AppendAudit(ctx, by, "plugin."+action, "plugin", p.ID, cmp.Or(p.ID, "plugin"), about); err != nil {
		return err
	}
	return s.Publisher.Publish(ctx, core.EventSettingsChanged, "", p.ID, map[string]string{"kind": "plugin"})
}
