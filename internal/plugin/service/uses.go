package service

import (
	"context"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/fit"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Provided is something that a plugin's code adds to Firstline.
type Provided struct {
	Family      string `json:"family" doc:"What it is, such as secretStore"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Use is something that somebody set up here with what a plugin's code provides.
type Use struct {
	Family string `json:"family"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Gone   bool   `json:"gone" doc:"This file doesn't provide its kind"`
	Again  bool   `json:"again" doc:"Its login has to be entered again, because it was entered for another file"`
	login  bool   // one was entered
}

// Earlier is a plugin with the same ID that was removed.
type Earlier struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
	Same    bool      `json:"same" doc:"It's this very file, and everything that's set up with it can go on"`
}

func provided(f *file.File) []Provided {
	out := []Provided{}
	for _, v := range f.Provides {
		out = append(out, Provided{Family: v.Family, Kind: f.ID + "." + v.Kind, Name: v.Name, Description: v.Description})
	}
	return out
}

// uses lists what was set up with a plugin's kinds, whether it's installed or not. lineage is the one that it has or
// would get. A new family of providers adds its own here, and to suits.
func (s *Service) uses(have *installed, plugin, lineage string) []Use {
	out := []Use{}
	for _, st := range s.Requests.OfPlugin(have.requests, plugin, lineage) {
		out = append(out, Use{Family: file.SecretStore, Kind: st.Kind, Name: st.Name, Again: st.Foreign, login: st.Login})
	}
	return out
}

// suits says what couldn't go on if this file took the place of the one that lineage is from. What somebody set up
// keeps working through an update, so then the update has to wait.
func (s *Service) suits(have *installed, f *file.File, lineage string) error {
	return s.Requests.Suits(have.requests, f.ID, lineage, stores(f, lineage))
}

// stores are the secret stores of a file, for looking at their settings. Nothing can be asked of them.
func stores(f *file.File, lineage string) []secretstores.Definition {
	return fit.Described(f, lineage).SecretStores()
}

// lineage is the number that ties logins to a plugin, or "" if this file has to get a new one. It stays through
// updates. A file that calls itself something else could be anybody's, so it doesn't get the old one, even if an admin
// puts it in the place of the installed one. The very file that was removed takes up its own again.
func (s *Service) lineage(ctx context.Context, f *file.File, sha256 string, before *opened) (string, error) {
	if before != nil {
		if otherMaker(f, before) {
			return "", nil
		}
		return before.grant.Lineage, nil
	}
	_, lineage, err := s.earlier(ctx, f.ID, sha256)
	return lineage, err
}

// earlier is what was agreed to for this very file before it was removed, with its number, or nothing if it wasn't
// here.
func (s *Service) earlier(ctx context.Context, id, sha256 string) (domain.RemovedPlugin, string, error) {
	removed, err := s.Store.RemovedPlugins(ctx, id)
	for _, p := range removed {
		var g grant
		if p.SHA256 == sha256 && s.Box.OpenJSON(sealContext(id), p.GrantEnc, &g) == nil && g.SHA256 == sha256 {
			return p, g.Lineage, nil
		}
	}
	return domain.RemovedPlugin{}, "", err
}

func opensALogin(uses []Use) bool {
	return slices.ContainsFunc(uses, func(u Use) bool { return u.login && !u.Again })
}

// Drop removes a plugin that config files don't name any more, in a transaction.
func (s *Service) Drop(ctx context.Context, p domain.Plugin) error {
	have, err := s.installed(ctx)
	if err != nil {
		return err
	}
	if err := s.drop(ctx, p, have); err != nil {
		return err
	}
	return s.Store.AppendAudit(ctx, domain.System, "plugin.remove", "plugin", p.ID, p.ID, map[string]any{"version": p.Version, "sha256": p.SHA256})
}

// drop forgets a plugin. If something here still uses what it provided, it keeps what was agreed to, so that the very
// same file can open the logins again.
func (s *Service) drop(ctx context.Context, p domain.Plugin, have *installed) error {
	o := s.open(p)
	uses := s.uses(have, p.ID, o.grant.Lineage)
	if len(uses) == 0 {
		if err := s.Store.ForgetRemovedPlugins(ctx, p.ID); err != nil {
			return err
		}
	} else if o.problem != tampered {
		gone := domain.RemovedPlugin{PluginID: p.ID, SHA256: p.SHA256, Version: p.Version, GrantEnc: p.GrantEnc}
		// The same file may have been here before, under another number. If only that one opens a login, it's worth more.
		before, lineage, err := s.earlier(ctx, p.ID, p.SHA256)
		if err != nil {
			return err
		}
		if lineage != "" && !opensALogin(uses) && opensALogin(s.uses(have, p.ID, lineage)) {
			gone.GrantEnc = before.GrantEnc
		}
		gone.RemovedAt = s.Clock.Now()
		if err := s.Store.PutRemovedPlugin(ctx, gone); err != nil {
			return err
		}
	}
	return s.Store.DeletePlugin(ctx, p.ID)
}
