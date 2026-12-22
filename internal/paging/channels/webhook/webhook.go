// Package webhook sends pages as signed JSON to any address.
package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client      integration.HTTP
	Clock       interface{ Now() time.Time }
	URL, Secret string
}

func (w Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	b, err := json.Marshal(m)
	if err != nil {
		return channels.Result{}, err
	}
	timestamp := strconv.FormatInt(w.Clock.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(w.Secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(b)
	headers := map[string]string{"X-Firstline-Timestamp": timestamp, "X-Firstline-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil))}
	return channels.Result{}, channels.Request(ctx, w.Client, http.MethodPost, w.URL, "application/json", b, headers, nil)
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "webhook", Name: "Webhook", Description: "Send signed JSON to an HTTP endpoint.", Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				integration.Required("url", "Webhook URL", "url"),
				integration.Required("secret", "Signing secret", "secret"),
			},
			Display: integration.Display{Icon: "webhook"},
		},
		Example: `{"url":"https://example.invalid","secret":"private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), Clock: s, URL: cfg["url"], Secret: cfg["secret"]}
		},
		Watch: channels.Watchdog{
			Order: -2,
			Env:   []channels.WatchEnv{{Name: "WEBHOOK", Into: func(c *channels.WatchConfig) *string { return &c.URL }}},
			Check: channels.WatchURL, Send: watchSend,
		},
	}
}

func watchSend(ctx context.Context, ch channels.WatchMessage) (string, error) {
	return "", channels.Post(ctx, ch.HTTP(), ch.URL, map[string]any{"outage": ch.Outage, "message": ch.Text, "recovered": ch.Recovered}, nil)
}
