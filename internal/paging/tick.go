package paging

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	now := s.d.Clock.Now()
	cfg, err := s.d.Settings.Settings(ctx)
	if err != nil {
		return time.Time{}, err
	}
	ready := s.d.ResponderReady != nil && s.d.ResponderReady(ctx)
	ids, err := s.d.Store.PagingIncidents(ctx)
	if err != nil {
		return time.Time{}, err
	}
	r, err := s.roster(ctx, now)
	if err != nil {
		return time.Time{}, err
	}
	var next time.Time
	var problems []error
	for _, incidentID := range ids {
		err = s.d.Store.Tx(ctx, func(ctx context.Context) error {
			i, err := s.d.Store.LockPagingIncident(ctx, incidentID)
			if err != nil {
				return err
			}
			covered := false
			if cfg.Paging.OnOpenSeverity == "auto" && i.Status.Open() && i.Severity == domain.SeverityMajor {
				var until time.Time
				covered, until, err = s.d.Store.ResponderCoverage(ctx, i, cfg.Responder, ready)
				next = earlier(next, until)
				if err != nil {
					return err
				}
			}
			due, err := s.reconcile(ctx, i, r, cfg.Paging, covered, s.moment(i))
			next = earlier(next, due)
			return err
		})
		if err != nil {
			problems = append(problems, err)
		}
	}
	due, err := s.effects(ctx)
	return earlier(next, due), errors.Join(append(problems, err)...)
}

func (s *Service) reconcile(ctx context.Context, i domain.Incident, r roster, cfg domain.PagingSettings, covered bool, now time.Time) (time.Time, error) {
	pages, err := s.d.Store.PagingHistory(ctx, i.ID, i.ActiveSince)
	if err != nil {
		return time.Time{}, err
	}
	// Only the newest page can be waiting for an answer.
	var p domain.Page
	if len(pages) > 0 {
		p = pages[0]
	}
	reason, err := s.cancellationReason(ctx, i, p)
	if err != nil {
		return time.Time{}, err
	}
	if reason != "" {
		if err = s.cancel(ctx, p, reason); err != nil {
			return time.Time{}, err
		}
		p.Status = domain.PageCancelled
	}
	if !i.Status.Open() {
		return time.Time{}, nil
	}
	// Another replica may have created both the policy and the page after
	// this tick read the roster. Never advance that page on the admin fallback.
	if p.Status.Live() && p.PolicyID != nil && r.policy(p.PolicyID).ID == "" {
		r, err = s.roster(ctx, now)
		if err != nil {
			return time.Time{}, err
		}
	}
	active, err := s.d.Store.LastPagingActivity(ctx, i.ID)
	if err != nil {
		return time.Time{}, err
	}
	told := pages
	if len(i.MergedFrom) > 0 {
		prior, err := s.d.Store.MergedAcknowledgements(ctx, i)
		if err != nil {
			return time.Time{}, err
		}
		told = append(told, prior...)
	}
	reasons, next := automatic(i, told, cfg, covered, active, now)
	remind, due, err := s.reminders(ctx, i, pages, time.Duration(cfg.RemindMinutes)*time.Minute, now)
	if err != nil {
		return next, err
	}
	next = earlier(next, due)
	ask, due, err := s.look(ctx, i, cfg, now)
	if err != nil {
		return next, err
	}
	next = earlier(next, due)
	for _, reason := range remind {
		if reason.Kind == domain.ReasonUnresolved && slices.ContainsFunc(reasons, func(v domain.PageReason) bool { return v.Kind == reason.Kind }) {
			continue
		}
		reasons = append(reasons, reason)
	}
	retry := false
	if p.Status == domain.PageExhausted {
		due = p.EndedAt.Add(30 * time.Minute)
		if now.Before(due) {
			next = earlier(next, due)
		} else {
			retry = true
		}
	}
	if !p.Status.Live() && len(reasons) == 0 && !retry && !ask {
		return next, nil
	}
	urgent, err := s.urgent(ctx, i, cfg)
	if err != nil {
		return next, err
	}
	urgentReminder := slices.ContainsFunc(remind, func(r domain.PageReason) bool { return r.Kind == domain.ReasonUnresolved })
	urgent = urgent || urgentReminder
	if len(reasons) > 0 || retry || ask || urgent && p.Urgency != domain.UrgencyUrgent {
		fresh := len(reasons) == 0 && !retry && (!urgent || p.Urgency == domain.UrgencyUrgent)
		questions, err := s.take(ctx, i, now)
		if err != nil {
			return next, err
		}
		if len(i.MergedFrom) > 0 && slices.ContainsFunc(reasons, func(r domain.PageReason) bool { return r.Kind == domain.ReasonSeverity }) {
			// The merge may have brought it, and ended the page that said so.
			if err = s.replace(ctx, i); err != nil {
				return next, err
			}
		}
		reasons = append(reasons, questions...)
		var held bool
		p, held, err = s.raise(ctx, i, r, reasons, urgent, fresh, now)
		if err != nil {
			return next, err
		}
		if retry {
			reasons = p.Reasons
		}
		if len(reasons) > 0 {
			if err = s.note(ctx, domain.System, p, "Someone is needed", reasonText(reasons)); err != nil {
				return next, err
			}
		}
		if held {
			if err = s.heldNote(ctx, p, r); err != nil {
				return next, err
			}
		}
	}
	due, err = s.advance(ctx, p, r, now)
	return earlier(next, due), err
}

func (s *Service) advance(ctx context.Context, p domain.Page, r roster, now time.Time) (time.Time, error) {
	var err error
	p.Deliveries, err = s.d.Store.PagingRound(ctx, p)
	if err != nil {
		return time.Time{}, err
	}
	from := p
	var due time.Time
	if holdsBack(p, p.Deliveries) {
		var ok bool
		if ok, due, err = s.asks(ctx, p, r, now); err != nil {
			return due, err
		}
		if !ok {
			from.NextAt = nil
		}
	}
	updated, queue := escalate(from, r.policy(p.PolicyID), r, now)
	if updated.NextAt != nil {
		due = earlier(due, *updated.NextAt)
	}
	if len(queue) == 0 && updated.Status == p.Status && updated.Step == p.Step && updated.Round == p.Round && sameTime(p.NextAt, updated.NextAt) {
		return due, nil
	}
	if p.Status == domain.PageActive && p.NextAt == nil && len(p.Deliveries) > 0 {
		if err = s.sentNote(ctx, p); err != nil {
			return due, err
		}
	}
	updated.UpdatedAt = now
	if err = s.d.Store.SavePage(ctx, p, updated); err != nil {
		return due, err
	}
	if updated.Step != p.Step || updated.Round != p.Round {
		// Whatever the step left behind is still being retried, and can't be claimed now.
		if err = s.d.Store.StopPageDeliveries(ctx, updated); err != nil {
			return due, err
		}
		if err = s.silentNote(ctx, p, r, now); err != nil {
			return due, err
		}
	}
	for _, d := range queue {
		d.ID = id.New("dlv")
		d.AckHash = id.Hash(s.token(d.ID))
		if err = s.d.Store.QueuePageDelivery(ctx, d); err != nil {
			return due, err
		}
	}
	if updated.Status == domain.PageActive && updated.Round != p.Round && len(queue) == 0 {
		if err = s.unreachableNote(ctx, updated, len(p.Deliveries) > 0); err != nil {
			return due, err
		}
	}
	switch updated.Status {
	case domain.PageHeld:
		if err = s.heldNote(ctx, updated, r); err != nil {
			return due, err
		}
	case domain.PageExhausted:
		due = now.Add(30 * time.Minute)
		if err = s.note(ctx, domain.System, updated, "Nobody answered", "Firstline will try again in 30 minutes if the incident stays open."); err != nil {
			return due, err
		}
	}
	return due, s.changed(ctx, updated)
}

func sameTime(a, b *time.Time) bool {
	return a == b || a != nil && b != nil && a.Equal(*b)
}
