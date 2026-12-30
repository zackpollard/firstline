package paging

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
)

type Channels struct{ s *Service }

func (s *Service) Channels() *Channels { return &Channels{s: s} }

func (c *Channels) clean(ctx context.Context, ch domain.Channel) domain.Channel {
	if e, ok := channels.Providers.Lookup(string(ch.Kind)); ok && e.Has("subscription") {
		// A damaged subscription should still be visible so its owner can remove it.
		var sub webpush.Subscription
		if c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &sub) == nil && sub.Endpoint != "" {
			ch.EndpointHash = id.Hash(sub.Endpoint)
		}
		if d, err := c.s.d.Store.Device(ctx, ch.ID); err == nil {
			ch.Device = &d
		}
	}
	c.chatOptions(&ch)
	ch.Unlinked = c.unlinked(ctx, ch)
	ch.ConfigEnc, ch.HookHash = "", nil
	return ch
}

func (c *Channels) ForUser(ctx context.Context, userID string) ([]domain.Channel, error) {
	list, err := c.s.d.Store.Channels(ctx, userID)
	for n, ch := range list {
		list[n] = c.clean(ctx, ch)
	}
	return list, err
}

func (c *Channels) Create(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error) {
	ch.ID = ""
	return c.put(ctx, by, ch, config)
}

func (c *Channels) Update(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error) {
	if ch.ID == "" {
		return nil, domain.ErrNotFound
	}
	return c.put(ctx, by, ch, config)
}

func (c *Channels) put(ctx context.Context, by domain.Actor, ch domain.Channel, config json.RawMessage) (*domain.Channel, error) {
	if strings.TrimSpace(ch.Name) == "" {
		return nil, domain.Invalid("name", "is required")
	}
	saved := domain.Channel{ID: id.New("chn"), UserID: ch.UserID, Kind: ch.Kind}
	err := c.s.edit(ctx, by, "channel", "put", &saved.ID, &saved.Name, func(ctx context.Context) error {
		if ch.ID != "" {
			old, err := c.s.d.Store.Channel(ctx, ch.ID)
			if err != nil {
				return err
			}
			if old.Managed && (ch.LinkCode == "" || len(config) > 0) {
				return domain.ErrManaged
			}
			if old.Kind != ch.Kind || ch.UserID != "" && old.UserID != ch.UserID {
				return domain.Invalid("kind", "the owner and kind cannot change")
			}
			saved = old
		}
		if saved.Managed { // who it's linked to isn't in the files
			return c.link(ctx, by, saved, ch.LinkCode)
		}
		if saved.Enabled != ch.Enabled {
			if err := c.s.d.Store.DeviceSwitched(ctx, saved.ID); err != nil {
				return err
			}
		}
		saved.Name, saved.Position, saved.Enabled, saved.UrgentOnly = ch.Name, ch.Position, ch.Enabled, ch.UrgentOnly
		if len(config) > 0 || ch.ID == "" {
			config, switches, err := c.mergeChat(saved, config)
			if err != nil {
				return err
			}
			summary, err := c.validate(saved.Kind, config)
			if err != nil {
				return err
			}
			if err := c.chatConsent(ctx, by, saved, config); err != nil {
				return err
			}
			previous := saved.ConfigEnc
			saved.ConfigEnc = integration.Seal(c.s.d.Box, "channel/"+saved.ID, previous, string(config))
			if switches {
				if err := c.s.d.Store.SwitchChat(ctx, saved.ID, previous, saved.ConfigEnc); err != nil {
					return err
				}
			}
			if saved.ConfigEnc != previous { // whoever had this channel so far doesn't any more
				if err := c.s.d.Store.ForgetDevice(ctx, saved.ID); err != nil {
					return err
				}
			}
			saved.Summary, saved.LastError, saved.TestedAt = summary, "", nil
		}
		if err := c.s.d.Store.PutChannel(ctx, &saved); err != nil {
			return err
		}
		if ch.LinkCode != "" {
			return c.link(ctx, by, saved, ch.LinkCode)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	saved = c.clean(ctx, saved)
	return &saved, nil
}

func (c *Channels) Delete(ctx context.Context, by domain.Actor, channelID string) error {
	var name string
	return c.s.edit(ctx, by, "channel", "delete", &channelID, &name, func(ctx context.Context) error {
		ch, err := c.s.d.Store.Channel(ctx, channelID)
		if err != nil {
			return err
		}
		if ch.Managed {
			return domain.ErrManaged
		}
		name = ch.Name
		return c.s.d.Store.DeleteChannel(ctx, channelID)
	})
}

// test is as loud as an urgent page. A quieter one would arrive and prove nothing about the night.
var test = channels.Message{Title: "Firstline test", Body: "An urgent page comes like this, just as loud. If your phone stayed quiet, the list of your channels in Firstline says what to change.", Urgent: true, Final: true}

func (c *Channels) Test(ctx context.Context, channelID string) error {
	now := c.s.d.Clock.Now()
	return c.try(ctx, channelID, test, &now)
}

// SendPasskeyLink sends somebody to their profile the way a page would reach them. Whatever app opens that
// link opens the link to an approval too, and it may not have their passkeys. It isn't loud, so it's no test.
func (c *Channels) SendPasskeyLink(ctx context.Context, channelID string) error {
	return c.try(ctx, channelID, channels.Message{Title: "Try your passkey", Body: "Open this on the phone that pages reach, and press “Try my passkey”.",
		URL: c.s.d.PublicURL.JoinPath("app", "me").String() + "#passkeys", Final: true}, nil)
}

func (c *Channels) try(ctx context.Context, channelID string, m channels.Message, tested *time.Time) error {
	ch, err := c.s.d.Store.Channel(ctx, channelID)
	if err != nil {
		return err
	}
	refused, err := c.send(ctx, ch, m, tested)
	if refused != nil && err == nil {
		return domain.Invalid("channel", "%s", refused)
	}
	return err
}

// send is for a message that's about no incident. What went wrong with it is in the first error, and
// beside the channel. The second one means that this couldn't be written down.
func (c *Channels) send(ctx context.Context, ch domain.Channel, m channels.Message, tested *time.Time) (failed, err error) {
	provider, failed := c.s.provider(ctx, ch, "")
	if failed == nil {
		c.s.addressed(ctx, ch, c.s.testToken(ch.ID), &m)
		_, failed = provider.Send(ctx, m)
	}
	return failed, c.s.d.Store.PagingChannelResult(ctx, ch, problem(failed), tested, errors.Is(failed, channels.ErrExpired))
}

func problem(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func (c *Channels) WebPushKey(ctx context.Context) (string, error) {
	_, public, err := c.s.vapid(ctx)
	return public, err
}

func (s *Service) vapid(ctx context.Context) (string, string, error) {
	private, err := s.d.Secrets.Ensure(ctx, core.SecretVAPIDPrivateKey, func() (string, error) {
		key, _, err := webpush.GenerateVAPIDKeys()
		return key, err
	})
	if err != nil {
		return "", "", errors.New("could not load the browser push key")
	}
	raw, err := base64.RawURLEncoding.DecodeString(private)
	if err != nil {
		return "", "", errors.New("invalid browser push key")
	}
	key, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return "", "", errors.New("invalid browser push key")
	}
	return private, base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), nil
}

func (s *Service) channelClient(ctx context.Context, userID string) (*http.Client, error) {
	owner, err := s.d.Store.User(ctx, userID)
	if err != nil {
		return nil, errors.New("could not find the channel owner")
	}
	client := s.public
	if owner.Role == domain.RoleAdmin && !owner.Disabled {
		client = s.admin
	}
	return client, nil
}

// adapter is an open channel. What it says about a failure goes through safe before
// anything is done with it, because a provider's error can hold what it was given.
type adapter struct {
	channels.Channel
	kind    string
	secrets []string
}

func (a adapter) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	if _, ok := a.Channel.(channels.Chat); ok {
		m.Title = redact.StoredText(m.Title)
		m.Body = redact.StoredText(m.Body)
	}
	result, err := a.Channel.Send(ctx, m)
	return result, a.safe(err)
}

func (a adapter) safe(err error) error { return integration.Conceal(err, a.secrets...) }

// unsupported is a channel whose kind this version doesn't have. Trying again can't help.
type unsupported struct{ domain.UnknownKindError }

func newUnsupported(kind domain.ChannelKind) error {
	return &unsupported{domain.UnknownKindError{Field: "kind", What: "paging channel", Kind: string(kind)}}
}

func (unsupported) Is(target error) bool { return target == channels.ErrRefused }

func (s *Service) provider(ctx context.Context, ch domain.Channel, token string) (adapter, error) {
	return s.openProvider(ctx, ch, token, false)
}
func (s *Service) openProvider(ctx context.Context, ch domain.Channel, token string, poll bool) (adapter, error) {
	var a adapter
	e, ok := channels.Providers.Lookup(string(ch.Kind))
	if !ok {
		return a, newUnsupported(ch.Kind)
	}
	client, err := s.channelClient(ctx, ch.UserID)
	if err != nil {
		return a, err
	}
	// Whoever has a phone's key chooses where its messages go, and that's no admin's word. An address
	// that has changed since can have been a phone's too.
	if e.Has("subscription") {
		if own, err := s.d.Store.OwnAddress(ctx, ch); err != nil || !own {
			client = s.public
		}
	}
	if poll {
		if client == s.admin {
			client = s.pollAdmin
		} else {
			client = s.pollPublic
		}
	}
	raw, err := s.d.Box.Open("channel/"+ch.ID, ch.ConfigEnc)
	if err != nil {
		return a, err
	}
	setup := channels.Setup{Pacer: &s.pace, Runtime: integration.NewRuntime(client, s.d.Clock, s.d.Log)}
	if e.Has("callback") {
		setup.Hook = s.d.PublicURL.JoinPath("hooks", string(ch.Kind), token).String()
	}
	if e.Has("smtp") {
		setup.Mailer = s.d.Mailer
	}
	if e.Has("subscription") {
		setup.Private, setup.Public, err = s.vapid(ctx)
		if err != nil {
			return a, err
		}
		setup.Subscriber = s.d.PublicURL.String()
	}
	a.kind = e.Kind
	a.secrets = append(e.Provider.Secrets([]byte(raw)), token, setup.Private)
	a.Channel, err = e.Provider.Open(setup, []byte(raw))
	return a, a.safe(err)
}
