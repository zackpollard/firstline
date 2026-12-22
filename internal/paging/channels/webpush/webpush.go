// Package webpush sends pages to a browser that subscribed to them.
package webpush

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"strings"

	push "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// longestPush is what's left of the 4,096 bytes a push service has to accept once
// the message is encrypted.
const longestPush = 3993

type Channel struct {
	Client                      integration.HTTP
	Subscription                push.Subscription
	Subscriber, Private, Public string
}

func (w Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	payload := m.Fit(longestPush, channels.Octets, func(m channels.Message) string {
		b, _ := json.Marshal(m) // strings and booleans always encode
		return string(b)
	})
	opts := push.Options{HTTPClient: w.Client, Subscriber: w.Subscriber, TTL: 3600, VAPIDPublicKey: w.Public, VAPIDPrivateKey: w.Private}
	// A phone saving its battery may sit on anything less until it's next used.
	if m.Urgent || !m.Final {
		opts.Urgency = push.UrgencyHigh
	}
	res, err := push.SendNotificationWithContext(ctx, []byte(payload), &w.Subscription, &opts)
	if err != nil {
		return channels.Result{}, channels.Unreachable(err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == 404 || res.StatusCode == 410:
		return channels.Result{}, channels.Expired("the browser push subscription expired")
	case res.StatusCode < 200 || res.StatusCode >= 300:
		return channels.Result{}, channels.ResponseError(res)
	}
	return channels.Result{}, nil
}

func subscription(raw json.RawMessage) (push.Subscription, error) {
	var sub push.Subscription
	if json.Unmarshal(raw, &sub) != nil || !integration.Endpoint(sub.Endpoint) {
		return sub, integration.Invalid("endpoint", "use a browser push endpoint")
	}
	// A console form may submit the dotted field names directly.
	if sub.Keys == (push.Keys{}) {
		var fields struct {
			Auth   string `json:"keys.auth"`
			P256dh string `json:"keys.p256dh"`
		}
		if json.Unmarshal(raw, &fields) != nil {
			return sub, integration.Invalid("keys", "use the keys from the browser subscription")
		}
		sub.Keys = push.Keys{Auth: fields.Auth, P256dh: fields.P256dh}
	}
	decode := func(v string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(v, "="))
		if err != nil {
			return nil
		}
		return b
	}
	if _, err := ecdh.P256().NewPublicKey(decode(sub.Keys.P256dh)); err != nil || len(decode(sub.Keys.Auth)) != 16 {
		return sub, integration.Invalid("keys", "use the keys from the browser subscription")
	}
	return sub, nil
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "webpush", Name: "Web Push", Description: "Send to this browser's push subscription.", Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				integration.Required("endpoint", "Subscription endpoint", "url"),
				integration.Required("keys.auth", "Authentication key", "secret"),
				integration.Required("keys.p256dh", "Browser public key", "text"),
				integration.Optional("expirationTime", "Expiration time", "number"),
			},
			Capabilities: []integration.Capability{{Name: "subscription"}},
			Display:      integration.Display{Label: "This browser", Icon: "browser"},
		},
		Example: `{"endpoint":"https://example.invalid/push","keys.auth":"AAAAAAAAAAAAAAAAAAAAAA","keys.p256dh":"BGsX0fLhLEJH-Lzm5WOkQPJ3A32BLeszoPShOUXYmMKWT-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU"}`,
		Decode: func(raw json.RawMessage) (func(channels.Setup) channels.Channel, error) {
			sub, err := subscription(raw)
			if err != nil {
				return nil, err
			}
			return func(s channels.Setup) channels.Channel {
				return Channel{Client: s.HTTP(), Subscription: sub, Private: s.Private, Public: s.Public, Subscriber: s.Subscriber}
			}, nil
		},
		Longest: 4096,
	}
}
