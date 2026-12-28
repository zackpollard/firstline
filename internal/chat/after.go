package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// mostQuestions is how many questions a card has room for, with their buttons.
const mostQuestions = 5

// lastRow puts a button below all others.
const lastRow = 100

// after adds what comes after an incident to its card. All of it is an edit, so nobody hears it.
func (p *pass) after(ctx context.Context, v *post) error {
	if p.incident.ResolvedAt == nil {
		return nil
	}
	at, err := p.learned(ctx, v)
	if err != nil {
		return err
	}
	if err := p.wonders(ctx, v); err != nil {
		return err
	}
	if at != "" && p.URL != nil {
		v.Buttons = append(v.Buttons, button{Label: "See what it learned", URL: p.URL.JoinPath("app").String() + at, Row: lastRow})
	}
	return nil
}

// learned adds what the review of the incident saved, and returns where the console has it.
func (p *pass) learned(ctx context.Context, v *post) (at string, err error) {
	n := slices.IndexFunc(p.calls, func(c domain.ToolCall) bool {
		return c.Actor.ID == domain.ReviewActor(p.incident.ID).ID && c.Status == domain.CallSucceeded && c.Tool != domain.SuggestRule && !c.RequestedAt.Before(p.incident.ActiveSince)
	})
	if n < 0 {
		return "", nil
	}
	c := p.calls[n]
	if c.Tool == "mark_practice" { // that's nothing to learn
		return "", nil
	}
	var saved struct {
		ID, Component, Title, Body string
		Version                    int
	}
	_ = json.Unmarshal(c.Args, &saved) // they were checked against the tool's schema
	var lines []block
	if c.Tool == "update_my_runbook" {
		component, err := p.DB.ComponentBySlug(ctx, saved.Component)
		if errors.Is(err, domain.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		added, err := p.DB.ExperienceAdded(ctx, component.ID, saved.Version+1)
		if err != nil {
			return "", err
		}
		list := block{Kind: "list"}
		for _, line := range added {
			list.Children = append(list.Children, paragraph(redact.StoredText(line)))
		}
		if len(added) > 0 {
			lines = []block{list}
		}
		at = "/components/" + component.ID + "#learned"
	} else {
		if saved.ID == "" { // it's new, so only the answer has it
			_, saved.ID, _ = strings.Cut(c.Output, "Saved ")
			saved.ID, _, _ = strings.Cut(saved.ID, " ")
		}
		if saved.Title != "" {
			lines = []block{{Spans: []span{{Text: redact.StoredText(saved.Title), Bold: true}}}}
		}
		lines = append(lines, formatted(saved.Body).Body...)
		at = "/memory/" + saved.ID
	}
	if len(lines) == 0 {
		return "", nil
	}
	v.Body = append(v.Body, block{Kind: "fold", Summary: "What it learned", Children: lines})
	return at, nil
}

// wonders adds the questions that wait without a page, and those answered since it was resolved.
func (p *pass) wonders(ctx context.Context, v *post) error {
	list, err := p.DB.IncidentQuestions(ctx, p.incident.ID)
	if err != nil {
		return err
	}
	var asked []domain.Question
	open := 0
	for _, q := range slices.Backward(list) { // oldest first
		switch {
		case !q.Quiet, q.Status == domain.QuestionWithdrawn, q.Status == domain.QuestionAnswered && q.AnsweredAt.Before(*p.incident.ResolvedAt):
			continue
		case q.Status == domain.QuestionOpen:
			if open++; open > mostQuestions {
				continue
			}
		}
		asked = append(asked, q)
	}
	if len(asked) == 0 {
		return nil
	}
	title := "When you have time"
	if open == 0 {
		title = "Answered"
	}
	v.Body = append(v.Body, block{Kind: "heading", Text: title})
	for n, q := range asked {
		mark, text := "", q.Body
		if len(asked) > 1 {
			mark = strconv.Itoa(n + 1)
			text = mark + ". " + text
		}
		v.Body = append(v.Body, lead(text, "The rest")...)
		if q.Status == domain.QuestionAnswered {
			v.Body = append(v.Body, p.answered(ctx, q))
		} else if p.responds {
			p.offer(v, q, mark)
		}
	}
	switch reply := !p.room.app.Features().Buttons && p.responds; {
	case open > mostQuestions:
		v.Body = append(v.Body, block{Text: fmt.Sprintf("The console has %d more.", open-mostQuestions)})
	case open > 1 && reply:
		v.Body = append(v.Body, block{Text: "Answer them in the console."})
	case open == 1 && reply:
		v.Body = append(v.Body, block{Text: "Reply with your answer."})
	}
	return nil
}

func (p *pass) answered(ctx context.Context, q domain.Question) block {
	return block{Kind: "quote", Credit: redact.StoredText(p.person(ctx, q.AnsweredBy)), Text: redact.StoredText(q.Answer)}
}

// waiting reports whether an incident is over, with the questions that a text about it can answer.
func (s *Service) waiting(ctx context.Context, incident string) (over bool, list []domain.Question, err error) {
	i, err := s.DB.Incident(ctx, incident)
	if err != nil || i.Status.Open() {
		return false, nil, err
	}
	list, err = s.DB.IncidentQuestions(ctx, incident)
	return true, slices.DeleteFunc(list, func(q domain.Question) bool { return !q.Quiet || q.Status != domain.QuestionOpen }), err
}
