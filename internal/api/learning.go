package api

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

const longestRunbook = 100_000 // as in runbookBody

type outcomeBody struct {
	Outcome string `json:"outcome" enum:"helped,didn't help,unclear"`
}

type acceptBody struct {
	RunbookID string `json:"runbookId"`
	Line      string `json:"line" minLength:"1" maxLength:"4096" doc:"Exactly as it is in the responder's runbook now"`
}

func (a *API) registerLearning() {
	handle(a, domain.RoleResponder, tagKnowledge, http.MethodPut, "/components/{id}/experience", "editExperience", "Edit the responder's runbook", func(ctx context.Context, in *ByIDSent[store.ExperienceEdit]) (store.Experience, error) {
		return a.Store.EditExperience(ctx, a.Publisher, actor(ctx), in.ID, in.Body)
	})
	handleEdit(a, domain.RoleResponder, tagKnowledge, http.MethodPost, "/components/{id}/experience/accept", "acceptExperience", "Add a line of the responder's runbook to one of yours", a.acceptExperience)
	handle(a, domain.RoleResponder, tagRoom, http.MethodPut, "/toolcalls/{id}/outcome", "correctOutcome", "Correct an action's outcome", func(ctx context.Context, in *ByIDSent[outcomeBody]) (None, error) {
		by := actor(ctx)
		if by.Kind != domain.ActorUser {
			return None{}, domain.ErrForbidden
		}
		return None{}, a.Store.Tx(ctx, func(ctx context.Context) error {
			c, err := a.Store.ToolCall(ctx, in.ID)
			if err != nil {
				return err
			}
			if c.IncidentID == nil {
				return domain.ErrNotFound
			}
			if err = a.Store.CorrectOutcome(ctx, in.ID, in.Body.Outcome); err != nil {
				return err
			}
			if err = a.Store.AppendAudit(ctx, by, "outcome.correct", "toolcall", in.ID, c.Tool, in.Body); err != nil {
				return err
			}
			return a.Publisher.Publish(ctx, core.EventToolCallChanged, *c.IncidentID, in.ID, nil)
		})
	})
}

// acceptExperience adds one line at the end of a runbook as it is now, whatever the person who
// accepted it had on their screen. What the responder wrote becomes an instruction to it here, so
// that takes a person.
func (a *API) acceptExperience(ctx context.Context, in *ByIDSent[acceptBody]) (*domain.Runbook, error) {
	if _, err := person(ctx); err != nil {
		return nil, err
	}
	book, err := a.Store.Experience(ctx, in.ID, 1)
	if err != nil {
		return nil, err
	}
	if len(book) == 0 || !slices.ContainsFunc(book[0].Lines, func(l store.ExperienceLine) bool { return l.Text == in.Body.Line }) {
		return nil, domain.Conflict("The responder's runbook changed, and no longer has this line.")
	}
	r, err := a.Store.Runbook(ctx, in.Body.RunbookID)
	if err != nil {
		return nil, err
	}
	if r.Draft {
		return nil, domain.Conflict("%s is a draft from a plugin. Take it over first, or the responder won't see this line.", r.Title)
	}
	if strings.Contains(r.Body, in.Body.Line) {
		return &r, nil
	}
	r.Body = strings.TrimSpace(r.Body + "\n\n" + in.Body.Line)
	if utf8.RuneCountInString(r.Body) > longestRunbook {
		return nil, domain.Conflict("%s has no room for another line.", r.Title)
	}
	return &r, a.save(ctx, "runbook.save", "runbook", func() string { return r.ID }, r.Title, r.Managed, func(ctx context.Context) error { return a.Store.PutRunbook(ctx, &r) })
}
