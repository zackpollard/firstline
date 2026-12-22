// Package discord posts pages to a Discord channel.
package discord

import (
	"context"
	"errors"
	"net/url"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client integration.HTTP
	URL    string
}

func (d Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	u, err := url.Parse(d.URL)
	if err != nil {
		return channels.Result{}, errors.New("the Discord webhook URL is invalid")
	}
	// Unless it's asked to wait, Discord reports success for a message it drops.
	query := u.Query()
	query.Set("wait", "true")
	u.RawQuery = query.Encode()
	return channels.Result{}, channels.Post(ctx, d.Client, u.String(), map[string]any{"content": m.Fit(2000, channels.Characters, channels.Message.Linked), "allowed_mentions": map[string][]string{"parse": {}}}, nil)
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "discord", Name: "Discord", Description: "Post to a Discord channel.", Docs: "docs/integrations.md#channels",
			// The address holds the credential, so it's a secret.
			Fields:  []integration.Field{integration.Required("url", "Webhook URL", "secret")},
			Display: integration.Display{Icon: "message"},
		},
		Example: `{"url":"https://example.invalid/private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), URL: cfg["url"]}
		},
		Check: channels.SecretURL("url"),
		// JSON can need six bytes for a character, and Discord counts characters.
		Longest: 6*2000 + 1024,
	}
}
