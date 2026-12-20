package subscribe

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Service) Tick(ctx context.Context) (time.Time, error) {
	if err := s.queue(ctx); err != nil {
		return time.Time{}, err
	}
	now := s.Clock.Now()
	free := cap(s.workers) - len(s.workers)
	if free == 0 {
		return now.Add(time.Second), nil
	}
	jobs, err := s.Store.DueNotifications(ctx, now, free)
	if err != nil {
		return time.Time{}, err
	}
	done := make(chan error, len(jobs))
	count := 0
	for _, n := range jobs {
		select {
		case s.workers <- struct{}{}:
		default:
			continue
		}
		ok, err := s.Store.ClaimNotification(ctx, n, now)
		if err != nil || !ok {
			<-s.workers
			if err != nil {
				return time.Time{}, err
			}
			continue
		}
		count++
		n.Attempts++
		s.sending.Go(func() {
			err := s.deliver(ctx, n)
			<-s.workers
			if err != nil {
				s.Log.Error("Could not record notification result", "notification", n.ID, "error", err)
			}
			done <- err
		})
	}
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for range count {
		select {
		case err := <-done:
			if err != nil {
				return time.Time{}, err
			}
		case <-ctx.Done():
			return time.Time{}, ctx.Err()
		case <-timer.C:
			return now.Add(time.Second), nil
		}
	}
	return s.Store.NextNotification(ctx)
}

// deliver carries a claimed message through, even if this replica stops leading. One
// that's cut off halfway may have arrived, and would be sent again.
func (s *Service) deliver(ctx context.Context, n domain.Notification) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer stop()
	work, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	err := s.send(work, n)
	now := s.Clock.Now()
	switch {
	case errors.Is(err, domain.ErrNotFound):
		n.Status = domain.DeliveryDropped
	case err == nil:
		n.Status = domain.DeliverySent
		n.SentAt = &now
	default:
		n.Error = err.Error()
		if n.Attempts <= 3 {
			next := now.Add(time.Minute << (n.Attempts - 1))
			n.Status, n.NextAttemptAt = domain.DeliveryPending, &next
			break
		}
		n.Status = domain.DeliveryFailed
		s.Log.Warn("Gave up on telling a subscriber", "subscription", n.SubscriptionID, "problem", n.Error)
	}
	return s.Store.FinishNotification(ctx, n)
}

// send returns ErrNotFound when there's nothing left to say. Other errors are safe to
// store and log: they never hold the address it was going to.
func (s *Service) send(ctx context.Context, n domain.Notification) error {
	sub, err := s.Store.Subscription(ctx, n.SubscriptionID)
	if err != nil {
		return err
	}
	cfg, err := s.Settings.Settings(ctx)
	if err != nil {
		return err
	}
	if sub.Kind == domain.SubscribeEmail {
		if !cfg.StatusPage.Subscriptions {
			return domain.ErrNotFound
		}
		if s.Mailer == nil || !s.Mailer.Enabled() {
			return errors.New("email is unavailable")
		}
		if n.EventKey == "confirm" {
			if sub.ConfirmedAt != nil {
				return domain.ErrNotFound
			}
			link := s.StatusURL.JoinPath("subscribe", s.token(sub.ID, false)).String()
			return s.mail(ctx, core.Mail{
				To:      sub.Target,
				Subject: "Confirm your status subscription",
				Text:    "Confirm your subscription to status updates here.\n\n" + link,
			})
		}
	}
	var event domain.Event
	if err := json.Unmarshal(n.Payload, &event); err != nil {
		return err
	}
	if sub.ConfirmedAt == nil || sub.ConfirmedAt.After(event.CreatedAt) {
		return domain.ErrNotFound
	}
	components, err := s.componentMap(ctx)
	if err != nil {
		return err
	}
	item, ids, visible, err := s.project(ctx, event, components, sub.Internal && sub.Kind == domain.SubscribeWebhook)
	if err != nil {
		return err
	}
	if !visible || !matches(sub, ids) {
		return domain.ErrNotFound
	}
	if sub.Kind == domain.SubscribeWebhook {
		return s.webhook(ctx, sub, item)
	}
	link := s.StatusURL.JoinPath("subscribe", s.token(sub.ID, true)).String()
	parts := []string{item.Title, item.Status, item.when(cfg.StatusPage.Timezone), domain.JoinNames(item.Components), item.Update, "Unsubscribe\n" + link}
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })
	return s.mail(ctx, core.Mail{To: sub.Target, Subject: item.Title, Text: strings.Join(parts, "\n\n"), Headers: map[string]string{
		"List-Unsubscribe": "<" + link + ">", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}})
}

func (s *Service) mail(ctx context.Context, m core.Mail) error {
	if err := s.Mailer.Send(ctx, m); err != nil {
		// Mail servers repeat the address when they refuse it.
		return errors.New(strings.ReplaceAll(err.Error(), m.To, "the subscriber"))
	}
	return nil
}

// when is a maintenance window's time in the status page's zone, or "".
func (n news) when(zone string) string {
	if n.StartsAt == nil || n.EndsAt == nil {
		return ""
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		loc = time.UTC
	}
	const day, clock = "2 January 2006", "15:04"
	from, to := n.StartsAt.In(loc), n.EndsAt.In(loc)
	end := to.Format(clock + " MST")
	if from.Format(day) != to.Format(day) {
		end = to.Format(day + ", " + clock + " MST")
	}
	start := from.Format(day + ", " + clock)
	if zone := from.Format(" MST"); zone != to.Format(" MST") {
		start += zone // the clocks change in between
	}
	return start + " to " + end
}

func (s *Service) webhook(ctx context.Context, sub domain.Subscription, item news) error {
	secret, err := s.Box.Open(sub.ID, sub.SecretEnc)
	if err != nil {
		return err
	}
	body, err := json.Marshal(item)
	if err != nil {
		return err
	}
	stamp := strconv.FormatInt(s.Clock.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "."))
	mac.Write(body)
	req, err := http.NewRequestWithContext(ctx, "POST", sub.Target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Firstline-Timestamp", stamp)
	req.Header.Set("X-Firstline-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := s.client.Do(req)
	if err != nil {
		// The outer error repeats the whole URL, which may hold a token.
		if request, ok := errors.AsType[*url.Error](err); ok {
			err = request.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
