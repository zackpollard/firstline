package api

import (
	"context"
	"net/http"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

type memoriesInput struct {
	Status    string `query:"status" enum:"confirmed,unconfirmed,retired,all"`
	Component string `query:"component"`
	Kind      string `query:"kind" enum:"fact,cause,fix,caution"`
	Words     string `query:"words" maxLength:"200"`
	Before    string `query:"before" doc:"Last ID on the previous page. If that memory can't be placed any more, this answers 409: start again from the first page. One that moved up meanwhile can repeat others"`
	Limit     int    `query:"limit" default:"50" minimum:"1" maximum:"200"`
}

type memoryBody struct {
	Title      string                 `json:"title" minLength:"1" maxLength:"200"`
	Body       string                 `json:"body" minLength:"1" maxLength:"4000"`
	Kind       string                 `json:"kind" enum:"fact,cause,fix,caution"`
	Components []string               `json:"components,omitempty" maxItems:"50"`
	IncidentID *string                `json:"incidentId,omitempty"`
	Links      []domain.NewMemoryLink `json:"links,omitempty"`
}

type MemoryDetail struct {
	Memory domain.Memory       `json:"memory"`
	Links  []domain.MemoryLink `json:"links"`
}

type memoryVersion struct {
	Version int64 `json:"version" minimum:"1"`
}

type memoryDelete struct {
	ID      string `path:"id"`
	Version int64  `query:"version" required:"true" minimum:"1"`
}

func (a *API) registerMemories() {
	const path = "/memories/{id}"
	handle(a, domain.RoleViewer, tagKnowledge, http.MethodGet, "/memories", "listMemories", "Search memories", func(ctx context.Context, in *memoriesInput) ([]domain.Memory, error) {
		return a.Store.Memories(ctx, store.MemoryFilter{Status: in.Status, Kind: in.Kind, Component: in.Component, Words: in.Words, Limit: in.Limit, Before: in.Before})
	})
	handle(a, domain.RoleViewer, tagKnowledge, http.MethodGet, path, "getMemory", "Read a memory and its links", func(ctx context.Context, in *ByID) (MemoryDetail, error) {
		var d MemoryDetail
		err := a.Store.View(ctx, func(ctx context.Context) (err error) {
			if d.Memory, err = a.Store.Memory(ctx, in.ID); err != nil {
				return err
			}
			d.Links, err = a.Store.MemoryLinks(ctx, in.ID)
			return err
		})
		return d, err
	})
	write := func(ctx context.Context, w store.MemoryWrite) (domain.Memory, error) {
		return a.Store.WriteMemory(ctx, a.Publisher, actor(ctx), w)
	}
	handle(a, domain.RoleResponder, tagKnowledge, http.MethodPost, "/memories", "createMemory", "Save a memory", func(ctx context.Context, in *Sent[memoryBody]) (domain.Memory, error) {
		b := in.Body
		return write(ctx, store.MemoryWrite{Action: "create", IncidentID: b.IncidentID, Edit: domain.MemoryEdit{Title: &b.Title, Body: &b.Body, Kind: &b.Kind, Components: &b.Components, AddLinks: b.Links}})
	})
	handle(a, domain.RoleResponder, tagKnowledge, http.MethodPut, path, "updateMemory", "Edit a memory and its links", func(ctx context.Context, in *ByIDSent[domain.MemoryEdit]) (domain.Memory, error) {
		return write(ctx, store.MemoryWrite{Action: "update", ID: in.ID, Edit: in.Body})
	})
	registerAction := func(action, summary string) {
		handle(a, domain.RoleResponder, tagKnowledge, http.MethodPost, path+"/"+action, action+"Memory", summary, func(ctx context.Context, in *ByIDSent[memoryVersion]) (domain.Memory, error) {
			return write(ctx, store.MemoryWrite{Action: action, ID: in.ID, Edit: domain.MemoryEdit{Version: in.Body.Version}})
		})
	}
	registerAction("confirm", "Confirm a memory")
	registerAction("retire", "Retire a memory")
	handle(a, domain.RoleResponder, tagKnowledge, http.MethodDelete, path, "deleteMemory", "Delete a memory and its links", func(ctx context.Context, in *memoryDelete) (None, error) {
		_, err := write(ctx, store.MemoryWrite{Action: "delete", ID: in.ID, Edit: domain.MemoryEdit{Version: in.Version}})
		return None{}, err
	})
}
