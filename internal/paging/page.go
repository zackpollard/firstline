package paging

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/words"
)

func (s *Service) room(number int64) string {
	return s.d.PublicURL.JoinPath("app", "incidents", strconv.FormatInt(number, 10)).String()
}

func (s *Service) urgent(ctx context.Context, i domain.Incident, cfg domain.PagingSettings) (bool, error) {
	if threshold := domain.Severity(cfg.AlwaysSeverity); threshold.Valid() && i.Severity.AtLeast(threshold) {
		return true, nil
	}
	return s.d.Store.PagingAlways(ctx, i.ID)
}

// moment is the time a decision about an incident is made. It's read under the
// incident's lock, because a page dated before active_since, by a tick that began
// earlier or a replica whose clock is behind, would look like a leftover.
func (s *Service) moment(i domain.Incident) time.Time {
	if now := s.d.Clock.Now(); now.After(i.ActiveSince) {
		return now
	}
	return i.ActiveSince
}

func (s *Service) Page(ctx context.Context, by domain.Actor, req core.PageRequest) (*domain.Page, error) {
	if req.Urgent && strings.TrimSpace(req.Text) == "" {
		return nil, domain.Invalid("text", "give a reason to page outside working hours")
	}
	var page domain.Page
	waits := false
	err := s.d.Store.Tx(ctx, func(ctx context.Context) error {
		i, err := s.d.Store.LockPagingIncident(ctx, req.IncidentID)
		if err != nil {
			return err
		}
		if err := i.CheckMerged(); err != nil {
			return err
		}
		if !i.Status.Open() {
			return domain.Conflict("The incident is resolved. Reopen it before paging someone.")
		}
		now := s.moment(i)
		cfg, err := s.d.Settings.Settings(ctx)
		if err != nil {
			return err
		}
		urgent, err := s.urgent(ctx, i, cfg.Paging)
		if err != nil {
			return err
		}
		r, err := s.roster(ctx, now)
		if err != nil {
			return err
		}
		if req.Kind == domain.ReasonQuestion && !urgent && !req.Urgent {
			if waits, err = s.canWait(ctx, i, r, req.NotBefore, now); err != nil {
				return err
			}
			if waits {
				return s.d.Store.PageQuestionAt(ctx, req.RefID, &req.NotBefore)
			}
		}
		reason := domain.PageReason{Kind: req.Kind, Text: redact.Secrets(req.Text), RefID: req.RefID, At: now}
		title := "Someone is needed"
		if req.Urgent {
			title = "Someone is needed urgently"
		}
		exact := reason.Text // the timeline keeps what a page only names
		switch req.Kind {
		case domain.ReasonApproval:
			call, err := s.d.Store.ToolCall(ctx, req.RefID)
			if err != nil {
				return err
			}
			if call.IncidentID == nil || *call.IncidentID != i.ID {
				return domain.ErrNotFound
			}
			runner := ""
			if call.RunnerID != nil {
				v, err := s.d.Store.Runner(ctx, *call.RunnerID)
				if err != nil {
					return err
				}
				runner = v.Name
			}
			title += ": approval for " + call.ActionName(runner)
			tried, err := s.d.Store.Tried(ctx, call)
			if err != nil {
				return err
			}
			var before string
			if len(tried) > 0 {
				before = "\n" + store.TriedBefore(tried)
			}
			exact = call.ApprovalText(runner) + before
			if call.DecisionWhy != "" {
				exact += "\n" + call.DecisionWhy
			}
			reason.Text = approvalText(call, runner) + before
			if call.Tool == "propose_change" {
				// The responder reads the timeline again long after the request has ended.
				exact = strings.Replace(exact, "Waiting for an admin to approve", "Asked an admin to approve", 1)
				reason.Text += "\n" + s.room(i.Number)
			}
		case domain.ReasonSeverity:
			reason.Severity = i.Severity
		case domain.ReasonQuestion, domain.ReasonRequested, domain.ReasonHandover, domain.ReasonUnavailable, domain.ReasonUnresolved:
		default:
			return domain.Invalid("kind", "choose a page reason")
		}
		others, err := s.take(ctx, i, now)
		if err != nil {
			return err
		}
		var held bool
		page, held, err = s.raise(ctx, i, r, append([]domain.PageReason{reason}, others...), urgent || req.Urgent, true, now)
		if err != nil {
			return err
		}
		note := core.TimelineNote{Kind: domain.TimelinePage, Title: title, Body: exact, Data: map[string]any{"pageId": page.ID}}
		if req.Kind == domain.ReasonApproval {
			note.Data["toolCallId"] = req.RefID
		}
		if _, err = s.d.Incidents.Note(ctx, by, i.ID, note); err != nil {
			return err
		}
		if held {
			return s.heldNote(ctx, page, r)
		}
		return nil
	})
	if err != nil || waits {
		return nil, err
	}
	return &page, nil
}

// approvalText is what a page says about an approval: what for, in plain words, and why. The
// exact arguments are where somebody approves it.
func approvalText(c domain.ToolCall, runner string) string {
	if c.Tool == "propose_change" {
		return redact.Secrets(c.ApprovalText(runner))
	}
	text := redact.Secrets(words.Of(c, runner).Ask)
	if c.NeedsAdmin() {
		text += "\n" + domain.AdminOnly
	}
	if claim := c.ApprovalClaim(); claim != "" {
		text += "\n" + redact.Secrets(claim)
	}
	return text
}

// asks is what one reason of a page says.
func asks(r domain.PageReason) string {
	switch {
	case r.Text == "":
		return strings.ReplaceAll(string(r.Kind), "_", " ")
	case r.Kind == domain.ReasonApproval && !strings.HasPrefix(r.Text, "Waiting for"): // a change says so itself
		return "Waiting for approval: " + r.Text
	}
	return r.Text
}

func pageText(reasons []domain.PageReason) string {
	var b strings.Builder
	b.WriteString("A person is needed to help with this incident.")
	for _, r := range reasons {
		b.WriteString("\n• " + asks(r))
	}
	return b.String()
}

// appReportText says what the incident's app reports reported about themselves, and then what the
// owner wrote for them: every report with its problems first, then the notes at the very end, so a
// channel that cuts the body from the end cuts the notes first. Empty when no problem is firing.
// No link from an app gets in; the link to Firstline is the message's own.
func (s *Service) appReportText(ctx context.Context, i domain.Incident) (string, error) {
	checks, err := s.d.Store.FiringIncidentChecks(ctx, i.ID)
	if err != nil {
		return "", err
	}
	type group struct {
		name     string
		help     string
		problems []string
	}
	var groups []*group
	byMonitor := map[string]*group{}
	for _, c := range checks {
		if !c.Counts() {
			continue
		}
		if _, ok := c.ProblemMonitorID(); !ok {
			continue
		}
		mon, _, err := s.d.Store.AppReportOfCheck(ctx, c)
		if err != nil {
			return "", err
		}
		if mon == nil {
			continue // the monitor is gone: nothing to say, and nothing fails
		}
		g := byMonitor[mon.ID]
		if g == nil {
			g = &group{name: redact.Secrets(mon.Name), help: strings.TrimSpace(mon.Config.Help)}
			byMonitor[mon.ID] = g
			groups = append(groups, g)
		}
		g.problems = append(g.problems, redact.Secrets(c.Summary))
	}
	var b strings.Builder
	for _, g := range groups {
		b.WriteString("\nWhat's wrong, as the app report " + g.name + " says:")
		for _, p := range g.problems {
			b.WriteString("\n• " + p)
		}
	}
	for _, g := range groups {
		if g.help == "" {
			continue
		}
		report := ""
		if len(groups) > 1 {
			report = g.name
		}
		b.WriteString("\n" + channels.WhatToDo(report, g.help))
	}
	return b.String(), nil
}

// raise adds reasons to the live page or starts a new one. A new page takes over
// what an exhausted one was for, since nobody has answered that yet. fresh means that
// nobody was asked for this before, so whoever is there can hear of it in their chat
// first. It runs under the incident lock. The second result reports a new hold.
func (s *Service) raise(ctx context.Context, i domain.Incident, r roster, reasons []domain.PageReason, urgent, fresh bool, now time.Time) (domain.Page, bool, error) {
	if fresh { // an older version doesn't know what a page that holds back waits for
		same, err := s.d.Store.SameVersion(ctx)
		if err != nil {
			return domain.Page{}, false, err
		}
		fresh = same
	}
	last, err := s.d.Store.LatestPage(ctx, i.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.Page{}, false, err
	}
	if last.Status.Live() && last.CreatedAt.Before(i.ActiveSince) {
		if err = s.cancel(ctx, last, "The incident reopened"); err != nil {
			return domain.Page{}, false, err
		}
		last = domain.Page{}
	}
	var old domain.Page
	p := last
	if last.Status.Live() {
		old = p
		if urgent && p.Urgency != domain.UrgencyUrgent {
			if err = s.sentNote(ctx, p); err != nil {
				return p, false, err
			}
			restart(&p, r.policy(p.PolicyID))
			if err = s.d.Store.StopPageDeliveries(ctx, p); err != nil {
				return p, false, err
			}
		} else if sent, err := s.d.Store.PagingRound(ctx, p); err != nil {
			return p, false, err
		} else if holdsBack(p, sent) {
			ok := fresh
			if ok {
				ok, err = s.canAsk(ctx, i.ID, r, *p.LeadUserID, reasons, urgent, now)
			}
			if err != nil {
				return p, false, err
			}
			if !ok {
				p.NextAt = nil
			}
		}
	} else {
		policyID, err := s.d.Store.IncidentPolicyID(ctx, i.ID)
		if err != nil {
			return p, false, err
		}
		policy := r.policy(policyID)
		if policyID != nil && policy.ID == "" {
			// The policy was added after this tick loaded the roster.
			return p, false, domain.Conflict("The escalation policy changed. Try again.")
		}
		var unanswered []domain.PageReason
		if last.Status == domain.PageExhausted && !last.CreatedAt.Before(i.ActiveSince) {
			unanswered = last.Reasons
			urgent = urgent || last.Urgency == domain.UrgencyUrgent
		}
		p = domain.Page{ID: id.New("pag"), IncidentID: i.ID, Status: domain.PageActive, Urgency: domain.UrgencyNormal, Reasons: unanswered, RoundsLeft: policy.Repeat, CreatedAt: now}
		if !now.After(last.CreatedAt) {
			p.CreatedAt = last.CreatedAt.Add(time.Millisecond) // the newest page is found by this
		}
		if policy.ID != "" {
			p.PolicyID = &policy.ID
		}
		if last.Status == domain.PageAcked && !last.CreatedAt.Before(i.ActiveSince) {
			p.LeadUserID = last.AckedBy
		}
		lead := ""
		if fresh && len(unanswered) == 0 {
			if lead, err = s.attendedBy(ctx, i, r, reasons, urgent, now); err != nil {
				return p, false, err
			}
		}
		if lead != "" {
			cfg, err := s.d.Settings.Settings(ctx)
			if err != nil {
				return p, false, err
			}
			p.LeadUserID, p.NextAt = &lead, new(now.Add(holdsFor(cfg.Paging, policy, urgent)))
		}
		p.Step = firstStep(p)
		if urgent {
			p.Urgency = domain.UrgencyUrgent
		} else if lead != "" { // who's in hours
		} else if held := r.onCall(policy, p.LeadUserID, now).HeldUntil; held != nil {
			p.Status, p.NextAt = domain.PageHeld, held
		}
	}
	p.Reasons = append(p.Reasons, reasons...)
	text, err := s.appReportText(ctx, i)
	if err != nil {
		return p, false, err
	}
	p.Title, p.Body, p.UpdatedAt = i.Title, pageText(p.Reasons)+text, now
	if err = s.d.Store.SavePage(ctx, old, p); err != nil {
		return p, false, err
	}
	return p, p.Status == domain.PageHeld && old.Status != domain.PageHeld, s.changed(ctx, p)
}

const unreachableTitle = "Nobody could be paged"

// unreachableNote says once per page why it's quiet. Its rounds can go on failing for days.
func (s *Service) unreachableNote(ctx context.Context, p domain.Page, tried bool) error {
	noted, err := s.d.Store.PageNoted(ctx, p, unreachableTitle)
	if err != nil || noted {
		return err
	}
	body := "Nobody on the escalation policy has a channel this page can use."
	if tried {
		body = "Every message failed. The deliveries on this page say why."
	}
	return s.note(ctx, domain.System, p, unreachableTitle, body+" Firstline keeps trying every 2 minutes.")
}

func (s *Service) cancel(ctx context.Context, p domain.Page, reason string) error {
	return s.endPage(ctx, p, domain.PageCancelled, reason)
}

func (s *Service) endPage(ctx context.Context, p domain.Page, status domain.PageStatus, reason string) error {
	if err := s.sentNote(ctx, p); err != nil {
		return err
	}
	old := p
	now := s.d.Clock.Now()
	p.Status, p.NextAt, p.EndedAt, p.UpdatedAt = status, nil, &now, now
	if err := s.d.Store.SavePage(ctx, old, p); err != nil {
		return err
	}
	if err := s.d.Store.StopPageDeliveries(ctx, p); err != nil {
		return err
	}
	if status == domain.PageCancelled {
		if err := s.note(ctx, domain.System, p, "Page cancelled", reason); err != nil {
			return err
		}
	}
	return s.changed(ctx, p)
}

func (s *Service) CancelForIncident(ctx context.Context, incidentID, reason string) error {
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		if _, err := s.d.Store.LockPagingIncident(ctx, incidentID); err != nil {
			return err
		}
		p, err := s.d.Store.LatestPage(ctx, incidentID)
		if errors.Is(err, domain.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !p.Status.Live() && p.Status != domain.PageExhausted {
			return nil
		}
		return s.cancel(ctx, p, reason)
	})
}
