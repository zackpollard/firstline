package api

import (
	"context"
	"net/http"
	"strconv"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type incidentsInput struct {
	Status      string `query:"status" enum:"open,resolved"`
	ComponentID string `query:"componentId"`
	Search      string `query:"search" maxLength:"200"`
	Before      int64  `query:"before" doc:"Only incidents with a lower number, for paging"`
	Limit       int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
}

type incidentOpen struct {
	Title       string          `json:"title" minLength:"1" maxLength:"200"`
	PublicTitle string          `json:"publicTitle,omitempty" maxLength:"200"`
	Severity    domain.Severity `json:"severity" enum:"minor,major,critical"`
	Public      *bool           `json:"public,omitempty" doc:"Left out, it's public when an affected component is"`
	Components  []impactBody    `json:"components,omitempty"`
	Update      string          `json:"update,omitempty" maxLength:"10000" doc:"First public update"`
}

type impactBody struct {
	ComponentID string        `json:"componentId"`
	Impact      domain.Impact `json:"impact" enum:"none,degraded,outage"`
}

// IncidentDetail is an incident with what belongs to it.
type IncidentDetail struct {
	Incident domain.Incident        `json:"incident"`
	Checks   []domain.Check         `json:"checks"`
	Links    []domain.IncidentCheck `json:"checkLinks"`
	Updates  []domain.Update        `json:"updates"`
	Runbooks []domain.Runbook       `json:"runbooks"`
}

type incidentEdit struct {
	Title       *string          `json:"title,omitempty" minLength:"1" maxLength:"200"`
	PublicTitle *string          `json:"publicTitle,omitempty" maxLength:"200"`
	Severity    *domain.Severity `json:"severity,omitempty" enum:"minor,major,critical"`
	Public      *bool            `json:"public,omitempty"`
	HoldResolve *bool            `json:"holdResolve,omitempty"`
	Summary     *string          `json:"summary,omitempty" maxLength:"5000"`
}

type statusBody struct {
	Status      domain.IncidentStatus `json:"status" enum:"investigating,identified,monitoring,resolved"`
	Update      string                `json:"update,omitempty" maxLength:"10000" doc:"Public update to post with it"`
	Reason      string                `json:"reason,omitempty" maxLength:"2000" doc:"Internal note"`
	ClearChecks []string              `json:"clearChecks,omitempty" doc:"IDs of firing checks a signed-in user marked as incorrect. Any other firing check that counts blocks resolution."`
}

type mergeBody struct {
	Into   int64  `json:"into" minimum:"1"`
	Reason string `json:"reason" minLength:"1" maxLength:"2000"`
}
type separateBody struct {
	Reason string `json:"reason" minLength:"1" maxLength:"2000"`
}

type ownerBody struct {
	Owner string `json:"owner" enum:"me,agent,none"`
}

type postmortemBody struct {
	Body   string `json:"body" maxLength:"50000"`
	Public bool   `json:"public"`
}

type afterInput struct {
	ID    string `path:"id" maxLength:"64"`
	After int64  `query:"after" doc:"Only entries after this sequence number"`
	Limit int    `query:"limit" default:"500" minimum:"1" maximum:"1000"`
}

type componentImpactInput struct {
	ID          string `path:"id" maxLength:"64"`
	ComponentID string `path:"componentId" maxLength:"64"`
	Body        struct {
		Impact domain.Impact `json:"impact" enum:"none,degraded,outage"`
	}
}

func (a *API) registerIncidents() {
	handle(a, domain.RoleViewer, tagIncidents, http.MethodGet, "/incidents", "listIncidents", "Incidents, newest first", func(ctx context.Context, in *incidentsInput) ([]domain.Incident, error) {
		return a.Store.Incidents(ctx, store.IncidentFilter{Open: in.Status == "open", Resolved: in.Status == "resolved", ComponentID: in.ComponentID, Search: in.Search, BeforeNumber: in.Before, Limit: in.Limit})
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents", "openIncident", "Open an incident by hand", func(ctx context.Context, in *Sent[incidentOpen]) (*domain.Incident, error) {
		b := in.Body
		components := make([]domain.IncidentComponent, len(b.Components))
		for i, c := range b.Components {
			components[i] = domain.IncidentComponent{ComponentID: c.ComponentID, Impact: domain.ImpactNone, ManualImpact: &c.Impact}
		}
		var inc *domain.Incident
		// One transaction, so a refused update doesn't leave an incident behind.
		err := a.Store.Tx(ctx, func(ctx context.Context) (err error) {
			inc, err = a.Incidents.Open(ctx, actor(ctx), core.OpenIncident{Title: b.Title, PublicTitle: b.PublicTitle, Severity: b.Severity, Public: b.Public, Components: components, Announce: b.Update == ""})
			if err != nil || b.Update == "" {
				return err
			}
			if _, err := a.Incidents.PostUpdate(ctx, actor(ctx), inc.ID, b.Update); err != nil {
				return err
			}
			current, err := a.Store.Incident(ctx, inc.ID)
			inc = &current
			return err
		})
		return inc, err
	})
	handle(a, domain.RoleViewer, tagIncidents, http.MethodGet, "/incidents/{id}", "getIncident", "One incident, by ID or number", func(ctx context.Context, in *ByID) (d IncidentDetail, err error) {
		if number, convErr := strconv.ParseInt(in.ID, 10, 64); convErr == nil {
			d.Incident, err = a.Store.IncidentByNumber(ctx, number)
		} else {
			d.Incident, err = a.Store.Incident(ctx, in.ID)
		}
		if err != nil {
			return d, err
		}
		if d.Links, err = a.Store.IncidentChecks(ctx, d.Incident.ID); err != nil {
			return d, err
		}
		d.Checks = []domain.Check{}
		for _, l := range d.Links {
			c, err := a.Store.Check(ctx, l.CheckID)
			if err != nil {
				return d, err
			}
			d.Checks = append(d.Checks, c)
		}
		if d.Updates, err = a.Store.IncidentUpdates(ctx, d.Incident.ID); err != nil {
			return d, err
		}
		slugs := []string{}
		for _, c := range d.Incident.Components {
			full, err := a.Store.Component(ctx, c.ComponentID)
			if err != nil {
				return d, err
			}
			slugs = append(slugs, full.Slug)
		}
		d.Runbooks, err = a.Store.RunbooksFor(ctx, slugs, checkNames(d.Checks))
		return d, err
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPatch, "/incidents/{id}", "updateIncident", "Change an incident", func(ctx context.Context, in *ByIDSent[incidentEdit]) (*domain.Incident, error) {
		b := in.Body
		return a.Incidents.Edit(ctx, actor(ctx), in.ID, core.IncidentEdit{Title: b.Title, PublicTitle: b.PublicTitle, Severity: b.Severity, Public: b.Public, HoldResolve: b.HoldResolve, Summary: b.Summary})
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents/{id}/status", "setIncidentStatus", "Move an incident on", func(ctx context.Context, in *ByIDSent[statusBody]) (*domain.Incident, error) {
		return a.Incidents.SetStatus(ctx, actor(ctx), in.ID, core.StatusChange{To: in.Body.Status, PublicBody: in.Body.Update, Reason: in.Body.Reason, ClearChecks: in.Body.ClearChecks})
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents/{id}/merge", "mergeIncidents", "Merge into another open incident", func(ctx context.Context, in *ByIDSent[mergeBody]) (*domain.Incident, error) {
		k, err := a.Store.IncidentByNumber(ctx, in.Body.Into)
		if err != nil {
			return nil, err
		}
		return a.Incidents.Merge(ctx, actor(ctx), in.ID, k.ID, in.Body.Reason)
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents/{id}/separate", "separateIncident", "Separate a merged incident", func(ctx context.Context, in *ByIDSent[separateBody]) (*domain.Incident, error) {
		return a.Incidents.Separate(ctx, actor(ctx), in.ID, in.Body.Reason)
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents/{id}/reopen", "reopenIncident", "Open a resolved incident again", func(ctx context.Context, in *ByIDSent[textBody]) (*domain.Incident, error) {
		return a.Incidents.Reopen(ctx, actor(ctx), in.ID, in.Body.Body)
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPut, "/incidents/{id}/owner", "setIncidentOwner", "Take an incident, or give it back", func(ctx context.Context, in *ByIDSent[ownerBody]) (*domain.Incident, error) {
		switch in.Body.Owner {
		case "me":
			u, err := person(ctx)
			if err != nil {
				return nil, err
			}
			return a.takeOwnership(ctx, in.ID, u.ID)
		case "agent":
			return a.Incidents.SetOwner(ctx, actor(ctx), in.ID, domain.OwnerAgent, "")
		default:
			return a.Incidents.SetOwner(ctx, actor(ctx), in.ID, domain.OwnerNone, "")
		}
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPut, "/incidents/{id}/components/{componentId}", "setIncidentComponent", "Set what an incident does to a component", func(ctx context.Context, in *componentImpactInput) (*domain.Incident, error) {
		return a.Incidents.SetComponentImpact(ctx, actor(ctx), in.ID, in.ComponentID, in.Body.Impact)
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents/{id}/updates", "postUpdate", "Post a public update", func(ctx context.Context, in *ByIDSent[textBody]) (*domain.Update, error) {
		return a.Incidents.PostUpdate(ctx, actor(ctx), in.ID, in.Body.Body)
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPatch, "/updates/{id}", "editUpdate", "Correct a public update", func(ctx context.Context, in *ByIDSent[textBody]) (*domain.Update, error) {
		return a.Incidents.EditUpdate(ctx, actor(ctx), in.ID, in.Body.Body)
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPost, "/incidents/{id}/notes", "addNote", "Add an internal note", func(ctx context.Context, in *ByIDSent[textBody]) (*domain.TimelineEntry, error) {
		return a.Incidents.Note(ctx, actor(ctx), in.ID, core.TimelineNote{Kind: domain.TimelineNote, Title: "Note", Body: in.Body.Body})
	})
	handle(a, domain.RoleResponder, tagIncidents, http.MethodPut, "/incidents/{id}/postmortem", "setPostmortem", "Write the postmortem", func(ctx context.Context, in *ByIDSent[postmortemBody]) (*domain.Incident, error) {
		return a.Incidents.SetPostmortem(ctx, actor(ctx), in.ID, in.Body.Body, in.Body.Public)
	})
	handle(a, domain.RoleViewer, tagIncidents, http.MethodGet, "/incidents/{id}/timeline", "getTimeline", "Everything that happened, in order", func(ctx context.Context, in *afterInput) ([]domain.TimelineEntry, error) {
		return a.Store.Timeline(ctx, in.ID, in.After, in.Limit)
	})
}
