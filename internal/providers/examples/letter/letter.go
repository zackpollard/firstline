// Package letter is a fictional chat app with plain messages, replies and no buttons.
// The remote service assigns each incoming message a sequence number.
package letter

import (
	"context"
	"fmt"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type app struct {
	client    integration.HTTP
	key, room string
}

var _ channels.Chat = app{}

func Definition() channels.Definition {
	return channels.Definition{
		Info:    integration.Info{Kind: "letter", Name: "Letter", Description: "Send incident updates as plain messages.", Docs: "docs/integrations.md#channels", Fields: []integration.Field{integration.Required("key", "Key", "secret"), integration.Required("room", "Room", "text")}, Capabilities: []integration.Capability{{Name: "chat"}}},
		Example: `{"key":"sample","room":"42"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return app{s.HTTP(), cfg["key"], cfg["room"]}
		},
	}
}
func (a app) Account() string             { return a.key }
func (a app) Address() (string, string)   { return a.room, a.room }
func (app) Features() channels.Features   { return channels.Features{} }
func (app) Preferences() (bool, bool)     { return false, false }
func (app) CursorLifetime() time.Duration { return 24 * time.Hour }
func (a app) Read(ctx context.Context, after int64) ([]channels.Incoming, error) {
	var list []channels.Incoming
	err := channels.Post(ctx, a.client, "https://letter.invalid/read", map[string]any{"key": a.key, "offset": after}, &list)
	return list, err
}
func (a app) Write(ctx context.Context, p channels.ChatPost) (int64, error) {
	var response struct{ ID int64 }
	text := p.Plain()
	err := channels.Post(ctx, a.client, "https://letter.invalid/send", map[string]any{"key": a.key, "room": a.room, "text": text, "reply": p.Reply}, &response)
	return response.ID, err
}
func (a app) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	n, err := a.Write(ctx, channels.ChatPost{Kind: "page", Text: m.Linked()})
	return channels.Result{Ref: fmt.Sprint(n)}, err
}
func (app) Answer(context.Context, channels.Update, string) error { return nil }
