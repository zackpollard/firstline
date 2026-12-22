package paging

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

// Take the first occurrence of a repeated shift boundary. If the clock
// skips the boundary, hand over as soon as it jumps forward.
func shiftAt(start time.Time, days int) time.Time {
	if days == 0 {
		return start
	}
	want := wall(start).AddDate(0, 0, days)
	at := want.Add(-24 * time.Hour)
	for {
		local := at.In(start.Location())
		_, end := local.ZoneBounds()
		candidate := at.Add(max(want.Sub(wall(local)), 0))
		if end.IsZero() || candidate.Before(end) {
			return candidate
		}
		at = end
	}
}

func onRota(r domain.Rota, overrides []domain.RotaOverride, at time.Time) string {
	member, _ := shift(r, overrides, at)
	return member
}

// Overrides arrive in start order. The latest start wins during overlap.
func shift(r domain.Rota, overrides []domain.RotaOverride, at time.Time) (string, time.Time) {
	var change time.Time
	for i := len(overrides) - 1; i >= 0; i-- {
		o := overrides[i]
		if o.RotaID != r.ID {
			continue
		}
		if at.Before(o.StartsAt) {
			change = o.StartsAt
			continue
		}
		if at.Before(o.EndsAt) {
			return o.UserID, earlier(change, o.EndsAt)
		}
	}
	if len(r.Members) == 0 || r.ShiftDays < 1 {
		return "", change
	}
	if at.Before(r.StartsAt) {
		return "", earlier(change, r.StartsAt)
	}
	loc, err := time.LoadLocation(r.Timezone)
	if err != nil {
		return "", change
	}
	start := r.StartsAt.In(loc)
	days := int(wall(at.In(loc)).Truncate(24*time.Hour).Sub(wall(start).Truncate(24*time.Hour)) / (24 * time.Hour))
	n := days / r.ShiftDays
	if at.Before(shiftAt(start, n*r.ShiftDays)) {
		n--
	}
	if n < 0 {
		return "", change
	}
	return r.Members[n%len(r.Members)], earlier(change, shiftAt(start, (n+1)*r.ShiftDays))
}

type roster struct {
	users     map[string]domain.User
	rotas     map[string]domain.Rota
	overrides []domain.RotaOverride
	channels  map[string][]domain.Channel
	policies  []domain.EscalationPolicy
	fallback  domain.EscalationPolicy
}

func (s *Service) roster(ctx context.Context, now time.Time) (roster, error) {
	r := roster{users: map[string]domain.User{}, rotas: map[string]domain.Rota{}, channels: map[string][]domain.Channel{}}
	users, err := s.d.Store.Users(ctx)
	if err != nil {
		return r, err
	}
	var ids []string
	step := domain.EscalationStep{WaitMinutes: 5}
	for _, u := range users {
		if u.Disabled {
			continue
		}
		r.users[u.ID] = u
		ids = append(ids, u.ID)
		if u.Role == domain.RoleAdmin {
			step.Targets = append(step.Targets, domain.PageTarget{Kind: "user", ID: u.ID})
		}
	}
	r.fallback = domain.EscalationPolicy{Steps: []domain.EscalationStep{step}, Repeat: 2, IsDefault: true}
	list, err := s.d.Store.Channels(ctx, ids...)
	if err != nil {
		return r, err
	}
	for _, c := range list {
		if c.Enabled {
			r.channels[c.UserID] = append(r.channels[c.UserID], c)
		}
	}
	rotas, err := s.d.Store.Rotas(ctx)
	if err != nil {
		return r, err
	}
	for _, v := range rotas {
		r.rotas[v.ID] = v
	}
	r.overrides, err = s.d.Store.RotaOverrides(ctx, now)
	if err != nil {
		return r, err
	}
	r.policies, err = s.d.Store.EscalationPolicies(ctx)
	return r, err
}

func (r roster) policy(id *string) domain.EscalationPolicy {
	for _, p := range r.policies {
		if id != nil && p.ID == *id && len(p.Steps) > 0 && p.Repeat > 0 {
			return p
		}
	}
	return r.fallback
}

func (r roster) people(targets []domain.PageTarget, at time.Time) []core.OnCallPerson {
	out := []core.OnCallPerson{}
	seen := map[string]bool{}
	for _, t := range targets {
		person := core.OnCallPerson{UserID: t.ID}
		if t.Kind == "rota" {
			person.UserID = onRota(r.rotas[t.ID], r.overrides, at)
			person.ViaRotaID = &t.ID
		}
		u, ok := r.users[person.UserID]
		if !ok || seen[u.ID] {
			continue
		}
		seen[u.ID] = true
		person.InHours, person.NextHours = hours(u, at)
		person.UrgentChannels = len(r.channels[u.ID])
		for _, ch := range r.channels[u.ID] {
			if !ch.UrgentOnly {
				person.Channels++
			}
		}
		out = append(out, person)
	}
	return out
}

func (r roster) onCall(p domain.EscalationPolicy, lead *string, at time.Time) core.OnCallNow {
	v := core.OnCallNow{PolicyID: p.ID}
	steps := p.Steps
	if lead != nil {
		steps = append([]domain.EscalationStep{{Targets: []domain.PageTarget{{Kind: "user", ID: *lead}}}}, steps...)
	}
	available, resting := false, false
	for _, step := range steps {
		people := r.people(step.Targets, at)
		v.Steps = append(v.Steps, core.OnCallStep{People: people})
		for _, p := range people {
			available = available || p.InHours
			resting = resting || p.NextHours != nil
		}
	}
	if available || !resting {
		return v
	}
	var next time.Time
	for _, step := range steps {
		for _, t := range step.Targets {
			next = earlier(next, r.back(t, at))
		}
	}
	if !next.IsZero() {
		v.HeldUntil = &next
	}
	return v
}

// back is when a target next has someone in hours. For a rota that's whoever is on
// call by then, not whoever is on call now.
func (r roster) back(t domain.PageTarget, at time.Time) time.Time {
	if t.Kind != "rota" {
		if user, ok := r.users[t.ID]; ok {
			if _, opens := hours(user, at); opens != nil {
				return *opens
			}
		}
		return time.Time{}
	}
	// The longest shift is 90 days, so this always looks past a handover.
	for when := at; when.Before(at.AddDate(0, 0, 100)); {
		uid, change := shift(r.rotas[t.ID], r.overrides, when)
		if user, ok := r.users[uid]; ok {
			in, opens := hours(user, when)
			if in {
				return when.UTC()
			}
			if opens != nil && (change.IsZero() || opens.Before(change)) {
				return *opens
			}
		}
		if !change.After(when) {
			break
		}
		when = change
	}
	return time.Time{}
}

func (s *Service) Now(ctx context.Context) ([]core.OnCallNow, error) {
	at := s.d.Clock.Now()
	r, err := s.roster(ctx, at)
	if err != nil {
		return nil, err
	}
	var result []core.OnCallNow
	if len(r.policies) == 0 || !r.policies[0].IsDefault {
		result = append(result, r.onCall(r.fallback, nil, at))
	}
	for _, p := range r.policies {
		result = append(result, r.onCall(p, nil, at))
	}
	return result, nil
}

// ShiftEnd includes the next override, just as Now does.
func (s *Service) ShiftEnd(ctx context.Context, rotaID string) (time.Time, error) {
	now := s.d.Clock.Now()
	r, err := s.d.Store.Rota(ctx, rotaID)
	if err != nil {
		return time.Time{}, err
	}
	overrides, err := s.d.Store.RotaOverrides(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	_, until := shift(r, overrides, now)
	return until, nil
}
