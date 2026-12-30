package paging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// Fast providers finish in this tick. Slow ones keep the leader's context
// and wake the reconciler through page.changed when they finish.
func (s *Service) effects(ctx context.Context) (time.Time, error) {
	now := s.d.Clock.Now()
	done := make(chan error, 1)
	s.working.Go(func() {
		err := guard(func() error { return s.runEffects(ctx) })
		if err != nil && ctx.Err() == nil {
			s.d.Log.Error("Could not finish paging work", "error", err)
		}
		done <- err
	})
	select {
	case err := <-done:
		next, e := s.d.Store.PagingWake(ctx, pagingKinds(), s.polls.next(now))
		return next, errors.Join(err, e)
	case <-time.After(s.patience):
		return now.Add(5 * time.Second), nil
	case <-ctx.Done():
		return time.Time{}, ctx.Err()
	}
}

func (s *Service) runEffects(ctx context.Context) error {
	// Poll the snapshot from before these sends, so a slow provider doesn't hold up
	// unrelated pages.
	list, scanErr := s.d.Store.PollPageDeliveries(ctx, pagingKinds())
	polled := make(chan error, 1)
	go func() { polled <- guard(func() error { return s.poll(ctx, list) }) }()
	sendErr := s.sendDue(ctx)
	pollErr := <-polled
	var cancelErr error
	if s.cancelling.CompareAndSwap(false, true) {
		defer s.cancelling.Store(false)
		cancelErr = s.cancelRepeats(ctx)
	}
	return errors.Join(scanErr, sendErr, pollErr, cancelErr)
}

func (s *Service) sendDue(ctx context.Context) error {
	// A failed step can queue the next one at exactly the same millisecond.
	// Never spin on a claim lost to a concurrent acknowledgement or resolution.
	seen := map[string]bool{}
	var problems []error
	for ctx.Err() == nil {
		due, err := s.d.Store.DuePageDeliveries(ctx, s.d.Clock.Now())
		if err != nil {
			return errors.Join(append(problems, err)...)
		}
		var jobs []func() error
		pages := map[string]bool{}
		for _, d := range due {
			if seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			pages[d.PageID] = true
			jobs = append(jobs, func() error { return s.deliver(ctx, d) })
		}
		if len(jobs) == 0 {
			break
		}
		if err := parallel(jobs); err != nil {
			problems = append(problems, err)
		}
		// A failure to plan the next step must never roll back a provider receipt.
		for pageID := range pages {
			if err := s.afterBatch(ctx, pageID); err != nil {
				problems = append(problems, err)
			}
		}
	}
	return errors.Join(problems...)
}

func (s *Service) afterBatch(ctx context.Context, pageID string) error {
	p, err := s.d.Store.PageState(ctx, pageID)
	if err != nil || p.Status != domain.PageActive {
		return err
	}
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		i, err := s.d.Store.LockPagingIncident(ctx, p.IncidentID)
		if err != nil || !i.Status.Open() || p.CreatedAt.Before(i.ActiveSince) {
			return err
		}
		current, err := s.d.Store.LatestPage(ctx, p.IncidentID)
		if err != nil || current.ID != p.ID || current.Status != domain.PageActive {
			return err
		}
		reason, err := s.cancellationReason(ctx, i, current)
		if err != nil {
			return err
		}
		if reason != "" {
			return s.cancel(ctx, current, reason)
		}
		now := s.d.Clock.Now()
		r, err := s.roster(ctx, now)
		if err != nil {
			return err
		}
		_, err = s.advance(ctx, current, r, now)
		return err
	})
}

// guard turns a panic into an error, so one bad row can't take the process down.
// The loop does that for Tick itself, but not for the goroutines it starts.
func guard(job func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("a paging worker panicked: %v\n%s", r, debug.Stack())
		}
	}()
	return job()
}

func parallel(jobs []func() error) error {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	results := make([]error, len(jobs))
	for i, job := range jobs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			results[i] = guard(job)
		})
	}
	wg.Wait()
	return errors.Join(results...)
}

func (s *Service) deliver(ctx context.Context, d domain.PageDelivery) error {
	claimed, err := s.d.Store.ClaimPageDelivery(ctx, d, s.d.Clock.Now())
	if err != nil || !claimed {
		return err
	}
	// From here it's carried through, even if this replica stops leading. A message cut
	// off halfway may have arrived, and would be sent again.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	d.Attempts++
	p, err := s.d.Store.PageState(ctx, d.PageID)
	if err != nil {
		return err
	}
	i, err := s.d.Store.Incident(ctx, p.IncidentID)
	if err != nil {
		return err
	}
	if !current(p, d) {
		return nil
	}
	// A request may have been answered since the tick queued this batch.
	// afterBatch rechecks under the incident lock before ending the page.
	if reason, err := s.cancellationReason(ctx, i, p); err != nil || reason != "" {
		return err
	}
	var ch domain.Channel
	if d.ChannelID != nil {
		ch, err = s.d.Store.Channel(ctx, *d.ChannelID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	user, err := s.d.Store.User(ctx, d.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if user.Disabled || !ch.Enabled || ch.UrgentOnly && p.Urgency != domain.UrgencyUrgent {
		return s.record(ctx, p, d, ch, channels.Result{}, errDisabled)
	}
	action, place, err := s.waitsFor(ctx, p)
	if err != nil {
		return err
	}
	token := s.token(d.ID)
	provider, err := s.provider(ctx, ch, token)
	var result channels.Result
	// The body is built anew, so a page held until the morning tells what's true now, not
	// what was true when it was raised. A failed lookup never stops a page: the stored body
	// goes out instead.
	body := p.Body
	if text, err := s.appReportText(ctx, i); err == nil {
		body = pageText(p.Reasons) + text
	} else {
		s.d.Log.Warn("Could not rebuild a page's body; sending the stored one", "error", err)
	}
	message := channels.Message{State: channels.State{Severity: string(i.Severity), Status: string(i.Status)}, Since: i.ActiveSince, Title: p.Title, Asks: action, Body: body, URL: s.room(i.Number) + place, AckURL: s.d.PublicURL.JoinPath("ack", token).String(), Button: s.PageButton(d.ID), Urgent: p.Urgency == domain.UrgencyUrgent}
	message.CanWait = !message.Urgent && awake(user, s.d.Clock.Now())
	if e, _ := channels.Providers.Lookup(string(ch.Kind)); err == nil && !message.Urgent && !e.Has("title") {
		// The page matters more than what can wait.
		if e := s.mentionQuiet(ctx, d, &message); e != nil {
			s.d.Log.Warn("Could not mention what waits without a page", "error", e)
		}
	}
	if app, ok := provider.Channel.(channels.Chat); err == nil && ok {
		// Without it the page still goes out, only without a mention.
		message.Account, _ = s.d.Store.ChatMember(ctx, ch.ID, ChatDestination(app))
	}
	if err == nil {
		send, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		counts := s.addressed(ctx, ch, token, &message)
		result, err = provider.Send(send, message)
		if err == nil && counts {
			by := s.d.Clock.Now().Add(arrival)
			d.ArriveBy = &by
		}
		// The owner may remove the channel between acknowledgement and cancellation.
		if e, _ := channels.Providers.Lookup(string(ch.Kind)); e.Has("repeat") && result.Ref != "" {
			d.CancelTokenEnc = s.d.Box.Seal("cancel/"+d.ID, result.CancelToken)
		}
	}
	if ctx.Err() != nil && err != nil {
		return ctx.Err()
	}
	return s.record(ctx, p, d, ch, result, err)
}

// waitsFor is the last action on a page that still waits for approval, in a line, and where the
// incident's page asks about it.
func (s *Service) waitsFor(ctx context.Context, p domain.Page) (action, place string, err error) {
	for _, r := range slices.Backward(p.Reasons) {
		if r.Kind != domain.ReasonApproval {
			continue
		}
		if open, err := s.openRequest(ctx, p.IncidentID, r); err != nil {
			return "", "", err
		} else if !open {
			continue
		}
		call, err := s.d.Store.ToolCall(ctx, r.RefID)
		line, _, _ := strings.Cut(asks(r), "\n")
		return line, call.Place(), err
	}
	return "", "", nil
}

// roomForQuiet is how long a message may be with all it mentions. No channel shortens one like that.
const roomForQuiet = 1000

// mentionQuiet adds the questions and notes that wait without a page to a message that goes out
// anyway. Each goes with one delivery, and with another only if that one never arrives.
func (s *Service) mentionQuiet(ctx context.Context, d domain.PageDelivery, m *channels.Message) error {
	chats, err := s.chatsOf(ctx, d.UserID)
	if err != nil {
		return err
	}
	deliveryID := d.ID
	items, err := s.d.Store.QuietItems(ctx, deliveryID, chats...)
	for _, item := range items {
		with := *m
		with.Body += "\nWaiting without a page · " + item.Text
		raw, e := json.Marshal(with) // counts what some channels have to escape
		if e != nil {
			return e
		}
		fits, to := len(raw) <= roomForQuiet, deliveryID
		if !fits {
			to = ""
		}
		taken, e := s.d.Store.MentionIn(ctx, item, to)
		if e != nil {
			return e
		}
		if fits && taken {
			*m = with
		}
	}
	return err
}

// chatsOf are somebody's channels that are conversations, while anything follows those.
func (s *Service) chatsOf(ctx context.Context, user string) (list []string, err error) {
	if !s.d.ChatReader {
		return nil, nil
	}
	all, err := s.d.Store.Channels(ctx, user)
	for _, ch := range all {
		if e, ok := channels.Providers.Lookup(string(ch.Kind)); ok && e.Has("chat") {
			if _, err := s.Chat(ctx, ch); err == nil {
				list = append(list, ch.ID)
			}
		}
	}
	return list, err
}

var errDisabled = errors.New("the user or channel is no longer available")

func current(p domain.Page, d domain.PageDelivery) bool {
	return p.Status == domain.PageActive && p.Step == d.Step && p.Round == d.Round
}

func (s *Service) record(ctx context.Context, original domain.Page, d domain.PageDelivery, ch domain.Channel, result channels.Result, sendErr error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	return s.d.Store.Tx(ctx, func(ctx context.Context) error {
		_, err := s.d.Store.LockPagingIncident(ctx, original.IncidentID)
		if err != nil {
			return err
		}
		p, err := s.d.Store.PageState(ctx, d.PageID)
		if err != nil {
			return err
		}
		now := s.d.Clock.Now()
		d.NextAttemptAt, d.Error, d.ProviderRef = nil, problem(sendErr), result.Ref
		expired := errors.Is(sendErr, channels.ErrExpired)
		disabled := errors.Is(sendErr, errDisabled)
		switch {
		case sendErr == nil:
			d.Status, d.SentAt = domain.DeliverySent, &now
			if p.Status == domain.PageAcked {
				d.Status, d.AckedAt = domain.DeliveryAcked, p.AckedAt
			}
		case !current(p, d):
			d.Status = domain.DeliveryDropped
		case d.Attempts >= 4 || disabled || channels.Refused(sendErr):
			d.Status = domain.DeliveryFailed
		default:
			delay := time.Duration(1<<(d.Attempts-1)) * 5 * time.Second
			if after := channels.RetryAfter(sendErr, now); after > delay {
				wait, err := s.stepWait(ctx, p)
				if err != nil {
					return err
				}
				// The next person is called once these retries fail, so together they get
				// the step's wait and no more.
				delay = max(delay, min(after, d.CreatedAt.Add(wait).Sub(now)))
			}
			retry := now.Add(delay)
			d.Status, d.NextAttemptAt = domain.DeliveryPending, &retry
		}
		if err = s.d.Store.RecordPageDelivery(ctx, d); err != nil {
			return err
		}
		if sendErr == nil && s.d.ChatReader {
			if e, ok := channels.Providers.Lookup(string(ch.Kind)); ok && e.Has("chat") {
				app, err := s.Chat(ctx, ch)
				if err == nil {
					err = s.d.Store.RouteChat(ctx, d.ID, ch.ID, ChatDestination(app))
				}
				if err != nil && !errors.Is(err, domain.ErrForbidden) {
					return err
				}
			}
		}
		if !disabled {
			if err = s.d.Store.PagingChannelResult(ctx, ch, d.Error, nil, expired); err != nil {
				return err
			}
		}
		return s.changed(ctx, p)
	})
}

func (s *Service) stepWait(ctx context.Context, p domain.Page) (time.Duration, error) {
	if p.PolicyID == nil {
		return 5 * time.Minute, nil
	}
	policy, err := s.d.Store.EscalationPolicy(ctx, *p.PolicyID)
	if err != nil {
		return 0, err
	}
	if p.Step >= len(policy.Steps) {
		return 5 * time.Minute, nil
	}
	return time.Duration(policy.Steps[max(0, p.Step)].WaitMinutes) * time.Minute, nil
}
