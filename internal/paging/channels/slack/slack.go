// Package slack posts pages to a Slack channel.
package slack

import (
	"context"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client integration.HTTP
	URL    string
}

// Slack acts on <!channel> and <url|text> even with mrkdwn off.
var escaped = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func (s Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	text := m.Fit(4000, channels.Characters, func(m channels.Message) string { return escaped.Replace(m.Linked()) })
	return channels.Result{}, channels.Post(ctx, s.Client, s.URL, map[string]any{"text": text, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}, nil)
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "slack", Name: "Slack", Description: "Post to a Slack channel.", Docs: "docs/integrations.md#channels",
			// The address holds the credential, so it's a secret.
			Fields:  []integration.Field{integration.Required("url", "Webhook URL", "secret")},
			Display: integration.Display{Icon: "message"},
		},
		Example: `{"url":"https://example.invalid/private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), URL: cfg["url"]}
		},
		Check: channels.SecretURL("url"),
		// JSON can need six bytes for a character, and Slack counts characters.
		Longest: 6*4000 + 1024,
	}
}
