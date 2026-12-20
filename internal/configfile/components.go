package configfile

import (
	"context"
	"reflect"
	"slices"

	"github.com/zackpollard/firstline/internal/domain"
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
			err = a.Store.ConfigReleaseComponent(ctx, c.ID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
