// Package bell is an example of a paging channel. It posts the title to a bell in the house.
package bell

import (
	"context"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type channel struct {
	client     integration.HTTP
	url, token string
}

func (c channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	text := m.Fit(500, channels.Octets, channels.Message.Text)
	headers := map[string]string{"Authorization": "Bearer " + c.token}
	return channels.Result{}, channels.Request(ctx, c.client, "POST", c.url, "text/plain; charset=utf-8", []byte(text), headers, nil)
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "bell", Name: "Bell", Description: "Ring a bell in the house.", Docs: "docs/integrations.md#channels",
			Fields:  []integration.Field{integration.Required("url", "Address", "url"), integration.Required("token", "Token", "secret")},
			Display: integration.Display{Icon: "bell"},
		},
		Example: `{"url":"https://bell.example.invalid","token":"private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return channel{s.HTTP(), cfg["url"], cfg["token"]}
		},
		Longest: 500,
	}
}
