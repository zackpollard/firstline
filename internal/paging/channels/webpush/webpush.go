// Package webpush sends pages to a browser or an app that subscribed to them. docs/apps.md says
// what both sides of that can count on.
package webpush

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	push "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	// Sealed is the size of every message once it's encrypted, so that its length says nothing. A
	// push service takes 4,096 bytes, but Apple takes no more with everything a relay adds.
	Sealed = 2800
	// longest is what's left of that for the message: 86 bytes go in front, and 17 behind.
	longest = Sealed - 103
	// Version is that of docs/apps.md.
	Version = 1
)

// page is the message in docs/apps.md. Apps and service workers of any age read it, so it only
// ever gains fields.
type page struct {
	V          int    `json:"v"`
	Title      string `json:"title,omitempty"`
	Body       string `json:"body,omitempty"`
	URL        string `json:"url"`
	AckURL     string `json:"ackUrl,omitempty"`
	ArrivedURL string `json:"arrivedUrl,omitempty"`
	SentAt     string `json:"sentAt,omitempty"`
	Urgent     bool   `json:"urgent"`
	Loud       bool   `json:"loud"`
	Final      bool   `json:"final"`
}

// declared is a page that Safari can show without our service worker. The worker still runs first,
// and what it shows counts.
type declared struct {
	WebPush      int  `json:"web_push"`
	Mutable      bool `json:"mutable"`
	Notification struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Navigate string `json:"navigate"`
		Data     page   `json:"data"`
	} `json:"notification"`
}

func (w Channel) render(m channels.Message) string {
	p := page{V: Version, Title: m.Title, Body: m.Body, URL: m.URL, AckURL: m.AckURL, ArrivedURL: m.ArrivedURL, Urgent: m.Urgent, Loud: !m.CanWait, Final: m.Final}
	if !m.SentAt.IsZero() {
		p.SentAt = m.SentAt.UTC().Format(time.RFC3339)
	}
	var out any = p
	if w.declares(m) {
		d := declared{WebPush: 8030, Mutable: true}
		d.Notification.Title, d.Notification.Body, d.Notification.Navigate = m.Title, m.Body, m.URL
		if m.URL == "" {
			d.Notification.Navigate = w.Subscriber + "/app/" // it has to be a whole address
		}
		p.Title, p.Body = "", ""
		d.Notification.Data = p
		out = d
	}
	b, _ := json.Marshal(out) // strings, numbers and booleans always encode
	return string(b)
}

// declares is for Safari, once this browser has reported something. The service worker of an older
// Firstline can't read this form, and doesn't report either.
func (w Channel) declares(m channels.Message) bool { return m.Reports && w.at("push.apple.com") }

// browser is whether the address is at the push service of a browser's maker. Those answer 404 for an
// address that's gone. Anywhere else that's what a proxy says while a relay or somebody's own push
// server is away, and a phone may not lose its pages over that.
func (w Channel) browser() bool {
	return w.at("googleapis.com", "push.services.mozilla.com", "push.apple.com", "notify.windows.com")
}

func (w Channel) at(services ...string) bool {
	u, err := url.Parse(w.Subscription.Endpoint)
	return err == nil && slices.ContainsFunc(services, func(s string) bool { return strings.HasSuffix(u.Hostname(), "."+s) })
}

type Channel struct {
	Client                      integration.HTTP
	Subscription                push.Subscription
	Subscriber, Private, Public string
}

func (w Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	payload := m.Fit(longest, channels.Octets, w.render)
	opts := push.Options{HTTPClient: w.Client, Subscriber: w.Subscriber, TTL: 3600, RecordSize: Sealed, VAPIDPublicKey: w.Public, VAPIDPrivateKey: w.Private}
	// A phone that saves its battery may keep anything else until it's next used. Every page asks for this,
	// a quieter one too: held back, it looks as if it never arrived, and the next person is paged.
	if !m.CanWait || !m.Final {
		opts.Urgency = push.UrgencyHigh
	}
	res, err := push.SendNotificationWithContext(ctx, []byte(payload), &w.Subscription, &opts)
	if err != nil {
		return channels.Result{}, channels.Unreachable(err)
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusGone || res.StatusCode == http.StatusNotFound && w.browser():
		return channels.Result{}, channels.Expired(channels.PushExpired)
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
			Kind: "webpush", Name: "Web Push", Description: "Send to this browser's push subscription, or to the app on a phone.", Docs: "docs/integrations.md#channels",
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
		Longest: Sealed,
	}
}
