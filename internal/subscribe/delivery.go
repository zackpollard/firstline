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
	jobs, err := s.Store.DueNotifications(ctx, now, cap(s.workers)-len(s.workers))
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
		go func() {
			err := s.deliver(ctx, n)
			<-s.workers
			if err != nil && ctx.Err() == nil && s.Log != nil {
				s.Log.Error("Could not record notification result", "notification", n.ID)
			}
			done <- err
		}()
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

func (s *Service) deliver(ctx context.Context, n domain.Notification) error {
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
		n.Error = "Could not deliver the notification"
		if status, ok := errors.AsType[httpFailure](err); ok {
			n.Error = status.Error()
		}
		n.Status = domain.DeliveryFailed
		if n.Attempts <= 3 {
			next := now.Add(time.Minute << (n.Attempts - 1))
			n.Status, n.NextAttemptAt = domain.DeliveryPending, &next
		}
	}
	return s.Store.FinishNotification(ctx, n)
}

func (s *Service) send(ctx context.Context, n domain.Notification) error {
	sub, err := s.Store.Subscription(ctx, n.SubscriptionID)
	if err != nil {
		return err
	}
	if sub.Kind == domain.SubscribeEmail {
		cfg, err := s.Settings.Settings(ctx)
		if err != nil {
			return err
		}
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
			return s.Mailer.Send(ctx, core.Mail{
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
	body := strings.Join([]string{item.Title, item.Status, domain.JoinNames(item.Components), item.Update, "Unsubscribe\n" + link}, "\n\n")
	return s.Mailer.Send(ctx, core.Mail{To: sub.Target, Subject: item.Title, Text: body, Headers: map[string]string{
		"List-Unsubscribe": "<" + link + ">", "List-Unsubscribe-Post": "List-Unsubscribe=One-Click",
	}})
}

type httpFailure int

func (f httpFailure) Error() string { return fmt.Sprintf("Webhook returned HTTP %d", f) }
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
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return httpFailure(resp.StatusCode)
	}
	return nil
}
