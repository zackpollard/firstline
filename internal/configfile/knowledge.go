package configfile

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/store"
)

func (a *apply) policyRules(ctx context.Context) error {
	rows, err := a.Store.PolicyRules(ctx)
	if err != nil {
		return err
	}
	var managed, console, desired, before []domain.PolicyRule
	for _, r := range rows {
		if !r.Managed {
			console = append(console, r)
			continue
		}
		before = append(before, r)
		r.ID, r.Position, r.CreatedAt, r.UpdatedAt = "", 0, time.Time{}, time.Time{}
		managed = append(managed, r)
	}
	for _, x := range a.policies {
		r := x.v.rule()
		if r.Tools == nil {
			r.Tools = []string{}
		}
		if r.Classes == nil {
			r.Classes = []domain.ToolClass{}
		}
		if r.Runners == nil {
			r.Runners = []string{}
		}
		if r.Components == nil {
			r.Components = []string{}
		}
		if r.Args == nil {
			r.Args = map[string]string{}
		}
		desired = append(desired, r)
	}
	if reflect.DeepEqual(desired, managed) {
		return nil
	}
	a.rulesPlan("policy rules", len(managed), len(desired))
	// A rule is the one it was for as long as it has its name. What it allowed in an open incident counts on.
	for i := range desired {
		if n := slices.IndexFunc(before, func(r domain.PolicyRule) bool { return r.Name == desired[i].Name }); n >= 0 {
			desired[i].ID, desired[i].CreatedAt = before[n].ID, before[n].CreatedAt
		}
	}
	return a.Store.ReplacePolicyRules(ctx, append(desired, console...))
}

func (a *apply) knowledge(ctx context.Context) error {
	rows, err := a.Store.Runbooks(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(r domain.Runbook) string { return r.Slug })
	for _, x := range a.books {
		v := x.v
		old := existing[v.Slug]
		r := old
		r.Title, r.Body, r.Slug, r.Managed, r.Draft = v.Title, v.Body, v.Slug, true, false
		r.Components, r.Checks = append([]string{}, v.Components...), append([]string{}, v.Checks...)
		if a.change("runbook "+v.Slug, r.ID, old.Managed, !reflect.DeepEqual(old, r)) {
			if err := a.Store.PutRunbook(ctx, &r); err != nil {
				return err
			}
		}
		delete(existing, r.Slug)
	}
	for _, r := range existing {
		if !r.Managed {
			continue
		}
		if a.remove("runbook "+r.Slug, r.ID, false) {
			err = a.Store.DeleteRunbook(ctx, r.ID)
		} else {
			r.Managed = false
			err = a.Store.PutRunbook(ctx, &r)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) sectionsAndSettings(ctx context.Context) error {
	for _, key := range []string{"correlation", "paging", "statusPage", "responder", "publish", "retention"} {
		current, managed, err := a.Store.Setting(ctx, key)
		if err != nil {
			return err
		}
		label := "settings " + key
		if value, ok := a.settings[key]; ok {
			if use, err := usable(value, current); err != nil {
				return err
			} else if !use {
				continue
			}
			name := key
			if current == nil {
				name = ""
			}
			// Compare with today's defaults, including fields that older versions never wrote.
			previous, _, err := domain.SettingsSection(key, current, available)
			if a.change(label, name, managed, err != nil || !reflect.DeepEqual(previous, value)) {
				err = a.Store.PutSetting(ctx, key, value, true)
				if err != nil {
					return err
				}
			}
		} else if managed {
			if a.remove(label, key, false) {
				err = a.Store.ConfigRemoveSetting(ctx, key)
			} else {
				err = a.Store.PutSetting(ctx, key, current, false)
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// usable takes out what a section says about integrations that this version doesn't have, and
// puts back what's stored for them. It's false when that leaves the whole section as it was.
func usable(section any, stored json.RawMessage) (bool, error) {
	switch v := section.(type) {
	case *domain.ResponderSettings:
		return slices.Contains(available.Engines(), v.Engine), nil
	case *domain.PublishSettings:
		var old domain.PublishSettings
		if stored != nil {
			if err := json.Unmarshal(stored, &old); err != nil {
				return false, err
			}
		}
		targets := []domain.PublishTarget{}
		for _, t := range v.Targets {
			if slices.Contains(available.Targets(), t.Kind) {
				targets = append(targets, t)
			} else if i := slices.IndexFunc(old.Targets, func(o domain.PublishTarget) bool { return o.ID == t.ID }); i >= 0 {
				targets = append(targets, old.Targets[i])
			}
		}
		v.Targets = targets
	}
	return true, nil
}

func (a *apply) repositories(ctx context.Context) error {
	if err := a.github(ctx); err != nil {
		return err
	}
	rows, err := a.Store.Repositories(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(r domain.Repository) string { return r.Name })
	for _, x := range a.repos {
		old := existing[x.v.Name]
		v, err := x.v.Apply(a.Box, old)
		if unknown(err) {
			a.lacks(x.pos, "Repository "+strconv.Quote(x.v.Name), err)
			delete(existing, x.v.Name)
			continue
		}
		if err != nil {
			return err
		}
		v.Managed = true
		if a.change("repository "+v.Name, old.ID, old.Managed, !reflect.DeepEqual(old, v)) {
			if err := a.Store.PutRepository(ctx, v); err != nil {
				return err
			}
			if err := a.Store.AppendAudit(ctx, domain.System, "repository.apply", "repository", v.ID, v.Name, nil); err != nil {
				return err
			}
		}
		delete(existing, v.Name)
	}
	if err := errors.Join(a.errors...); err != nil {
		return err
	}
	for _, v := range existing {
		if !v.Managed {
			continue
		}
		if a.remove("repository "+v.Name, v.ID, false) {
			err = a.Store.DeleteRepository(ctx, v.ID)
		} else {
			v.Managed = false
			err = a.Store.PutRepository(ctx, v)
		}
		if err != nil {
			return err
		}
		if err := a.Store.AppendAudit(ctx, domain.System, "repository.remove", "repository", v.ID, v.Name, nil); err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) github(ctx context.Context) error {
	old, err := a.Store.GitHubApp(ctx)
	if err != nil {
		return err
	}
	next := store.GitHubApp{Revision: old.Revision}
	if a.app == nil {
		if !old.Managed {
			return nil
		}
		if !a.remove("GitHub App", "github", false) {
			next = old
			next.Managed = false
		}
	} else {
		v := a.app.v
		if v.ID <= 0 || v.Installation < 0 {
			return domain.Invalid("githubApp", "check the app and installation IDs")
		}
		server, err := githubapp.Server(v.Server)
		if err != nil {
			return err
		}
		raw, _ := a.Box.Open("github-app", old.KeyEnc)
		if old.Managed && old.ID == v.ID && old.Installation == v.Installation && old.Server == server && raw == v.PrivateKey {
			return nil
		}
		sealed, err := githubapp.Seal(a.Box, v.PrivateKey)
		if err != nil {
			return err
		}
		next = store.GitHubApp{Revision: old.Revision, ID: v.ID, Installation: v.Installation, Server: server, KeyEnc: sealed, Managed: true}
		key := ""
		if old.ID != 0 {
			key = "github"
		}
		a.change("GitHub App", key, old.Managed, true)
	}
	if err := a.Store.PutGitHubApp(ctx, a.Box, next); err != nil {
		return err
	}
	return a.Store.AppendAudit(ctx, domain.System, "github.apply", "github", "github", "GitHub App", nil)
}
