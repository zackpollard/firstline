package chat

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

func elapsed(d time.Duration) string {
	if d < time.Minute {
		return "less than a minute"
	}
	minutes := int(d.Round(time.Minute) / time.Minute)
	if minutes == 1 {
		return "one minute"
	}
	if minutes < 60 {
		return fmt.Sprintf("%d minutes", minutes)
	}
	return fmt.Sprintf("%dh %02dm", minutes/60, minutes%60)
}

func mergedInto(number int64) string { return fmt.Sprintf("Merged into #%d", number) }

func (s *Service) merged(number int64) post {
	v := post{Text: mergedInto(number)}
	if s.URL != nil {
		v.Link = s.console(number)
	}
	return v
}

// overview is the card: the incident as it is now. The owner's notes for app reports come back
// apart, with their place in the body, so a card that's too long can go without them.
func (p *pass) overview(ctx context.Context) (v post, notes []block, at int) {
	i := p.incident
	if i.MergedInto != nil {
		v = p.merged(i.MergedInto.Number)
		v.Kind, v.Title = "card", titleOf(i)
		return v, nil, 0
	}
	v = post{Kind: "card", Title: titleOf(i), State: channels.State{Severity: string(i.Severity), Status: string(i.Status)}}
	if i.ResolvedAt != nil {
		v.State.Description = "Resolved after " + elapsed(i.ResolvedAt.Sub(i.OpenedAt))
		v.Body = append(lead(i.Summary, "Rest of the summary"), lead(i.Postmortem, "Rest of the postmortem")...)
		return v, nil, 0
	}
	v.Since = i.ActiveSince
	v.State.Description = words.Label("severity", string(i.Severity)) + ", " + strings.ToLower(words.Label("incidentStatus", string(i.Status)))
	if i.Status == domain.IncidentInvestigating {
		v.State.Description = words.Label("severity", string(i.Severity)) + ", being investigated"
	}
	v.Facts = []fact{{Label: "Affected", Value: redact.StoredText(p.affected(ctx))}, {Label: "Responder", Value: p.responder(ctx)}, {Label: "Who has it", Value: redact.StoredText(p.owner(ctx))}}
	v.Body = lead(i.Summary, "Rest of the summary")
	wrong, notes, only := p.ownChecks(ctx)
	if only {
		v.Facts = v.Facts[1:]
	}
	if len(v.Body) == 0 {
		v.Body = wrong
	}
	at = len(v.Body)
	v.Body = append(v.Body, p.recent(ctx)...)
	v.Buttons = []button{action("Take over", "take")}
	if i.OwnerKind == domain.OwnerUser {
		v.Buttons = []button{action("Hand back", "handback")}
	}
	v.Buttons = append(v.Buttons, action("Resolve", "resolve"), action("Timeline", "timeline"), action("Last output", "output"))
	return v, notes, at
}

func (p *pass) affected(ctx context.Context) string {
	var names []string
	for _, v := range p.incident.Components {
		if c, err := p.DB.Component(ctx, v.ComponentID); err == nil {
			names = append(names, c.Name)
		}
	}
	if len(names) == 0 {
		return "Still checking"
	}
	return strings.Join(names, ", ")
}

// ownChecks says what's wrong with the incident's checks and what the owner wrote for an app
// report's problems. A problem says who said it and brings its owner's note whenever it fires,
// with or without a component; the other checks are listed only when the incident is about what
// Firstline checks by itself, as before. only reports that condition, for the Affected fact. With
// notes of several reports, each says whose it is.
func (p *pass) ownChecks(ctx context.Context) (wrong, notes []block, only bool) {
	checks, err := p.DB.Checks(ctx, store.CheckFilter{IncidentID: p.incident.ID})
	if err != nil || len(checks) == 0 {
		return nil, nil, false
	}
	only = len(p.incident.Components) == 0
	for _, c := range checks {
		if !c.Derived() {
			only = false
			break
		}
	}
	var noted []domain.Monitor
	seen := map[string]bool{}
	for _, c := range checks {
		if !c.Counts() {
			continue
		}
		if _, isProblem := c.ProblemMonitorID(); isProblem {
			mon, _, err := p.DB.AppReportOfCheck(ctx, c)
			if err != nil {
				return nil, nil, false
			}
			text := c.Name // the report's name and the problem's text, as the check was named
			if mon != nil {
				text = redact.Secrets(mon.Name) + domain.NameSeparator + c.Summary
				if !seen[mon.ID] {
					seen[mon.ID] = true
					if strings.TrimSpace(mon.Config.Help) != "" {
						noted = append(noted, *mon)
					}
				}
			}
			wrong = append(wrong, block{Text: redact.StoredText(text)})
			continue
		}
		if !only {
			continue
		}
		text := c.Summary
		if len(checks) > 1 {
			text = c.Name + ": " + text
		}
		wrong = append(wrong, block{Text: redact.StoredText(text)})
	}
	if len(wrong) > 3 {
		wrong = append(wrong[:3:3], block{Kind: "fold", Summary: fmt.Sprintf("%d more", len(wrong)-3), Children: wrong[3:]})
	}
	for _, m := range noted {
		report := ""
		if len(seen) > 1 {
			report = m.Name
		}
		notes = append(notes, block{Text: redact.StoredText(channels.WhatToDo(report, m.Config.Help))})
	}
	return wrong, notes, only
}

func (p *pass) responder(ctx context.Context) string {
	if !p.Ready(ctx) {
		return "Off"
	}
	if !p.room.app.Features().Edit {
		return "On" // what it does right now would be a new card each time
	}
	if doing := p.activity(ctx); doing != "" {
		return doing
	}
	if run, err := p.DB.LiveRun(ctx, p.incident.ID); err == nil {
		return words.Label("runStatus", string(run.Status))
	}
	return "Waiting"
}

func (p *pass) owner(ctx context.Context) string {
	switch p.incident.OwnerKind {
	case domain.OwnerUser:
		return p.person(ctx, p.incident.OwnerID)
	case domain.OwnerAgent:
		return "Responder"
	}
	return "Nobody yet"
}

func (p *pass) recent(ctx context.Context) []block {
	if !p.room.app.Features().Edit {
		return nil
	}
	entries, err := p.DB.RecentTimeline(ctx, p.incident.ID, 4)
	if err != nil || len(entries) == 0 {
		return nil
	}
	return []block{{Kind: "fold", Summary: "Recent steps", Children: []block{{Kind: "list", Children: p.steps(ctx, entries, p.calls)}}}}
}

// questions shows what the responder asks, and then the answer.
func (p *pass) questions(ctx context.Context) error {
	list, err := p.DB.IncidentQuestions(ctx, p.incident.ID)
	if err != nil {
		return err
	}
	for _, q := range list {
		item := "question:" + q.ID
		open := p.incident.Status.Open()
		waits := q.Status == domain.QuestionOpen && (open || q.Quiet) && p.responds
		if (!waits || !open) && p.posted[item].Message == "" { // the card has what's asked after the end
			continue
		}
		if q.PageAt != nil && p.posted[item].Message == "" {
			continue // it's asked once somebody should hear it, if it still matters then
		}
		v := about(p.place(post{Kind: "question", Body: formatted(q.Body).Body}), p.incident)
		switch {
		case waits:
			if q.Quiet {
				v.Body = append(v.Body, block{Text: "This can wait until you have time."})
			}
			p.offer(&v, q, "")
			if !p.room.app.Features().Buttons {
				v.Body = append(v.Body, block{Text: "Reply with your answer."})
			}
		case q.AnsweredBy != "":
			v.Body = append(v.Body, p.answered(ctx, q))
		case p.incident.MergedInto != nil:
			v.Body = append(v.Body, block{Text: "Not needed any more. " + mergedInto(p.incident.MergedInto.Number) + "."})
		case q.IsNote(): // one that ended with its incident still holds
			back, err := p.DB.TookBack(ctx, q)
			if err != nil {
				return err
			}
			if back {
				v.Body = append(v.Body, block{Text: "Not needed any more."})
			}
		default:
			v.Body = append(v.Body, block{Text: "Not needed any more."})
		}
		if err := p.ask(ctx, item, q.ID, v); err != nil {
			return err
		}
	}
	return nil
}

// offer adds the choices of a question. A label has no room for a long one, and can't show one
// with a secret in it. So then the message lists them all, and the buttons have their numbers. The
// mark is the number of the question itself, if there are more on the same message.
func (p *pass) offer(v *post, q domain.Question, mark string) {
	listed := !p.room.app.Features().Buttons
	other, number := "Other answer", ""
	if len(q.Options) == 0 {
		other = "Answer"
	}
	if mark != "" {
		mark, number = mark+": ", mark+"."
	}
	row := 0
	if n := len(v.Buttons); n > 0 {
		row = v.Buttons[n-1].Row + 1
	}
	for _, option := range q.Options {
		listed = listed || channels.Characters(mark+option) > 60 || redact.Secrets(option) != option
	}
	for n, option := range q.Options {
		b := button{Label: mark + option, Value: fmt.Sprintf("answer %s %d", q.ID, n), Row: row + n}
		if n%2 == 1 && channels.Characters(option) <= 16 && channels.Characters(q.Options[n-1]) <= 16 {
			b.Row--
		}
		if listed {
			b.Label, b.Row = number+strconv.Itoa(n+1), row+n/4
			v.Body = append(v.Body, block{Text: b.Label + ". " + redact.StoredText(option)})
		}
		if redact.Secrets(option) == option {
			v.Buttons = append(v.Buttons, b)
		}
	}
	v.Buttons = append(v.Buttons, button{Label: mark + other, Value: "prompt " + q.ID, Row: row + len(q.Options), Asks: p.room.app.Features().Forms})
}
