package channels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	webpush "github.com/SherClockHolmes/webpush-go"
)

var ErrExpired = errors.New("the browser push subscription expired")

// longestPush is what's left of the 4,096 bytes a push service has to accept once
// the message is encrypted.
const longestPush = 3993

type WebPush struct {
	Client                      *http.Client
	Subscription                webpush.Subscription
	Subscriber, Private, Public string
}

func (w WebPush) Send(ctx context.Context, m Message) (Result, error) {
	payload := m.fit(longestPush, octets, func(m Message) string {
		b, _ := json.Marshal(m) // strings and booleans always encode
		return string(b)
	})
	opts := webpush.Options{HTTPClient: w.Client, Subscriber: w.Subscriber, TTL: 3600, VAPIDPublicKey: w.Public, VAPIDPrivateKey: w.Private}
	// A phone saving its battery may sit on anything less until it's next used.
	if m.Urgent || !m.Final {
		opts.Urgency = webpush.UrgencyHigh
	}
	res, err := webpush.SendNotificationWithContext(ctx, []byte(payload), &w.Subscription, &opts)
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
