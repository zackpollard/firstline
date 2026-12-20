package status

import (
	"context"
	"math"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

func (s *Service) Uptime(ctx context.Context, days int, componentIDs ...string) ([]domain.Uptime, error) {
	if days < 1 || days > 365 {
		return nil, domain.Invalid("days", "must be between 1 and 365")
	}
	settings, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(settings.StatusPage.Timezone)
	if err != nil {
		return nil, err
	}
	now := s.d.Clock.Now()
	year, month, day := now.In(loc).Date()
	first := time.Date(year, month, day-days+1, 0, 0, 0, 0, loc)
	components, err := s.d.Store.Components(ctx)
	if err != nil {
		return nil, err
	}
	created := map[string]time.Time{}
	for _, c := range components {
		created[c.ID] = c.CreatedAt
	}
	if len(componentIDs) == 0 {
		for _, c := range components {
			componentIDs = append(componentIDs, c.ID)
		}
	}
	for _, id := range componentIDs {
		if _, ok := created[id]; !ok {
			return nil, domain.ErrNotFound
		}
	}
	intervals, err := s.d.Store.StatusIntervals(ctx, first, now, componentIDs...)
	if err != nil {
		return nil, err
	}
	touched, err := s.incidentHistory(ctx, first, now, componentIDs)
	if err != nil {
		return nil, err
	}
	history := map[string][]domain.StatusInterval{}
	for _, v := range intervals {
		history[v.ComponentID] = append(history[v.ComponentID], v)
	}
	boundaries := make([]time.Time, days+1)
	for n := range days {
		boundaries[n] = first.AddDate(0, 0, n)
	}
	boundaries[days] = now
	out := make([]domain.Uptime, 0, len(componentIDs))
	for _, id := range componentIDs {
		u := componentUptime(created[id], boundaries, history[id], touched[id])
		u.ComponentID = id
		out = append(out, u)
	}
	return out, nil
}

func componentUptime(created time.Time, boundaries []time.Time, intervals []domain.StatusInterval, incidents []store.ComponentIncident) domain.Uptime {
	u := domain.Uptime{Days: make([]domain.DayUptime, len(boundaries)-1)}
	var outage, window time.Duration
	for n := range u.Days {
		start, end := boundaries[n], boundaries[n+1]
		bar := &u.Days[n]
		bar.Date, bar.Worst = start.Format(time.DateOnly), domain.StatusOperational
		if start.Before(created) {
			start = created
		}
		if !start.Before(end) {
			continue
		}
		bar.HasData = true
		window += end.Sub(start)
		var down, slow time.Duration
		// Intervals are ordered and disjoint. Drop them once they can no longer touch a bar.
		for len(intervals) > 0 && intervals[0].EndedAt != nil && !intervals[0].EndedAt.After(start) {
			intervals = intervals[1:]
		}
		for _, v := range intervals {
			if !v.StartedAt.Before(end) {
				break
			}
			duration := overlap(start, end, v.StartedAt, v.EndedAt)
			if duration <= 0 {
				continue
			}
			bar.Worst = domain.WorstStatus(bar.Worst, v.Status)
			switch v.Status {
			case domain.StatusOutage:
				down += duration
			case domain.StatusDegraded:
				slow += duration
			case domain.StatusMaintenance:
				window -= duration
			}
		}
		outage += down
		bar.OutageSeconds = int64(down / time.Second)
		bar.DegradedSecs = int64(slow / time.Second)
		bar.IncidentNumber = incidentNumbers(incidents, start, end, n == len(u.Days)-1)
	}
	if window > 0 {
		percent := math.Round(100000*float64(window-outage)/float64(window)) / 1000
		if outage > 0 {
			percent = min(percent, 99.999)
		}
		u.Percent = &percent
	}
	return u
}

func incidentNumbers(incidents []store.ComponentIncident, start, end time.Time, today bool) []int64 {
	var numbers []int64
	for _, v := range incidents {
		if len(numbers) > 0 && numbers[len(numbers)-1] == v.Number {
			continue
		}
		justOpened := today && v.AddedAt.Equal(end) && v.EndedAt == nil
		if justOpened || overlap(start, end, v.AddedAt, v.EndedAt) > 0 {
			numbers = append(numbers, v.Number)
		}
	}
	return numbers
}

func overlap(start, end, from time.Time, to *time.Time) time.Duration {
	if from.After(start) {
		start = from
	}
	if to != nil && to.Before(end) {
		end = *to
	}
	return end.Sub(start)
}
