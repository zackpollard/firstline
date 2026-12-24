package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// A practice run is an incident that somebody staged. That's said on its timeline, in the data of a
// note or an answer: {"practice":true}. The last one counts, so a person can take it back. One that
// opens again may be real then, so each time that an incident was open has a word of its own.

// Practice is which of some incidents were practice runs, by ID.
type Practice map[string][]opening

// opening is a time that an incident was open, until the next one.
type opening struct {
	from   time.Time
	staged bool
}

// At reports whether what happened in an incident at a time belongs to a practice run.
func (p Practice) At(incidentID string, at time.Time) bool {
	for _, o := range slices.Backward(p[incidentID]) {
		if !o.from.After(at) {
			return o.staged
		}
	}
	return false
}

// Last reports whether an incident was one when it last opened.
func (p Practice) Last(incidentID string) bool {
	list := p[incidentID]
	return len(list) > 0 && list[len(list)-1].staged
}

// Whole reports whether an incident was never real.
func (p Practice) Whole(incidentID string) bool {
	return len(p[incidentID]) > 0 && !slices.ContainsFunc(p[incidentID], func(o opening) bool { return !o.staged })
}

func (s *Store) PracticeRuns(ctx context.Context, incidentIDs ...string) (Practice, error) {
	ids, args := in(incidentIDs)
	list, err := all(ctx, s, scanTimelineEntry, `SELECT `+timelineCols+` FROM timeline WHERE incident_id IN `+ids+`
		AND (kind = 'reopened' OR kind IN ('note', 'answer') AND data LIKE '%"practice":%') ORDER BY seq`, args...)
	if err != nil {
		return nil, err
	}
	runs := Practice{}
	for _, v := range list {
		if runs[v.IncidentID] == nil {
			runs[v.IncidentID] = []opening{{}}
		}
		openings := runs[v.IncidentID]
		if v.Kind == domain.TimelineReopened {
			runs[v.IncidentID] = append(openings, opening{from: v.CreatedAt})
			continue
		}
		var data struct{ Practice *bool }
		if json.Unmarshal(v.Data, &data) != nil || data.Practice == nil {
			continue
		}
		n := len(openings) - 1
		for n > 0 && openings[n].from.After(v.About()) {
			n--
		}
		openings[n].staged = *data.Practice
	}
	return runs, nil
}

// WhoSaid finds the signed-in person who wrote some words about an incident as it was since a time. What
// Firstline wrote about what they did isn't theirs, such as the terms of an approval.
func (s *Store) WhoSaid(ctx context.Context, incidentID, words string, since time.Time) (by domain.User, err error) {
	list, err := all(ctx, s, scanTimelineEntry, `SELECT `+timelineCols+` FROM timeline WHERE incident_id = ? AND created_at >= ? AND actor_kind = 'user'
		AND (kind IN ('message', 'answer', 'note', 'status', 'resolved', 'reopened', 'update') OR kind = 'approval' AND title LIKE 'Rejected %')
		ORDER BY seq DESC`, incidentID, ms(since))
	if err != nil {
		return by, err
	}
	for _, v := range list {
		if !v.About().Before(since) && domain.Quotes(redact.Secrets(v.Body), words) {
			by, err = s.User(ctx, v.Actor.ID)
			if errors.Is(err, domain.ErrNotFound) { // they said it before their account went
				return domain.User{ID: v.Actor.ID, Name: "Somebody whose account is gone"}, nil
			}
			by.Name = cmp.Or(by.Name, by.Email)
			return by, err
		}
	}
	return by, domain.ErrNotFound
}
