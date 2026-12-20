package paging

import (
	"context"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func ackSource(via string) string {
	switch via {
	case "console":
		return "from the console"
	case "the signed link":
		return "from the link on their phone"
	default:
		return "through " + via
	}
}

func reasonText(reasons []domain.PageReason) string {
	var lines []string
	for _, reason := range reasons {
		lines = append(lines, reason.Text)
	}
	return strings.Join(lines, "\n")
}

func (s *Service) heldNote(ctx context.Context, p domain.Page, r roster) error {
	when := *p.NextAt
	call := r.onCall(r.policy(p.PolicyID), p.LeadUserID, when)
	for _, step := range call.Steps {
		for _, person := range step.People {
			if person.InHours {
				if loc, err := time.LoadLocation(r.users[person.UserID].Timezone); err == nil {
					when = when.In(loc)
				}
				return s.note(ctx, domain.System, p, "Nobody is in hours until "+when.Format("15:04")+" "+when.Location().String()+", so this waits", when.Format("Monday, 2 January 2006"))
			}
		}
	}
	return s.note(ctx, domain.System, p, "Nobody is in hours, so this waits", when.Format(time.RFC3339))
}

// Record the step under the incident lock. Retries and an acknowledgement
// can each be the first to see the successful deliveries.
func (s *Service) sentNote(ctx context.Context, p domain.Page) error {
	data := map[string]any{"pageId": p.ID, "round": p.Round, "step": p.Step}
	rows, err := s.d.Store.PageRecipients(ctx, p, data)
	if err != nil || len(rows) == 0 {
		return err
	}
	var people []string
	for len(rows) > 0 {
		person := rows[0]
		var names []string
		for len(rows) > 0 && rows[0].UserID == person.UserID {
			names = append(names, domain.Visible(rows[0].Channel))
			rows = rows[1:]
		}
		people = append(people, domain.Visible(person.Name)+" ("+strings.Join(names, ", ")+")")
	}
	_, err = s.d.Incidents.Note(ctx, domain.System, p.IncidentID, core.TimelineNote{
		Kind: domain.TimelinePage, Title: "Paged " + strings.Join(people, ", "), Data: data,
	})
	return err
}
