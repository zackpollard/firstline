package statuspage

import (
	"context"
	"encoding/json"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	jsonName = "status.json"
	// jsonVersion changes only when something is removed or means something else.
	// docs/status-json.md describes the format.
	jsonVersion = 1
)

type statusJSON struct {
	Version     int               `json:"version"`
	AsOf        string            `json:"asOf"`
	Page        pageJSON          `json:"page"`
	Status      string            `json:"status"`
	Headline    string            `json:"headline"`
	Components  []componentJSON   `json:"components"`
	Incidents   []incidentJSON    `json:"incidents"`
	Maintenance []maintenanceJSON `json:"maintenance"`
}

type pageJSON struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type componentJSON struct {
	ID          string      `json:"id"`
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Group       *string     `json:"group"`
	Status      string      `json:"status"`
	Since       string      `json:"since"`
	Uptime      *uptimeJSON `json:"uptime"`
}

type uptimeJSON struct {
	Days    int      `json:"days"`
	Percent *float64 `json:"percent"`
}

type incidentJSON struct {
	Number     int64        `json:"number"`
	URL        string       `json:"url"`
	Title      string       `json:"title"`
	Status     string       `json:"status"`
	OpenedAt   string       `json:"openedAt"`
	Components []string     `json:"components"`
	Updates    []updateJSON `json:"updates"`
}

type maintenanceJSON struct {
	ID          string       `json:"id"`
	URL         string       `json:"url"`
	Title       string       `json:"title"`
	Description string       `json:"description"`
	Status      string       `json:"status"`
	StartsAt    string       `json:"startsAt"`
	EndsAt      string       `json:"endsAt"`
	Components  []string     `json:"components"`
	Updates     []updateJSON `json:"updates"`
}

type updateJSON struct {
	Status string  `json:"status"`
	Body   string  `json:"body"`
	At     string  `json:"at"`
	Edited *string `json:"editedAt"`
}

func (s *Service) jsonContent(ctx context.Context, b base) (content, error) {
	signal, front, err := s.front(ctx, b)
	if err != nil {
		return content{}, err
	}
	doc := statusJSON{
		Version: jsonVersion, AsOf: b.moment(b.now).ISO, Page: pageJSON{Title: b.site.Title, URL: s.absolute("")},
		Status: signal.State, Headline: signal.Headline,
		Components: []componentJSON{}, Incidents: []incidentJSON{}, Maintenance: []maintenanceJSON{},
	}
	if signal.State == stateNone {
		doc.Status = string(domain.StatusOperational)
	}
	for _, g := range front.Groups {
		for _, c := range g.Components {
			doc.Components = append(doc.Components, newComponentJSON(g.Name, c))
		}
	}
	for _, v := range front.Incidents {
		doc.Incidents = append(doc.Incidents, incidentJSON{
			Number: v.Number, URL: s.absolute(v.Page), Title: v.Title, Status: v.Status,
			OpenedAt: v.Opened.ISO, Components: orEmpty(v.Affects), Updates: newUpdatesJSON(v.Updates),
		})
	}
	for _, v := range front.Maintenance {
		doc.Maintenance = append(doc.Maintenance, maintenanceJSON{
			ID: v.ID, URL: s.absolute(v.Page), Title: v.Title, Description: v.Markdown, Status: v.Status,
			StartsAt: v.Starts.ISO, EndsAt: v.Ends.ISO, Components: orEmpty(v.Affects), Updates: newUpdatesJSON(v.Updates),
		})
	}
	body, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return content{}, err
	}
	return fixed("application/json; charset=utf-8", body), nil
}

func newComponentJSON(group string, c componentView) componentJSON {
	out := componentJSON{ID: c.ID, Name: c.Name, Description: c.Description, Status: c.State, Since: c.Since.ISO}
	if group != "" {
		out.Group = &group
	}
	if c.Uptime != nil {
		out.Uptime = &uptimeJSON{Days: c.Uptime.Days, Percent: c.Uptime.Percent}
	}
	return out
}

func newUpdatesJSON(updates []updateView) []updateJSON {
	out := []updateJSON{}
	for _, u := range updates {
		v := updateJSON{Status: u.Status, Body: u.Markdown, At: u.At.ISO}
		if u.Edited != nil {
			v.Edited = &u.Edited.ISO
		}
		out = append(out, v)
	}
	return out
}

func orEmpty(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}
