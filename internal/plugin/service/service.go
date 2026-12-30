// Package service installs, updates and removes plugins, and copies what somebody picks from them.
package service

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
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
	// Code runs what the plugins bring. Without it, none with code can be installed.
	Code *Code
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
	Uses      int       `json:"uses" doc:"How many things here use what its code adds"`
	UpdatedAt time.Time `json:"updatedAt"`
	// CrashedAt is of the installed version.
	CrashedAt *time.Time `json:"crashedAt,omitempty" doc:"When its code last stopped with a mistake"`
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
	State      string `json:"state" enum:"new,offered,same,newer"`
	ItemID     string `json:"itemId" doc:"The ID of the copy, or its name if it's a request"`
	Changed    bool   `json:"changed" doc:"Somebody changed the copy"`
	Running    bool   `json:"running,omitempty" doc:"The monitor is on. Send this back to replace it"`
	RequestSum string `json:"requestSum,omitempty" doc:"The digest of the request the monitor would send. Send this back to replace the monitor"`
	Draft      bool   `json:"draft" doc:"A runbook that nobody has taken over"`
	Problem    string `json:"problem" doc:"Why it can't be added"`
	// Before is what an earlier file said. Its title is there too, because the responder reads the one of a request.
	Before string `json:"before" doc:"The title and the preview of the one in the installed file, if the copy was made from that and this is another version"`
	Now    string `json:"now" doc:"What the copy says, if somebody changed it"`
	Added  bool   `json:"added" doc:"The last update brought it, so going back deletes it"`
	// For a request.
	Monitors []string `json:"monitors" doc:"The app reports that send it by themselves, without asking. Send them back with a pick that adds or replaces it"`
	Replaced bool     `json:"replaced" doc:"The last update replaced it, so going back brings the earlier one"`
	Back     []string `json:"back,omitempty" doc:"The app reports that send the earlier one after going back"`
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
	Title    string   `json:"title" doc:"What the copy is called here"`
	ItemID   string   `json:"itemId"`
	Changed  bool     `json:"changed"`
	Monitors []string `json:"monitors" doc:"The app reports that send this request"`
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
	// What follows is about its code.
	Provides  []Provided `json:"provides" doc:"What its code adds"`
	Uses      []Use      `json:"uses" doc:"What's set up here with a kind of this plugin's, also from before it was removed"`
	Earlier   *Earlier   `json:"earlier,omitempty" doc:"The one with the same ID that was removed last, if something here still uses it"`
	CannotRun string     `json:"cannotRun" doc:"Why its code doesn't run on this computer"`
	// Installed is the version that's here now.
	Installed        string `json:"installed" doc:"The version that's installed, or empty"`
	InstalledProblem string `json:"installedProblem" doc:"Why the installed file can't be used any more. Installing the same one again helps"`
	InstalledSHA256  string `json:"installedSha256" doc:"The file that's installed. An update has to name it"`
	Managed          bool   `json:"managed"`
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
	// Lineage is in the seal of each login that was entered for the plugin.
	Lineage string `json:"lineage,omitempty"`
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
	crashes, err := s.Store.PluginCrashes(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.Sync(ctx); err != nil {
		return nil, err
	}
	out := []Summary{}
	for _, p := range plugins {
		v := Summary{ID: p.ID, Name: p.ID, Enabled: p.Enabled, Managed: p.Managed, UpdatedAt: p.UpdatedAt, Requests: []string{}, Problem: s.Code.problem(p.ID)}
		var g grant
		if err := s.Box.OpenJSON(sealContext(p.ID), p.GrantEnc, &g); err != nil || g.SHA256 != p.SHA256 {
			v.Problem = tampered
		} else {
			v.Name, v.Version, v.By, v.Home = g.Name, g.Version, g.By, g.Home
		}
		v.Uses = len(s.uses(have, p.ID, g.Lineage))
		if at, crashed := crashes[p.ID]; crashed {
			v.CrashedAt = &at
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
	cannot := ""
	if before == nil || before.SHA256 != file.Digest(raw) {
		if err := s.fits(ctx, f); errors.Is(err, run.ErrUnlocked) {
			cannot = cannotRun
		} else if err != nil {
			return nil, err
		}
		if before != nil {
			have, err := s.installed(ctx)
			if err != nil {
				return nil, err
			}
			if err := s.suits(have, f, before.grant.Lineage); err != nil {
				return nil, err
			}
		}
	}
	v, err := s.look(ctx, f, raw, before)
	if v != nil {
		v.Origin, v.CannotRun = origin, cannot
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
	if err := s.Sync(ctx); err != nil {
		return nil, err
	}
	o := s.open(p)
	d := &Detail{Enabled: p.Enabled, Problem: cmp.Or(o.problem, s.Code.problem(id)), AgreedBy: o.grant.Who, UpdatedAt: p.UpdatedAt}
	if !o.grant.At.IsZero() {
		d.AgreedAt = &o.grant.At
	}
	if before, _, problem := s.check(id, p.BeforeFile, p.BeforeGrantEnc); p.BeforeFile != "" && problem == "" && !p.Managed {
		d.Before, d.BeforeSHA256 = before.Version, file.Digest([]byte(p.BeforeFile))
	}
	d.Looked = Looked{ID: p.ID, Name: p.ID, Lines: []Line{}, Fields: []Field{}, Items: []Item{}, Left: []Left{}, Doubts: []string{}, Provides: []Provided{}, Uses: []Use{}, Version: p.Version, Installed: p.Version, InstalledSHA256: p.SHA256, SHA256: p.SHA256, Managed: p.Managed}
	if o.file != nil {
		v, err := s.look(ctx, o.file, []byte(p.File), &o)
		if err != nil {
			return nil, err
		}
		d.Looked = *v
	} else {
		rows, err := s.Store.PluginItems(ctx, id)
		if err != nil {
			return nil, err
		}
		have, err := s.installed(ctx)
		if err != nil {
			return nil, err
		}
		d.Left = have.left(rows)
		d.Uses = s.uses(have, id, o.grant.Lineage)
	}
	d.Origin = p.Origin
	return d, nil
}

// left lists the copies that aren't in the file, or all of them if it can't be read.
func (h *installed) left(rows []domain.PluginItem) []Left {
	out := []Left{}
	for _, row := range rows {
		if sum, here := h.sum(row.Kind, row.ItemID); here && row.Kind != secretItem {
			item := Left{Key: content.Key{Kind: row.Kind, Name: row.Name}, Title: h.title(row.Kind, row.ItemID),
				ItemID: row.ItemID, Changed: sum != row.SHA256, Monitors: []string{}}
			if row.Kind == content.Request {
				item.Monitors = h.unasked(row.ItemID)
			}
			out = append(out, item)
		}
	}
	slices.SortFunc(out, func(a, b Left) int { return content.Compare(a.Key, b.Key) })
	return out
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
		Lines: []Line{}, Fields: []Field{}, Items: []Item{}, Left: []Left{}, Doubts: []string{}, Provides: provided(f),
	}
	var agreed []content.Line
	var g grant
	if before != nil {
		v.Installed, v.InstalledSHA256, v.Managed = before.Version, before.SHA256, before.Managed
		agreed, g = before.grant.Lines, before.grant
		v.InstalledProblem = before.problem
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
	lineage, err := s.lineage(ctx, f, v.SHA256, before)
	if err != nil {
		return nil, err
	}
	v.Uses = s.uses(have, f.ID, lineage)
	for i, use := range v.Uses {
		v.Uses[i].Gone = !slices.ContainsFunc(v.Provides, func(p Provided) bool { return p.Kind == use.Kind })
	}
	if before == nil && len(v.Uses) > 0 {
		removed, err := s.Store.RemovedPlugins(ctx, f.ID)
		if err != nil {
			return nil, err
		}
		if len(removed) > 0 {
			// Only the very same file gets a number before it's installed.
			i := max(0, slices.IndexFunc(removed, func(p domain.RemovedPlugin) bool { return lineage != "" && p.SHA256 == v.SHA256 }))
			// Somebody may have changed what's set up since, for another file.
			v.Earlier = &Earlier{removed[i].Version, removed[i].RemovedAt, lineage != "" && s.suits(have, f, lineage) == nil}
		}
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
	policy, err := s.Store.PolicyRules(ctx)
	if err != nil {
		return nil, err
	}
	newer := have.newer(f, copied)
	back := have.afterBack(copied)
	fill := file.Filling{Values: g.Values}
	for _, it := range content.Items(f) {
		view := Item{Item: it, State: StateNew, Monitors: []string{}, Checks: []string{}}
		if _, known := old[it.Key]; known {
			view.State = StateOffered
		}
		row, wasCopied := copied[it.Key]
		delete(copied, it.Key)
		sum, here := have.sum(it.Kind, row.ItemID)
		if wasCopied && here {
			view.ItemID, view.Changed, view.State = row.ItemID, sum != row.SHA256, StateSame
			view.Added = before.canGoBack() && row.Previous == added && !have.setUp(it.Kind, row.ItemID) && back.sentBy(it.Kind, row.ItemID) == ""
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
			if it.Kind == content.Request {
				view.Monitors = have.unasked(row.ItemID)
			}
			if it.Kind == content.Request || it.Kind == content.Monitor {
				view.Replaced = before.canGoBack() && replacedBy(row.Previous)
				if view.Replaced && it.Kind == content.Request {
					view.Back = back.unasked(row.ItemID)
				}
			}
			if it.Kind == content.ToolServer && (view.State == StateNewer || view.Changed) {
				view.Notes = append(view.Notes, allowed(have.servers[row.ItemID].Slug, f, it.Name, policy)...)
			}
			if it.Kind == content.Request && (view.State == StateNewer || view.Changed) {
				for _, name := range view.Monitors {
					view.Notes = append(view.Notes, fmt.Sprintf("The monitor %s sends this by itself, without asking. If you replace it, the monitor sends the new one.", file.Quote(name)))
				}
				i := slices.IndexFunc(f.Content.Requests, func(r file.Request) bool { return r.Name == it.Name })
				next := content.ToRequest(f.Content.Requests[i])
				next.Name = row.ItemID
				if used, why := have.lost(row.ItemID, next); why != "" {
					view.Problem = "It can't be replaced: " + used + ", and " + why + "."
				}
			}
			if it.Kind == content.Runbook {
				view.Draft = have.runbooks[row.ItemID].Draft
			}
			if have.managed(it.Kind, row.ItemID) {
				view.Problem = "The config files have it, so change it there."
			}
		} else {
			view.Problem = have.taken(it.Key)
			if it.Kind == content.ToolServer {
				view.Notes = append(view.Notes, allowed(it.Name, f, it.Name, policy)...)
			}
			if it.Kind == content.Request && view.Problem == "" {
				view.Monitors = have.unasked(it.Name)
				for _, name := range view.Monitors {
					view.Notes = append(view.Notes, fmt.Sprintf("The monitor %s asks for a request with this name. If you add it, the monitor sends it by itself, without asking.", file.Quote(name)))
				}
			}
		}
		if it.Kind == content.Monitor {
			have.reviewMonitor(&view, f, fill, v.Items)
		}
		if it.Kind == content.CheckRule && (view.State != StateSame || view.Changed) {
			rule, at := ruleOf(f, it.Name), len(have.rules)
			if old, i := have.rule(row.ItemID); i >= 0 {
				rule.SourceID, at = old.SourceID, i
			}
			view.Checks, view.Others = matches(rule, have.rules[:at], newer, checks)
		}
		v.Items = append(v.Items, view)
	}
	v.Left = have.left(slices.Collect(maps.Values(copied)))
	return v, nil
}

// doubts compares a file with the installed one that it says it's the next version of.
func doubts(f *file.File, before *opened) []string {
	out := []string{}
	if was := before.grant; otherMaker(f, before) {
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

// otherMaker says whether a file calls itself something else than the installed one.
func otherMaker(f *file.File, before *opened) bool {
	was := before.grant
	return was.Name != "" && (was.Name != f.Name || was.By != f.By || was.Home != f.Home)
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

// allowed says which policy rules can let a server's tools run. A rule goes by a tool's name, so it
// can be from an earlier server that was called the same, or for tools of any server. Its tools count as
// dangerous, or as what the file suggests. A rule for tools that only read is left out: nearly everybody
// has one for all of them.
func allowed(slug string, f *file.File, name string, policy []domain.PolicyRule) []string {
	classes := []domain.ToolClass{domain.ClassDangerous}
	for _, s := range f.Content.ToolServers {
		if s.Slug == name && s.Class != "" && s.Class != domain.ClassRead {
			classes = append(classes, s.Class)
		}
	}
	var notes []string
	for _, r := range policy {
		may := r.Effect == domain.EffectAllow || r.AutonomousEffect != nil && *r.AutonomousEffect == domain.EffectAllow
		may = may && (len(r.Classes) == 0 || slices.ContainsFunc(r.Classes, func(c domain.ToolClass) bool { return slices.Contains(classes, c) }))
		if i := slices.IndexFunc(r.Tools, func(glob string) bool { return canName(glob, slug+"__") }); r.Enabled && may && i >= 0 {
			notes = append(notes, fmt.Sprintf("Your policy rule %s lets tools called %s run. That can be tools of this server too, so look at the rule first.", file.Quote(r.Name), file.Quote(r.Tools[i])))
		}
	}
	return notes
}

// canName reports whether a pattern can fit a name that starts like this.
func canName(glob, start string) bool {
	glob = strings.ToLower(glob)
	if i := strings.IndexAny(glob, `*?[\`); i >= 0 && strings.HasPrefix(start, glob[:i]) {
		return true
	}
	return strings.HasPrefix(glob, start)
}

// replacedBy reports whether an update replaced the copy that this is remembered of.
func replacedBy(before string) bool {
	v, err := decode(before)
	return err == nil && v.replaced()
}

// newer has a file's version of each check rule that's here, by where in the list that is.
func (h *installed) newer(f *file.File, copied map[content.Key]domain.PluginItem) map[int]domain.CheckRule {
	out := map[int]domain.CheckRule{}
	for _, r := range f.Content.CheckRules {
		if old, at := h.rule(copied[content.Key{Kind: content.CheckRule, Name: r.Name}].ItemID); at >= 0 && !old.Managed {
			rule := ruleOf(f, r.Name)
			rule.SourceID, rule.Paused = old.SourceID, old.Paused
			out[at] = rule
		}
	}
	return out
}

// most is how many checks are named for a rule.
const most = 20

// matches says which checks would follow a rule, and how many would if the earlier rules didn't decide.
// Nobody knows yet what somebody will pick. So an earlier rule only decides if it does whether or not
// it's replaced, and one of the same file that isn't here doesn't. That way the page can name a check too
// many, and never leaves one out.
func matches(rule domain.CheckRule, earlier []domain.CheckRule, newer map[int]domain.CheckRule, checks []domain.Check) ([]string, int) {
	decided := func(c domain.Check) bool {
		for i, r := range earlier {
			if next, other := newer[i]; r.Matches(c) && (!other || next.Matches(c)) {
				return true
			}
		}
		return false
	}
	names, others := []string{}, 0
	for _, c := range checks {
		switch {
		case !rule.Matches(c):
		case c.Configured || c.Managed || decided(c):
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
	values   []string // the secrets that have a value
	monitors []domain.Monitor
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
	if err != nil {
		return nil, err
	}
	for _, m := range servers {
		h.servers[m.ID] = m
	}
	if h.values, err = s.Vault.Names(ctx); err != nil {
		return nil, err
	}
	h.monitors, err = s.Store.Monitors(ctx)
	return h, err
}

// sentBy says which app report uses a copy, or nothing. Without its request it couldn't ask any more.
func (h *installed) sentBy(kind, id string) string {
	if kind != content.Request {
		return ""
	}
	i := slices.IndexFunc(h.monitors, func(m domain.Monitor) bool { return m.Kind == domain.MonitorApp && m.Config.Request == id })
	if i < 0 {
		return ""
	}
	return "the monitor " + h.monitors[i].Name + " uses it"
}

// lost says which app report uses a request and why it couldn't use the next one, or nothing.
func (h *installed) lost(name string, next requests.Request) (used, why string) {
	now, _ := h.request(name)
	if used = h.sentBy(content.Request, name); used == "" || requests.ForMonitor(now) != "" {
		return "", ""
	}
	return used, requests.ForMonitor(next)
}

// unasked has the app reports that send a request without asking anybody, also those that are off now.
// An update makes a request ask again before the responder sends it, but a monitor goes on with the new one.
func (h *installed) unasked(name string) []string {
	monitors := []string{}
	for _, m := range h.monitors {
		if m.Kind == domain.MonitorApp && m.Config.Request == name {
			monitors = append(monitors, m.Name)
		}
	}
	return monitors
}

func (h *installed) request(name string) (requests.Request, bool) {
	i := slices.IndexFunc(h.requests.Requests, func(r requests.Request) bool { return r.Name == name })
	if i < 0 {
		return requests.Request{}, false
	}
	return h.requests.Requests[i], true
}

// secret is one that a request can use. An entry without a value, or without a store that has it,
// would only fail at each call.
func (h *installed) secret(name string) (requests.RequestSecret, bool) {
	i := slices.IndexFunc(h.requests.Secrets, func(r requests.RequestSecret) bool { return r.Name == name })
	if i < 0 || name == "" || h.requests.Secrets[i].Store == "" && !slices.Contains(h.values, name) {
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
	case content.Monitor:
		m, at := h.monitor(id)
		return m, at >= 0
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
	case content.Monitor:
		m, _ := h.monitor(id)
		return m.Name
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
	case content.Monitor:
		m, _ := h.monitor(id)
		return m.Managed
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
	Monitor *domain.Monitor   `json:"monitor,omitempty"`
	Server  *domain.MCPServer `json:"server,omitempty"`
}

// replaced reports whether the copy itself was replaced, and not only the file that it came from.
func (v previous) replaced() bool {
	return v.Request != nil || v.Runbook != nil || v.Rule != nil || v.Server != nil || v.Monitor != nil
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
	case domain.Monitor:
		v.Monitor = &is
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
	return s.tell(ctx, p.ID)
}
