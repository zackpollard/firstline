// Package letter is a fictional chat app with plain messages, replies and no buttons.
// The remote service assigns each incoming message a sequence number.
package letter

import (
	"context"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type app struct {
	client    integration.HTTP
	key, room string
}

var (
	_ channels.Chat       = app{}
	_ channels.Connection = app{}
)

func Definition() channels.Definition {
	return channels.Definition{
		Info:    integration.Info{Kind: "letter", Name: "Letter", Description: "Send incident updates as plain messages.", Docs: "docs/integrations.md#channels", Fields: []integration.Field{integration.Required("key", "Key", "secret"), integration.Required("room", "Room", "text")}, Capabilities: []integration.Capability{{Name: "chat"}}},
		Example: `{"key":"sample","room":"42"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return app{s.HTTP(), cfg["key"], cfg["room"]}
		},
	}
}
func (a app) Account() string                 { return a.key }
func (a app) Address() (string, string)       { return a.room, a.room }
func (app) Features() channels.Features       { return channels.Features{Queue: true} }
func (app) Preferences() channels.Preferences { return channels.Preferences{} }

// There's nothing to open, because the service keeps what nobody has read yet.
func (a app) Connect(context.Context) (channels.Connection, error) { return a, nil }
func (app) Received(context.Context, channels.Incoming) error      { return nil }
func (app) Close()                                                 {}
func (app) Missed(context.Context, channels.Place, time.Time) ([]channels.Incoming, error) {
	return nil, nil
}
func (a app) Read(ctx context.Context, after int64) ([]channels.Incoming, error) {
	var list []channels.Incoming
	err := channels.Post(ctx, a.client, "https://letter.invalid/read", map[string]any{"key": a.key, "offset": after}, &list)
	return list, err
}
func (a app) Write(ctx context.Context, p channels.ChatPost) (string, error) {
	ctx, cancel := channels.SeeThrough(ctx)
	defer cancel()
	return a.post(ctx, p.Plain(), p.Reply)
}
func (a app) post(ctx context.Context, text, reply string) (string, error) {
	var response struct{ ID string }
	err := channels.Post(ctx, a.client, "https://letter.invalid/send", map[string]any{"key": a.key, "room": a.room, "text": text, "reply": reply}, &response)
	return response.ID, err
}
func (a app) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	id, err := a.post(ctx, m.Linked(), "")
	return channels.Result{Ref: id}, err
}
func (app) Tell(context.Context, channels.Incoming, channels.Answer) error { return nil }
