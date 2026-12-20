package paging

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channels struct{ s *Service }

func (s *Service) Channels() *Channels { return &Channels{s: s} }

func (c *Channels) clean(ch domain.Channel) domain.Channel {
	if ch.Kind == domain.ChannelWebPush {
		// A damaged subscription should still be visible so its owner can remove it.
		var sub webpush.Subscription
		if c.s.d.Box.OpenJSON("channel/"+ch.ID, ch.ConfigEnc, &sub) == nil && sub.Endpoint != "" {
			ch.EndpointHash = id.Hash(sub.Endpoint)
		}
	}
	ch.ConfigEnc, ch.HookHash = "", nil
	return ch
}

func (c *Channels) ForUser(ctx context.Context, userID string) ([]domain.Channel, error) {
	list, err := c.s.d.Store.Channels(ctx, userID)
	for n, ch := range list {
		list[n] = c.clean(ch)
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
			if old.Managed {
				return domain.ErrManaged
			}
			if old.Kind != ch.Kind || ch.UserID != "" && old.UserID != ch.UserID {
				return domain.Invalid("kind", "the owner and kind cannot change")
			}
			saved = old
		}
		saved.Name, saved.Position, saved.Enabled, saved.UrgentOnly = ch.Name, ch.Position, ch.Enabled, ch.UrgentOnly
		if len(config) > 0 || ch.ID == "" {
			summary, err := c.validate(saved.Kind, config)
			if err != nil {
				return err
			}
			saved.ConfigEnc = c.s.d.Box.Seal("channel/"+saved.ID, string(config))
			saved.Summary, saved.LastError, saved.TestedAt = summary, "", nil
		}
		return c.s.d.Store.PutChannel(ctx, &saved)
	})
	if err != nil {
		return nil, err
	}
	saved = c.clean(saved)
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

func (c *Channels) Test(ctx context.Context, channelID string) error {
	ch, err := c.s.d.Store.Channel(ctx, channelID)
	if err != nil {
		return err
	}
	provider, err := c.s.provider(ctx, ch, "")
	if err == nil {
		_, err = provider.Send(ctx, channels.Message{Title: "Firstline test", Body: "This channel can receive pages.", Final: true})
	}
	now := c.s.d.Clock.Now()
	if e := c.s.d.Store.PagingChannelResult(ctx, ch, problem(err), &now, errors.Is(err, channels.ErrExpired)); e != nil {
		return e
	}
	if err != nil {
		return domain.Invalid("channel", "%s", err)
	}
	return nil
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

func (s *Service) provider(ctx context.Context, ch domain.Channel, token string) (channels.Channel, error) {
	client, err := s.channelClient(ctx, ch.UserID)
	if err != nil {
		return nil, err
	}
	raw, err := s.d.Box.Open("channel/"+ch.ID, ch.ConfigEnc)
	if err != nil {
		return nil, err
	}
	if ch.Kind == domain.ChannelWebPush {
		sub, err := subscription([]byte(raw))
		if err != nil {
			return nil, err
		}
		private, public, err := s.vapid(ctx)
		if err != nil {
			return nil, err
		}
		return channels.WebPush{Client: client, Subscription: sub, Private: private, Public: public, Subscriber: s.d.PublicURL.String()}, nil
	}
	var cfg map[string]string
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return nil, errors.New("invalid stored channel settings")
	}
	switch ch.Kind {
	case domain.ChannelPushover:
		return channels.Pushover{Client: client, Token: cfg["token"], User: cfg["user"], Device: cfg["device"]}, nil
	case domain.ChannelNtfy:
		server := cfg["server"]
		if server == "" {
			server = "https://ntfy.sh"
		}
		return channels.Ntfy{Client: client, Server: server, Topic: cfg["topic"], Token: cfg["token"], Username: cfg["username"], Password: cfg["password"]}, nil
	case domain.ChannelTelegram:
		return channels.Telegram{Client: client, Token: cfg["botToken"], ChatID: cfg["chatId"]}, nil
	case domain.ChannelEmail:
		return channels.Email{Mailer: s.d.Mailer, To: cfg["to"]}, nil
	case domain.ChannelTwilioSMS, domain.ChannelTwilioVoice:
		return channels.Twilio{Client: client, Voice: ch.Kind == domain.ChannelTwilioVoice, Account: cfg["accountSid"], Token: cfg["authToken"], From: cfg["from"], To: cfg["to"], Hook: s.d.PublicURL.JoinPath("hooks", string(ch.Kind), token).String()}, nil
	case domain.ChannelDiscord:
		return channels.Discord{Client: client, URL: cfg["url"]}, nil
	case domain.ChannelSlack:
		return channels.Slack{Client: client, URL: cfg["url"]}, nil
	case domain.ChannelWebhook:
		return channels.Webhook{Client: client, Clock: s.d.Clock, URL: cfg["url"], Secret: cfg["secret"]}, nil
	}
	return nil, errors.New("unknown channel kind")
}
