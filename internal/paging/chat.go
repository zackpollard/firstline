package paging

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/store"
)

// Chat opens a channel that's a conversation. It's ErrForbidden for one that only sends pages, which
// for some kinds depends on how it was connected.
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

// LinkCode reports whether a text is a code from LinkChat.
func LinkCode(text string) bool {
	return len(text) == len(id.Token("link")) && strings.HasPrefix(text, "link")
}

// bot opens the bot of a chat that somebody sets up. It has no address yet.
func (c *Channels) bot(ctx context.Context, user string, in core.ChatSetup) (domain.Channel, channels.Chat, error) {
	var none domain.Channel
	e, ok := channels.Providers.Lookup(in.Kind)
	if !ok || e.Display.Chat == nil {
		return none, nil, domain.ErrForbidden
	}
	cfg := maps.Clone(in.Config)
	if in.ChannelID != "" {
		ch, err := c.s.d.Store.Channel(ctx, in.ChannelID)
		if err != nil {
			return none, nil, err
		}
		if ch.UserID != user || string(ch.Kind) != in.Kind {
			return none, nil, domain.ErrForbidden
		}
		cfg = nil
		if err := c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &cfg); err != nil {
			return none, nil, err
		}
	}
	if cfg == nil {
		cfg = map[string]string{}
	}
	cfg[e.Display.Chat.Address] = e.Display.Chat.Unlinked
	raw, _ := json.Marshal(cfg)
	if err := e.Provider.Validate(raw); err != nil {
		return none, nil, err
	}
	code := id.Token("link")
	ch := domain.Channel{ID: id.Hash(code), UserID: user, Kind: domain.ChannelKind(in.Kind), LinkCode: code}
	ch.ConfigEnc = integration.Seal(c.s.d.Box, "channel/"+ch.ID, "", string(raw))
	app, err := c.s.Chat(ctx, ch)
	return ch, app, err
}

// unreachable says what's wrong with a bot that somebody sets up, in the app's words if it knows.
func unreachable(err error) error {
	if problem, ok := errors.AsType[channels.ChatProblem](err); ok {
		return domain.Invalid("config", "%s", problem)
	}
	return domain.Invalid("config", "the bot could not be reached. Check its token")
}

// LinkChat starts to link somebody's account to a chat. They show whose it is in the app.
func (c *Channels) LinkChat(ctx context.Context, user string, in core.ChatSetup) (core.ChatLink, error) {
	var link core.ChatLink
	ch, app, err := c.bot(ctx, user, in)
	if err != nil {
		return link, err
	}
	linker, ok := app.(channels.Linker)
	if !ok {
		return link, domain.ErrForbidden
	}
	invite, err := linker.Link(ctx, ch.LinkCode)
	if err != nil {
		return link, unreachable(err)
	}
	link = core.ChatLink{URL: invite.URL, Text: invite.Text, Code: ch.LinkCode}
	return link, c.s.d.Store.StartLink(ctx, store.ChatLink{Digest: ch.ID, User: user, Kind: in.Kind, Config: ch.ConfigEnc, Bot: in.Kind + ":" + id.Hash(app.Account())})
}

// LinkedChat is the account that a code was used from, once it was.
func (c *Channels) LinkedChat(ctx context.Context, user, code string) (string, error) {
	return c.s.d.Store.LinkedAccount(ctx, user, id.Hash(code))
}

// ChatRooms lists where a bot can post, for an app that says so. For the others somebody has to find
// the ID of their chat.
func (c *Channels) ChatRooms(ctx context.Context, user string, in core.ChatSetup) (core.ChatRooms, error) {
	out := core.ChatRooms{Rooms: []core.ChatRoom{}}
	_, app, err := c.bot(ctx, user, in)
	if err != nil {
		return out, err
	}
	finder, ok := app.(channels.Finder)
	if !ok {
		return out, nil
	}
	found, err := finder.Find(ctx)
	if err != nil {
		return out, unreachable(err)
	}
	out.Add = found.Add
	for _, r := range found.Rooms {
		out.Rooms = append(out.Rooms, core.ChatRoom{ID: r.ID, Name: channels.Headline(r.Name)})
	}
	return out, nil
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
	if c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &cfg) != nil || cfg[e.Display.Chat.Address] == "" {
		return // or it's connected in a way that only sends pages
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
	if old[e.Display.Chat.Address] == "" { // which has no switches
		return raw, false, nil
	}
	for k, v := range patch {
		old[k] = v
	}
	merged, err := json.Marshal(old)
	return merged, true, err
}

// PageButton reuses the original delivery token when the topic becomes available.
func (s *Service) PageButton(delivery string) string { return s.token(delivery) }
