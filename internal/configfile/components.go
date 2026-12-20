package configfile

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

func (a *apply) infrastructure(ctx context.Context) error {
	rows, err := a.Store.Groups(ctx)
	if err != nil {
		return err
	}
	groups := index(rows, func(g domain.ComponentGroup) string { return g.Slug })
	for _, x := range a.files.groups {
		v := x.v
		old := groups[v.Slug]
		g := old
		g.Slug, g.Name, g.Position, g.Collapsed, g.Managed = v.Slug, v.Name, v.Position, v.Collapsed, true
		if a.change("group "+v.Slug, g.ID, old.Managed, g != old) {
			if err := a.Store.PutGroup(ctx, &g); err != nil {
				return err
			}
		}
		a.groups[g.Slug] = g.ID
		delete(groups, g.Slug)
	}
	if err := a.setComponents(ctx); err != nil {
		return err
	}
	for _, g := range groups {
		if !g.Managed {
			continue
		}
		if a.remove("group "+g.Slug, g.ID, false) {
			err = a.Store.DeleteGroup(ctx, g.ID)
		} else {
			g.Managed = false
			err = a.Store.PutGroup(ctx, &g)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *apply) setComponents(ctx context.Context) error {
	rows, err := a.Store.Components(ctx)
	if err != nil {
		return err
	}
	existing := index(rows, func(c domain.Component) string { return c.Slug })
	desired := index(a.files.components, func(x item[component]) string { return x.v.Slug })
	var save func(component) error
	save = func(v component) error {
		if a.components[v.Slug] != "" {
			return nil
		}
		old := existing[v.Slug]
		c := old
		c.Slug, c.Name, c.Description, c.Position = v.Slug, v.Name, v.Description, v.Position
		c.Public, c.Critical, c.AlwaysPage, c.Managed = v.Public, v.Critical, v.AlwaysPage, true
		c.GroupID, c.RunnerID = ref(a.groups, v.Group), ref(a.runners, v.Runner)
		c.DependsOn = []string{}
		for _, key := range v.DependsOn {
			if err := save(desired[key].v); err != nil {
				return err
			}
			c.DependsOn = append(c.DependsOn, a.components[key])
		}
		slices.Sort(c.DependsOn)
		if a.change("component "+c.Slug, c.ID, old.Managed, !reflect.DeepEqual(old, c)) {
			if err := a.Store.PutComponent(ctx, &c); err != nil {
				return err
			}
		}
		a.components[c.Slug] = c.ID
		delete(existing, c.Slug)
		return nil
	}
	for _, x := range a.files.components {
		if err := save(x.v); err != nil {
			return err
		}
	}
	for _, c := range existing {
		if !c.Managed {
			continue
		}
		history, err := a.Store.ConfigComponentHistory(ctx, c.ID)
		if err != nil {
			return err
		}
		label := "component " + c.Slug
		if history {
			label += " with history"
		}
		if a.remove(label, c.ID, history) {
			err = a.Store.DeleteComponent(ctx, c.ID)
		} else {
			a.released = append(a.released, c.ID)
			err = a.Store.ConfigReleaseComponent(ctx, c.ID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// linkPolicies comes after both components and policies are there, and before old policies
// go, so that all of it can change in one apply.
func (a *apply) linkPolicies(ctx context.Context, policies map[string]string) error {
	rows, err := a.Store.Components(ctx)
	if err != nil {
		return err
	}
	current := index(rows, func(c domain.Component) string { return c.Slug })
	for _, x := range a.files.components {
		c, want := current[x.v.Slug], ref(policies, x.v.EscalationPolicy)
		if reflect.DeepEqual(c.EscalationPolicyID, want) {
			continue
		}
		c.EscalationPolicyID = want
		if err := a.Store.PutComponent(ctx, &c); err != nil {
			return err
		}
		a.plan = append(a.plan, "Change the escalation policy of component "+c.Slug)
	}
	return nil
}

// removePolicy takes the policy from components that leave the files together with it.
// Nobody could change those before. Any other component that uses it stops the apply.
func (a *apply) removePolicy(ctx context.Context, policyID string) error {
	for _, key := range a.released {
		c, err := a.Store.Component(ctx, key)
		if err != nil {
			return err
		}
		if c.EscalationPolicyID == nil || *c.EscalationPolicyID != policyID {
			continue
		}
		c.EscalationPolicyID = nil
		if err := a.Store.PutComponent(ctx, &c); err != nil {
			return err
		}
	}
	return a.Store.DeleteEscalationPolicy(ctx, policyID)
}

// publicNames is everything the status page takes from components and their groups.
func (a *apply) publicNames(ctx context.Context) (map[string]bool, error) {
	rows, err := a.Store.Groups(ctx)
	if err != nil {
		return nil, err
	}
	groups := index(rows, func(g domain.ComponentGroup) string { return g.ID })
	components, err := a.Store.Components(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, c := range components {
		if !c.Public {
			continue
		}
		names[c.Name], names[c.Description] = true, true
		if c.GroupID != nil {
			names[groups[*c.GroupID].Name] = true
		}
	}
	return names, nil
}

// keepPrivate refuses files that would put a word on the status page that must never go
// public, whether the list of those comes from the files or the console. What the page
// showed before the apply doesn't count.
func (a *apply) keepPrivate(ctx context.Context, before map[string]bool) error {
	raw, _, err := a.Store.Setting(ctx, "statusPage")
	if err != nil || raw == nil {
		return err
	}
	var page domain.StatusPageSettings
	if err := json.Unmarshal(raw, &page); err != nil {
		return err
	}
	after, err := a.publicNames(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if word := redact.ForbiddenPhrase(name, page.NeverSay); word != "" && !before[name] {
			return fmt.Errorf("the status page would show %q, and %q must never go public", name, word)
		}
	}
	return nil
}
