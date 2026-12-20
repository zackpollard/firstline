package channels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	webpush "github.com/SherClockHolmes/webpush-go"
)

var ErrExpired = errors.New("the browser push subscription expired")

type WebPush struct {
	Client                      *http.Client
	Subscription                webpush.Subscription
	Subscriber, Private, Public string
}

func (w WebPush) Send(ctx context.Context, m Message) (Result, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return Result{}, err
	}
	opts := webpush.Options{HTTPClient: w.Client, Subscriber: w.Subscriber, TTL: 3600, VAPIDPublicKey: w.Public, VAPIDPrivateKey: w.Private}
	if m.Urgent {
		opts.Urgency = webpush.UrgencyHigh
	}
	res, err := webpush.SendNotificationWithContext(ctx, b, &w.Subscription, &opts)
	if err != nil {
		return Result{}, transport(err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 404 || res.StatusCode == 410:
		return Result{}, ErrExpired
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return Result{}, StatusError(res.StatusCode)
	}
	return Result{}, nil
}
