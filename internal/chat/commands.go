package chat

import (
	"cmp"
	"context"
	"errors"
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

// help lists the commands the way people write them in that app.
func (r room) help() string {
	before := cmp.Or(r.app.Features().Command, "/")
	var lines []string
	for _, c := range channels.Commands {
		if c.Name != "help" {
			lines = append(lines, before+c.Name+"  "+c.Description)
		}
	}
	return strings.Join(append(lines, "Reply to a card to talk to the responder."), "\n")
}

func (s *Service) command(ctx context.Context, name string, r room) (post, error) {
	p := post{Kind: "notice"}
	var err error
	switch name {
	case "status":
		err = s.showHealth(ctx, &p, r)
	case "incidents":
		_, err = s.showIncidents(ctx, &p, r)
	case "responder":
		err = s.showResponder(ctx, &p)
	case "oncall":
		err = s.showOnCall(ctx, &p)
	default:
		p.Text = r.help()
	}
	return p, err
}

func addFact(p *post, label, value string, at time.Time) {
	p.Facts = append(p.Facts, fact{Label: redact.StoredText(label), Value: redact.StoredText(value), At: at})
}

// showIncidents lists the open ones, each with a button to its topic or else to the console.
func (s *Service) showIncidents(ctx context.Context, p *post, r room) (int, error) {
	list, err := s.DB.Incidents(ctx, store.IncidentFilter{Open: true, Limit: 100})
	if err != nil {
		return 0, err
	}
	topics, err := s.DB.ChatTopics(ctx, r.ID, r.rev)
	if err != nil {
		return 0, err
	}
	switch len(list) {
	case 0:
		p.Title = "No open incidents."
	case 1:
		p.Title = "One open incident"
	default:
		p.Title = strconv.Itoa(len(list)) + " open incidents"
	}
	for n, i := range list {
		addFact(p, titleOf(i), words.Label("incidentStatus", string(i.Status))+" since", i.ActiveSince)
		if s.URL != nil {
			p.Buttons = append(p.Buttons, button{Label: redact.StoredText(titleOf(i)), URL: s.URL.JoinPath("app", "incidents", fmt.Sprint(i.Number)).String(), Thread: topics[i.ID], Row: n})
		}
	}
	return len(list), nil
}

// showHealth says first whether all is well.
func (s *Service) showHealth(ctx context.Context, p *post, r room) error {
	open, err := s.showIncidents(ctx, p, r)
	if err != nil {
		return err
	}
	components, err := s.DB.Components(ctx)
	if err != nil {
		return err
	}
	well := true
	for _, c := range components {
		if c.Status != domain.StatusOperational {
			addFact(p, c.Name, words.Label("componentStatus", string(c.Status)), time.Time{})
			well = well && c.Status == domain.StatusMaintenance
		}
	}
	switch {
	case open == 0 && well:
		p.Title = "All is well."
	case open == 0:
		p.Title = "Some services need attention."
	}
	windows, err := s.DB.Maintenances(ctx, 50, domain.MaintenanceActive)
	if err != nil {
		return err
	}
	for _, w := range windows {
		addFact(p, "Maintenance", w.Title+" until", w.EndsAt)
	}
	last, err := s.DB.Incidents(ctx, store.IncidentFilter{Resolved: true, Limit: 1})
	if err != nil {
		return err
	}
	for _, i := range last {
		addFact(p, "Last incident", titleOf(i)+", opened", i.OpenedAt)
	}
	return nil
}

func (s *Service) showResponder(ctx context.Context, p *post) error {
	if !s.Ready(ctx) {
		p.Text = "The responder is off."
		return nil
	}
	p.Title = "The responder is on."
	runs, err := s.DB.LiveRuns(ctx)
	if err != nil {
		return err
	}
	for _, v := range runs {
		i, err := s.DB.Incident(ctx, v.IncidentID)
		if errors.Is(err, domain.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		addFact(p, titleOf(i), words.Label("runStatus", string(v.Status))+", started", v.CreatedAt)
	}
	if len(p.Facts) == 0 {
		p.Text = "It has nothing to do."
	}
	return nil
}

func (s *Service) showOnCall(ctx context.Context, p *post) error {
	policies, err := s.Paging.Now(ctx)
	if err != nil {
		return err
	}
	named, err := s.DB.EscalationPolicies(ctx)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, v := range named {
		names[v.ID] = v.Name
	}
	for _, policy := range policies {
		listed := map[string]bool{} // later steps can have the same people again
		for _, step := range policy.Steps {
			for _, who := range step.People {
				if !who.InHours || listed[who.UserID] {
					continue
				}
				listed[who.UserID] = true
				value, until := "On call", time.Time{}
				if name := names[policy.PolicyID]; len(policies) > 1 && name != "" {
					value += " for " + name
				}
				if who.ViaRotaID != nil {
					if until, err = s.Paging.ShiftEnd(ctx, *who.ViaRotaID); err != nil {
						return err
					}
				}
				if !until.IsZero() {
					value += " until"
				}
				addFact(p, s.person(ctx, who.UserID), value, until)
			}
		}
	}
	if len(p.Facts) == 0 {
		p.Text = "Nobody is on call."
	}
	return nil
}
