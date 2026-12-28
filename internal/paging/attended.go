package paging

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// Whoever has just dealt with an incident gets what's asked next as a message of its own in their
// chat, with the buttons to answer it, and that one makes the sound. A page about it would only be
// one more message to acknowledge, so it holds back until they had time to answer.

const (
	// around is how long somebody counts as being there after they last did something.
	around = time.Hour
	// shown is how long a chat gets to ask, before somebody is paged after all.
	shown = 2 * time.Minute
	// patience is how long a page holds back at most. An approval expires an hour after it was asked
	// for, and others need time to answer too.
	patience = 30 * time.Minute
)

// asksOnly reports whether a chat shows all of the reasons by themselves, with a way to answer.
func asksOnly(reasons []domain.PageReason) bool {
	return len(reasons) > 0 && !slices.ContainsFunc(reasons, func(r domain.PageReason) bool {
		return r.Kind != domain.ReasonQuestion && r.Kind != domain.ReasonApproval
	})
}

// Heard is what a chat keeps beside a post that made its sound for whoever was there. A post without
// one can't tell anybody.
func Heard(ref string) string { return "heard:" + ref }

// holdsBack reports whether nobody was sent a page yet, because somebody is asked in their chat first.
// After a round that reached nobody a page waits too, but not in its first round.
func holdsBack(p domain.Page, sent []domain.PageDelivery) bool {
	return p.Status == domain.PageActive && p.Round == 0 && p.NextAt != nil && p.LeadUserID != nil && len(sent) == 0
}

// Attended reports whether an incident's page holds back until somebody had time to answer this
// request, and in which channel they have to hear it. Read it after the request, which is saved
// together with its page.
func (s *Service) Attended(ctx context.Context, incidentID, ref string) (channelID string, err error) {
	p, err := s.d.Store.LatestPage(ctx, incidentID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	if err != nil || !slices.ContainsFunc(p.Reasons, func(r domain.PageReason) bool { return r.RefID == ref }) {
		return "", err
	}
	sent, err := s.d.Store.PagingRound(ctx, p)
	if err != nil || !holdsBack(p, sent) {
		return "", err
	}
	list, err := s.d.Store.Channels(ctx, *p.LeadUserID)
	if err != nil {
		return "", err
	}
	list = slices.DeleteFunc(list, func(ch domain.Channel) bool { return !ch.Enabled })
	return s.inChat(ctx, list, p.Urgency == domain.UrgencyUrgent, incidentID, "card")
}

// attendedBy finds somebody who's there to be asked, or "". It runs under the incident lock.
func (s *Service) attendedBy(ctx context.Context, i domain.Incident, r roster, reasons []domain.PageReason, urgent bool, now time.Time) (string, error) {
	since := now.Add(-around)
	if since.Before(i.ActiveSince) {
		since = i.ActiveSince
	}
	there, err := s.d.Store.ActiveOn(ctx, i.ID, since)
	if err != nil {
		return "", err
	}
	for _, id := range there {
		if ok, err := s.canAsk(ctx, i.ID, r, id, reasons, urgent, now); err != nil || ok {
			return id, err
		}
	}
	return "", nil
}

// canAsk reports whether somebody can be asked for all of this in a chat that follows the incident.
func (s *Service) canAsk(ctx context.Context, incidentID string, r roster, user string, reasons []domain.PageReason, urgent bool, now time.Time) (bool, error) {
	if !s.d.ChatReader || !asksOnly(reasons) {
		return false, nil
	}
	needs := domain.RoleResponder
	for _, reason := range reasons {
		if reason.Kind != domain.ReasonApproval {
			continue
		}
		call, err := s.d.Store.ToolCall(ctx, reason.RefID)
		if err != nil {
			return false, err
		}
		if call.NeedsAdmin() {
			needs = domain.RoleAdmin
		}
	}
	u, ok := r.users[user]
	if in, _ := hours(u, now); !ok || !u.Role.Can(needs) || !urgent && !in {
		return false, nil
	}
	ch, err := s.inChat(ctx, r.channels[user], urgent, incidentID, "card")
	return ch != "", err
}

// holdsFor is how long a page waits for whoever is there. An urgent one goes on as fast as it would
// to the next person.
func holdsFor(cfg domain.PagingSettings, policy domain.EscalationPolicy, urgent bool) time.Duration {
	wait := cfg.RemindMinutes
	if urgent {
		wait = int64(policy.Steps[0].WaitMinutes)
	}
	if wait <= 0 {
		return patience
	}
	return min(time.Duration(min(wait, 24*60))*time.Minute, patience)
}

// inChat finds the first of somebody's channels that is a chat in which they can hear a post, and
// which has one about this.
func (s *Service) inChat(ctx context.Context, list []domain.Channel, urgent bool, incidentID, item string) (string, error) {
	for _, ch := range list {
		if e, ok := channels.Providers.Lookup(string(ch.Kind)); !ok || !e.Has("chat") || ch.UrgentOnly && !urgent {
			continue
		}
		app, err := s.Chat(ctx, ch)
		if err != nil {
			continue
		}
		chat := ChatDestination(app)
		if _, account := app.Address(); account == "" { // a group, which has to know whom to call
			member, err := s.d.Store.ChatMember(ctx, ch.ID, chat)
			if err != nil {
				return "", err
			}
			if member == "" {
				continue
			}
		}
		if ok, err := s.d.Store.ChatHas(ctx, chat, incidentID, item); err != nil || ok {
			return ch.ID, err
		}
	}
	return "", nil
}

// asks reports whether the lead of a page that holds back can still answer it, and has heard all
// that's open. Until the chat had time for that, it says when to look again.
func (s *Service) asks(ctx context.Context, p domain.Page, r roster, now time.Time) (bool, time.Time, error) {
	var next time.Time
	var open []domain.PageReason
	for _, reason := range p.Reasons {
		if ok, err := s.openRequest(ctx, p.IncidentID, reason); err != nil {
			return false, next, err
		} else if ok {
			open = append(open, reason)
		}
	}
	urgent := p.Urgency == domain.UrgencyUrgent
	if ok, err := s.canAsk(ctx, p.IncidentID, r, *p.LeadUserID, open, urgent, now); err != nil || !ok {
		return false, next, err
	}
	for _, reason := range open {
		if due := reason.At.Add(shown); now.Before(due) {
			next = earlier(next, due)
			continue
		}
		ch, err := s.inChat(ctx, r.channels[*p.LeadUserID], urgent, p.IncidentID, Heard(reason.RefID))
		if err != nil || ch == "" {
			return false, next, err
		}
	}
	return true, next, nil
}
