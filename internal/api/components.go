package api

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
)

type groupBody struct {
	Slug      string `json:"slug" minLength:"1" maxLength:"64"`
	Name      string `json:"name" minLength:"1" maxLength:"100"`
	Position  int    `json:"position,omitempty"`
	Collapsed bool   `json:"collapsed,omitempty"`
}

type componentBody struct {
	Slug               string   `json:"slug" minLength:"1" maxLength:"64"`
	Name               string   `json:"name" minLength:"1" maxLength:"100"`
	Description        string   `json:"description,omitempty" maxLength:"500"`
	GroupID            *string  `json:"groupId,omitempty"`
	Position           int      `json:"position,omitempty"`
	Public             bool     `json:"public,omitempty"`
	Critical           bool     `json:"critical,omitempty"`
	EscalationPolicyID *string  `json:"escalationPolicyId,omitempty"`
	AlwaysPage         bool     `json:"alwaysPage,omitempty"`
	RunnerID           *string  `json:"runnerId,omitempty"`
	DependsOn          []string `json:"dependsOn,omitempty"`
}

type overrideBody struct {
	Status *domain.ComponentStatus `json:"status" enum:"operational,maintenance,degraded,outage" doc:"Null removes the override"`
	Reason string                  `json:"reason,omitempty" maxLength:"500"`
}

// ComponentDetail is everything the component page shows.
type ComponentDetail struct {
	Component  domain.Component   `json:"component"`
	Uptime     domain.Uptime      `json:"uptime"`
	Checks     []domain.Check     `json:"checks"`
	Incidents  []domain.Incident  `json:"incidents"`
	Experience []store.Experience `json:"experience,omitempty"`
	Runbooks   []domain.Runbook   `json:"runbooks"`
}

type maintenanceBody struct {
	Title        string    `json:"title" minLength:"1" maxLength:"200"`
	Description  string    `json:"description,omitempty" maxLength:"5000"`
	Public       bool      `json:"public,omitempty"`
	ComponentIDs []string  `json:"componentIds" minItems:"1"`
	StartsAt     time.Time `json:"startsAt"`
	EndsAt       time.Time `json:"endsAt"`
}

type startMaintenanceBody struct {
	EndsAt *time.Time `json:"endsAt,omitempty" doc:"A future end time. Omit to keep the planned duration from now."`
}

type MaintenanceDetail struct {
	Maintenance domain.Maintenance `json:"maintenance"`
	Updates     []domain.Update    `json:"updates"`
}

type daysInput struct {
	Days int `query:"days" default:"90" minimum:"1" maximum:"365"`
}

type textBody struct {
	Body string `json:"body" minLength:"1" maxLength:"10000"`
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

func (a *API) registerComponents() {
	handle(a, domain.RoleViewer, tagComponents, http.MethodGet, "/groups", "listGroups", "Component groups", func(ctx context.Context, _ *None) ([]domain.ComponentGroup, error) {
		return a.Store.Groups(ctx)
	})
	putGroup := func(ctx context.Context, g domain.ComponentGroup, b groupBody) (*domain.ComponentGroup, error) {
		if !slugPattern.MatchString(b.Slug) {
			return nil, domain.Invalid("slug", "use lowercase letters, numbers and single dashes")
		}
		g.Slug, g.Name, g.Position, g.Collapsed = b.Slug, b.Name, b.Position, b.Collapsed
		components, err := a.Store.Components(ctx)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(components, func(c domain.Component) bool { return c.Public && c.GroupID != nil && *c.GroupID == g.ID }) {
			if err := a.publicName(ctx, "name", g.Name); err != nil {
				return nil, err
			}
		}
		return &g, a.save(ctx, "group.save", "group", func() string { return g.ID }, g.Name, g.Managed, func(ctx context.Context) error { return a.Store.PutGroup(ctx, &g) })
	}
	handleEdit(a, domain.RoleAdmin, tagComponents, http.MethodPost, "/groups", "createGroup", "Add a group", func(ctx context.Context, in *Sent[groupBody]) (*domain.ComponentGroup, error) {
		return putGroup(ctx, domain.ComponentGroup{}, in.Body)
	})
	handleEdit(a, domain.RoleAdmin, tagComponents, http.MethodPut, "/groups/{id}", "updateGroup", "Change a group", func(ctx context.Context, in *ByIDSent[groupBody]) (*domain.ComponentGroup, error) {
		g, err := a.Store.Group(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return putGroup(ctx, g, in.Body)
	})
	handleEdit(a, domain.RoleAdmin, tagComponents, http.MethodDelete, "/groups/{id}", "deleteGroup", "Remove a group, keeping its components", func(ctx context.Context, in *ByID) (None, error) {
		g, err := a.Store.Group(ctx, in.ID)
		if err != nil {
			return None{}, err
		}
		return None{}, a.save(ctx, "group.delete", "group", func() string { return g.ID }, g.Name, g.Managed, func(ctx context.Context) error { return a.Store.DeleteGroup(ctx, g.ID) })
	})

	handle(a, domain.RoleViewer, tagComponents, http.MethodGet, "/components", "listComponents", "Every component with its status", func(ctx context.Context, _ *None) ([]domain.Component, error) {
		return a.Store.Components(ctx)
	})
	handle(a, domain.RoleViewer, tagComponents, http.MethodGet, "/components/{id}", "getComponent", "One component in detail", func(ctx context.Context, in *ByID) (ComponentDetail, error) {
		var d ComponentDetail
		var err error
		if d.Component, err = a.Store.Component(ctx, in.ID); err != nil {
			return d, err
		}
		if d.Checks, err = a.Store.Checks(ctx, store.CheckFilter{ComponentIDs: []string{in.ID}}); err != nil {
			return d, err
		}
		if d.Incidents, err = a.Store.Incidents(ctx, store.IncidentFilter{ComponentID: in.ID, Limit: 20}); err != nil {
			return d, err
		}
		if d.Experience, err = a.Store.Experience(ctx, d.Component.ID, 2147483647); err != nil {
			return d, err
		}
		if d.Runbooks, err = a.Store.RunbooksFor(ctx, []string{d.Component.Slug}, checkNames(d.Checks)); err != nil {
			return d, err
		}
		up, err := a.Uptime.Uptime(ctx, 90, in.ID)
		if err == nil && len(up) == 1 {
			d.Uptime = up[0]
		}
		return d, err
	})
	putComponent := func(ctx context.Context, c domain.Component, b componentBody) (*domain.Component, error) {
		c.Slug, c.Name, c.Description, c.GroupID, c.Position = b.Slug, b.Name, b.Description, b.GroupID, b.Position
		c.Public, c.Critical, c.AlwaysPage, c.EscalationPolicyID = b.Public, b.Critical, b.AlwaysPage, b.EscalationPolicyID
		c.RunnerID, c.DependsOn = b.RunnerID, b.DependsOn
		if !slugPattern.MatchString(c.Slug) {
			return nil, domain.Invalid("slug", "use lowercase letters, numbers and single dashes")
		}
		if c.Public {
			if err := a.publicName(ctx, "name", c.Name); err != nil {
				return nil, err
			}
			if err := a.publicName(ctx, "description", c.Description); err != nil {
				return nil, err
			}
			if c.GroupID != nil {
				g, err := a.Store.Group(ctx, *c.GroupID)
				if err != nil {
					return nil, err
				}
				if err := a.publicName(ctx, "groupId", g.Name); err != nil {
					return nil, err
				}
			}
		}
		deps, err := a.Store.Dependencies(ctx)
		if err != nil {
			return nil, err
		}
		if c.ID != "" {
			deps[c.ID] = c.DependsOn
			if domain.DependsOnItself(deps, c.ID) {
				return nil, domain.Invalid("dependsOn", "would make it depend on itself")
			}
		}
		err = a.save(ctx, "component.save", "component", func() string { return c.ID }, c.Name, c.Managed, func(ctx context.Context) error { return a.Store.PutComponent(ctx, &c) })
		if err != nil {
			return nil, err
		}
		ids, err := a.Store.OpenIncidentIDs(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		if err := a.Incidents.RefreshComponents(ctx, ids); err != nil {
			return nil, err
		}
		return a.reprojected(ctx, c.ID)
	}
	handleEdit(a, domain.RoleAdmin, tagComponents, http.MethodPost, "/components", "createComponent", "Add a component", func(ctx context.Context, in *Sent[componentBody]) (*domain.Component, error) {
		return putComponent(ctx, domain.Component{}, in.Body)
	})
	handleEdit(a, domain.RoleAdmin, tagComponents, http.MethodPut, "/components/{id}", "updateComponent", "Change a component", func(ctx context.Context, in *ByIDSent[componentBody]) (*domain.Component, error) {
		c, err := a.Store.Component(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		return putComponent(ctx, c, in.Body)
	})
	handleEdit(a, domain.RoleAdmin, tagComponents, http.MethodDelete, "/components/{id}", "deleteComponent", "Remove a component and its history", func(ctx context.Context, in *ByID) (None, error) {
		c, err := a.Store.Component(ctx, in.ID)
		if err != nil {
			return None{}, err
		}
		ids, err := a.Store.OpenIncidentIDs(ctx, c.ID)
		if err != nil {
			return None{}, err
		}
		err = a.save(ctx, "component.delete", "component", func() string { return c.ID }, c.Name, c.Managed, func(ctx context.Context) error {
			if err := a.Store.CheckComponentRemoval(ctx, c); err != nil {
				return err
			}
			if err := a.Store.DeleteComponent(ctx, c.ID); err != nil {
				return err
			}
			if err := a.Incidents.RefreshComponents(ctx, ids); err != nil {
				return err
			}
			return a.Projector.Recompute(ctx)
		})
		return None{}, err
	})
	// Config files own a component's definition, not its override, so this works on managed ones too.
	handleEdit(a, domain.RoleResponder, tagComponents, http.MethodPut, "/components/{id}/override", "overrideComponent", "Pin a component's status by hand", func(ctx context.Context, in *ByIDSent[overrideBody]) (*domain.Component, error) {
		c, err := a.Store.Component(ctx, in.ID)
		if err != nil {
			return nil, err
		}
		c.OverrideStatus, c.OverrideReason = in.Body.Status, in.Body.Reason
		if err := a.save(ctx, "component.override", "component", func() string { return c.ID }, c.Name, false, func(ctx context.Context) error { return a.Store.PutComponent(ctx, &c) }); err != nil {
			return nil, err
		}
		return a.reprojected(ctx, c.ID)
	})
	handle(a, domain.RoleViewer, tagComponents, http.MethodGet, "/uptime", "listUptime", "Uptime of every component", func(ctx context.Context, in *daysInput) ([]domain.Uptime, error) {
		return a.Uptime.Uptime(ctx, in.Days)
	})

	handle(a, domain.RoleViewer, tagComponents, http.MethodGet, "/maintenance", "listMaintenance", "Maintenance windows, latest first", func(ctx context.Context, _ *None) ([]domain.Maintenance, error) {
		return a.Store.Maintenances(ctx, 100)
	})
	handle(a, domain.RoleViewer, tagComponents, http.MethodGet, "/maintenance/{id}", "getMaintenance", "One maintenance window", func(ctx context.Context, in *ByID) (d MaintenanceDetail, err error) {
		if d.Maintenance, err = a.Store.Maintenance(ctx, in.ID); err != nil {
			return d, err
		}
		d.Updates, err = a.Store.MaintenanceUpdates(ctx, in.ID)
		return d, err
	})
	fill := func(m domain.Maintenance, b maintenanceBody) domain.Maintenance {
		m.Title, m.Description, m.Public, m.ComponentIDs, m.StartsAt, m.EndsAt = b.Title, b.Description, b.Public, b.ComponentIDs, b.StartsAt, b.EndsAt
		return m
	}
	handle(a, domain.RoleResponder, tagComponents, http.MethodPost, "/maintenance", "scheduleMaintenance", "Plan maintenance", func(ctx context.Context, in *Sent[maintenanceBody]) (*domain.Maintenance, error) {
		return a.Maintenance.Schedule(ctx, actor(ctx), fill(domain.Maintenance{}, in.Body))
	})
	handle(a, domain.RoleResponder, tagComponents, http.MethodPut, "/maintenance/{id}", "updateMaintenance", "Change a maintenance window", func(ctx context.Context, in *ByIDSent[maintenanceBody]) (*domain.Maintenance, error) {
		return a.Maintenance.Edit(ctx, actor(ctx), fill(domain.Maintenance{ID: in.ID}, in.Body))
	})
	handle(a, domain.RoleResponder, tagComponents, http.MethodPost, "/maintenance/{id}/start", "startMaintenance", "Start now for the planned duration or until a new end time", func(ctx context.Context, in *ByIDSent[*startMaintenanceBody]) (*domain.Maintenance, error) {
		var end *time.Time
		if in.Body != nil {
			end = in.Body.EndsAt
		}
		return a.Maintenance.StartNow(ctx, actor(ctx), in.ID, end)
	})
	for _, t := range []struct {
		path, id, summary string
		do                func(MaintenanceService, context.Context, domain.Actor, string) (*domain.Maintenance, error)
	}{
		{"complete", "completeMaintenance", "Finish it now", MaintenanceService.Complete},
		{"cancel", "cancelMaintenance", "Call it off", MaintenanceService.Cancel},
	} {
		handle(a, domain.RoleResponder, tagComponents, http.MethodPost, "/maintenance/{id}/"+t.path, t.id, t.summary, func(ctx context.Context, in *ByID) (*domain.Maintenance, error) {
			return t.do(a.Maintenance, ctx, actor(ctx), in.ID)
		})
	}
	handle(a, domain.RoleResponder, tagComponents, http.MethodPost, "/maintenance/{id}/updates", "postMaintenanceUpdate", "Post a public update", func(ctx context.Context, in *ByIDSent[textBody]) (*domain.Update, error) {
		return a.Maintenance.PostUpdate(ctx, actor(ctx), in.ID, in.Body.Body)
	})
}

func (a *API) reprojected(ctx context.Context, componentID string) (*domain.Component, error) {
	if err := a.Projector.Recompute(ctx); err != nil {
		return nil, err
	}
	c, err := a.Store.Component(ctx, componentID)
	return &c, err
}

// publicName refuses to put a word on the status page that must never go public.
func (a *API) publicName(ctx context.Context, field, text string) error {
	s, err := a.Settings.Settings(ctx)
	if err != nil {
		return err
	}
	if word := redact.ForbiddenPhrase(text, s.StatusPage.NeverSay); word != "" {
		return domain.Invalid(field, "the status page would show %q, which must never go public", word)
	}
	return nil
}

// Start each attempt with fresh reads, including the managed flag and any
// generated IDs. The audit, events and projection all belong to that attempt.
// Config files take turns with edits, or they could take over what one is about to change.
func handleEdit[I, O any](a *API, role domain.Role, tag, method, path, id, summary string, edit func(context.Context, *I) (O, error)) {
	handle(a, role, tag, method, path, id, summary, func(ctx context.Context, in *I) (O, error) { return inTurn(ctx, a, in, edit) })
}

// inTurn is the edit of handleEdit, for an operation that has something to do before it.
func inTurn[I, O any](ctx context.Context, a *API, in *I, edit func(context.Context, *I) (O, error)) (O, error) {
	var out O
	err := a.Store.RetryTx(ctx, func(ctx context.Context) (err error) {
		if err := a.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		out, err = edit(ctx, in)
		return err
	})
	return out, err
}

// save runs a plain settings write with its audit entry and change event, all in
// one transaction. It refuses objects that config files own.
func (a *API) save(ctx context.Context, action, kind string, objectID func() string, name string, managed bool, write func(ctx context.Context) error) error {
	if managed {
		return domain.ErrManaged
	}
	return a.Store.Tx(ctx, func(ctx context.Context) error {
		if err := write(ctx); err != nil {
			return err
		}
		if err := a.Store.AppendAudit(ctx, actor(ctx), action, kind, objectID(), name, nil); err != nil {
			return err
		}
		event := core.EventSettingsChanged
		if kind == "component" || kind == "group" {
			event = core.EventComponentsChanged
		}
		return a.Publisher.Publish(ctx, event, "", objectID(), map[string]string{"kind": kind})
	})
}

func checkNames(checks []domain.Check) []string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.Name
	}
	return names
}
