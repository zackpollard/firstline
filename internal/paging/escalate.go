package paging

import (
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func firstStep(p domain.Page) int {
	if p.LeadUserID != nil {
		return -1
	}
	return 0
}

func restart(p *domain.Page, policy domain.EscalationPolicy) {
	p.Step = firstStep(*p)
	p.RoundsLeft = policy.Repeat
	p.Status = domain.PageActive
	p.NextAt = nil
	p.Urgency = domain.UrgencyUrgent
	p.Round++
}

func anyInHours(steps []core.OnCallStep) bool {
	return slices.ContainsFunc(steps, func(s core.OnCallStep) bool {
		return slices.ContainsFunc(s.People, func(p core.OnCallPerson) bool { return p.InHours })
	})
}

func anyone(pages func(int) []domain.PageDelivery, from, to int) bool {
	for step := from; step < to; step++ {
		if len(pages(step)) > 0 {
			return true
		}
	}
	return false
}

// silentSince is when a device should have said that the current step's page arrived. It's zero
// unless one that usually says so was sent the page, and nothing at all has said so. Whatever is
// still being tried can reach the same person, so that has its time first.
func silentSince(p domain.Page) (by time.Time) {
	for _, d := range p.Deliveries {
		if d.Round != p.Round || d.Step != p.Step {
			continue
		}
		if d.ArrivedAt != nil || d.Status == domain.DeliveryPending || d.Status == domain.DeliverySending {
			return time.Time{}
		}
		if d.ArriveBy != nil && d.ArriveBy.After(by) {
			by = *d.ArriveBy
		}
	}
	return by
}

// A step with deliveries is frozen, even when a rota changes underneath it.
// A future NextAt without deliveries is the pause after a failed round.
func escalate(p domain.Page, policy domain.EscalationPolicy, r roster, now time.Time) (domain.Page, []domain.PageDelivery) {
	if !p.Status.Live() {
		return p, nil
	}
	first := firstStep(p)
	// Deleting a lead clears lead_user_id even while the page is at step -1.
	if p.Step < first {
		p.Step, p.NextAt = first, nil
	}
	call := r.onCall(policy, p.LeadUserID, now)
	urgent := p.Urgency == domain.UrgencyUrgent
	// pages is what a step sends now, to everybody it reaches.
	pages := func(step int) (queue []domain.PageDelivery) {
		for _, person := range call.Steps[step-first].People {
			if !urgent && !person.InHours {
				continue
			}
			for _, c := range r.channels[person.UserID] {
				if c.UrgentOnly && !urgent {
					continue
				}
				queue = append(queue, domain.PageDelivery{PageID: p.ID, UserID: person.UserID, ChannelID: &c.ID, ChannelKind: c.Kind, Step: step, Round: p.Round, CreatedAt: now, Status: domain.DeliveryPending, NextAttemptAt: &now})
			}
		}
		return queue
	}
	// Every channel gets one try, but retrying a slow one must not keep the next person
	// from hearing. This is the page to go back to if it turns out nobody is next.
	var retrying *domain.Page
	sentRound := false
	for _, d := range p.Deliveries {
		if d.Round == p.Round && d.SentAt != nil {
			sentRound = true
		}
	}
	for {
		if p.Step >= len(policy.Steps) {
			if sentRound {
				p.RoundsLeft--
				if p.RoundsLeft <= 0 {
					if retrying != nil {
						return *retrying, nil
					}
					p.Status, p.NextAt, p.EndedAt = domain.PageExhausted, nil, &now
					p.Step = len(policy.Steps) - 1
					return p, nil
				}
			}
			p.Step, p.Round = first, p.Round+1
			if !sentRound {
				if retrying != nil {
					return *retrying, nil
				}
				retry := now.Add(2 * time.Minute)
				p.NextAt = &retry
				return p, nil
			}
			sentRound = false
		}
		var started, pending, untried bool
		var sent time.Time
		for _, d := range p.Deliveries {
			if d.Round != p.Round || d.Step != p.Step {
				continue
			}
			started = true
			if d.SentAt != nil {
				sent = earlier(sent, *d.SentAt)
			}
			if d.Status == domain.DeliveryPending || d.Status == domain.DeliverySending {
				pending = true
				untried = untried || d.Attempts == 0
			}
		}
		if started {
			if !sent.IsZero() {
				wait := policy.Steps[max(p.Step, 0)].WaitMinutes
				due := sent.Add(time.Duration(wait) * time.Minute)
				if p.NextAt != nil {
					due = *p.NextAt
				}
				// A repeat never comes early. The rounds would be used up, and it would end sooner.
				if by := silentSince(p); !by.IsZero() && by.Before(due) && anyone(pages, p.Step+1, len(policy.Steps)) {
					due = by
				}
				if now.Before(due) {
					p.NextAt = &due
					return p, nil
				}
			}
			p.NextAt = nil
			if pending && (sent.IsZero() || untried) {
				return p, nil
			}
			if pending {
				stay := p
				retrying = &stay
			}
			p.Step++
			continue
		}
		if p.Status == domain.PageActive && p.NextAt != nil && now.Before(*p.NextAt) {
			return p, nil
		}
		if !urgent && call.HeldUntil != nil {
			if retrying != nil {
				return *retrying, nil
			}
			p.Status, p.NextAt = domain.PageHeld, call.HeldUntil
			return p, nil
		}
		if p.Status == domain.PageHeld && p.Step != first && !anyInHours(call.Steps[p.Step-first:]) {
			// The hold began partway through a round, and only people from its earlier
			// steps are back. Finishing the round would tell nobody.
			p.Step, p.Round = first, p.Round+1
			sentRound = false
		}
		p.Status, p.NextAt = domain.PageActive, nil
		queue := pages(p.Step)
		if len(queue) > 0 {
			return p, queue
		}
		p.Step++
	}
}
