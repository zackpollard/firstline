package paging

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
)

func (s *Service) Chat(ctx context.Context, ch domain.Channel) (channels.Chat, error) {
	return s.ChatClient(ctx, ch, false)
}
func (s *Service) ChatClient(ctx context.Context, ch domain.Channel, poll bool) (channels.Chat, error) {
	a, err := s.openProvider(ctx, ch, "", poll)
	if err != nil {
		return nil, err
	}
	app, ok := a.Channel.(channels.Chat)
	if !ok {
		return nil, domain.ErrForbidden
	}
	return app, nil
}

// LinkChat returns a link to the user's private chat, with its code. Given the code, it returns the
// account that pressed Start there, once it has.
func (c *Channels) LinkChat(ctx context.Context, user string, in core.ChatLink) (link, value string, err error) {
	if in.Code != "" {
		account, err := c.s.d.Store.LinkedAccount(ctx, user, id.Hash(in.Code))
		return "", account, err
	}
	kind, token := in.Kind, in.Token
	e, ok := channels.Providers.Lookup(kind)
	if !ok || e.Display.Chat == nil {
		return "", "", domain.ErrForbidden
	}
	setup := e.Display.Chat
	if in.ChannelID != "" {
		ch, err := c.s.d.Store.Channel(ctx, in.ChannelID)
		if err != nil {
			return "", "", err
		}
		if ch.UserID != user || string(ch.Kind) != kind {
			return "", "", domain.ErrForbidden
		}
		var cfg map[string]string
		if err := c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &cfg); err != nil {
			return "", "", err
		}
		token = cfg[setup.Token]
	}
	raw, _ := json.Marshal(map[string]string{setup.Token: token, setup.Address: setup.Unlinked})
	if err := e.Provider.Validate(raw); err != nil {
		return "", "", err
	}
	code := id.Token("link")
	digest := id.Hash(code)
	enc := integration.Seal(c.s.d.Box, "channel/"+digest, "", string(raw))
	app, err := c.s.Chat(ctx, domain.Channel{ID: digest, ConfigEnc: enc, UserID: user, Kind: domain.ChannelKind(kind)})
	if err != nil {
		return "", "", err
	}
	linker, ok := app.(channels.Linker)
	if !ok {
		return "", "", domain.ErrForbidden
	}
	if link, err = linker.Link(ctx, code); err != nil {
		return "", "", domain.Invalid("token", "the bot could not be reached. Check its token")
	}
	return link, code, c.s.d.Store.StartLink(ctx, store.ChatLink{Digest: digest, User: user, Kind: kind, Config: enc, Bot: kind + ":" + id.Hash(app.Account())})
}

// link makes a group count its owner's own account, which has just pressed Start in private.
func (c *Channels) link(ctx context.Context, by domain.Actor, ch domain.Channel, code string) error {
	if by != domain.UserActor(ch.UserID) {
		return domain.ErrForbidden
	}
	app, err := c.s.Chat(ctx, ch)
	if err != nil {
		return err
	}
	if _, account := app.Address(); account != "" {
		return nil
	}
	err = c.s.d.Store.LinkGroup(ctx, ch, ChatDestination(app), string(ch.Kind)+":"+id.Hash(app.Account()), id.Hash(code))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Conflict("That link is too old. Link your account again, then save.")
	}
	return err
}

// unlinked reports whether a channel is a group that nobody has linked, like one from before there
// was anything to link, or one from the config files.
func (c *Channels) unlinked(ctx context.Context, ch domain.Channel) bool {
	app, err := c.s.Chat(ctx, ch)
	if err != nil {
		return false
	}
	if _, account := app.Address(); account != "" {
		return false
	}
	member, err := c.s.d.Store.ChatMember(ctx, ch.ID, ChatDestination(app))
	return err == nil && member == ""
}

func (c *Channels) chatConsent(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) error {
	e, _ := channels.Providers.Lookup(string(ch.Kind))
	var old string
	if e.Display.Chat != nil && ch.ConfigEnc != "" {
		var err error
		if old, err = c.s.d.Box.Open("channel/"+ch.ID, ch.ConfigEnc); err != nil {
			return err
		}
	}
	on := e.Provider.Approvals(config)
	if on && by != domain.UserActor(ch.UserID) {
		return domain.ErrForbidden
	}
	if on == e.Provider.Approvals([]byte(old)) {
		return nil
	}
	return c.s.d.Store.AuditApprovals(ctx, by, ch, on)
}

// ChatDestination is stable across preference changes. A replacement bot or
// recipient must never inherit the old recipient's incidents.
func ChatDestination(app channels.Chat) string {
	address, _ := app.Address()
	return id.Hash(app.Account() + "\x00" + address)
}

func (c *Channels) chatOptions(ch *domain.Channel) {
	e, ok := channels.Providers.Lookup(string(ch.Kind))
	if !ok || e.Display.Chat == nil {
		return
	}
	var cfg map[string]string
	if c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &cfg) != nil {
		return
	}
	ch.ChatOptions = map[string]string{}
	for _, f := range e.Fields {
		if f.Type == "boolean" {
			value := cfg[f.Name]
			if value == "" {
				value = f.Default
			}
			if value == "" {
				value = "false"
			}
			ch.ChatOptions[f.Name] = value
		}
	}
	ch.Summary = "chat " + cfg[e.Display.Chat.Address]
}

// Allow just the switches to be edited without asking for the token again.
func (c *Channels) mergeChat(ch domain.Channel, raw json.RawMessage) (json.RawMessage, bool, error) {
	e, ok := channels.Providers.Lookup(string(ch.Kind))
	if !ok || e.Display.Chat == nil || ch.ConfigEnc == "" {
		return raw, false, nil
	}
	var patch, old map[string]string
	if err := json.Unmarshal(raw, &patch); err != nil {
		return nil, false, domain.Invalid("config", "use an object of channel settings")
	}
	if len(patch) == 0 {
		return raw, false, nil
	}
	for key := range patch {
		found := false
		for _, field := range e.Fields {
			if field.Name == key && field.Type == "boolean" {
				found = true
			}
		}
		if !found {
			return raw, false, nil
		}
	}
	if err := c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &old); err != nil {
		return nil, false, err
	}
	for k, v := range patch {
		old[k] = v
	}
	merged, err := json.Marshal(old)
	return merged, true, err
}

// PageButton reuses the original delivery token when the topic becomes available.
func (s *Service) PageButton(delivery string) string { return s.token(delivery) }
