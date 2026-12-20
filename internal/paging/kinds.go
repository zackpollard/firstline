package paging

import (
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"net/mail"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

func field(name, label, kind string) core.ChannelField {
	return core.ChannelField{Name: name, Label: label, Type: kind, Required: true}
}

func optional(name, label, kind string) core.ChannelField {
	return core.ChannelField{Name: name, Label: label, Type: kind}
}

func (c *Channels) Kinds() []core.ChannelKindInfo {
	var kinds []core.ChannelKindInfo
	add := func(kind domain.ChannelKind, name, description string, ack bool, fields ...core.ChannelField) {
		k := core.ChannelKindInfo{Kind: kind, Name: name, Description: description, CanAck: ack, Available: true, Fields: fields}
		if kind == domain.ChannelEmail && (c.s.d.Mailer == nil || !c.s.d.Mailer.Enabled()) {
			k.Available = false
			k.Unavailable = "Email needs an SMTP server."
		}
		kinds = append(kinds, k)
	}
	add(domain.ChannelPushover, "Pushover", "Repeats until acknowledged.", true, field("token", "Application token", "secret"), field("user", "User key", "secret"), optional("device", "Device", "text"))
	server := optional("server", "Server", "url")
	server.Default = "https://ntfy.sh"
	add(domain.ChannelNtfy, "ntfy", "Publish to a topic with a token or a username and password.", false, server, field("topic", "Topic", "text"), optional("token", "Access token", "secret"), optional("username", "Username", "text"), optional("password", "Password", "secret"))
	add(domain.ChannelTelegram, "Telegram", "A bot message with an acknowledgement button.", true, field("botToken", "Bot token", "secret"), field("chatId", "Numeric chat ID", "text"))
	add(domain.ChannelEmail, "Email", "Send a text and HTML email.", false, field("to", "Email address", "email"))
	add(domain.ChannelWebPush, "Web Push", "Send to this browser's push subscription.", false, field("endpoint", "Subscription endpoint", "url"), field("keys.auth", "Authentication key", "secret"), field("keys.p256dh", "Browser public key", "text"), optional("expirationTime", "Expiration time", "number"))
	twilio := []core.ChannelField{field("accountSid", "Account SID", "text"), field("authToken", "Auth token", "secret"), field("from", "From", "phone"), field("to", "To", "phone")}
	add(domain.ChannelTwilioSMS, "Twilio SMS", "Send a text message.", false, twilio...)
	add(domain.ChannelTwilioVoice, "Twilio Voice", "Call and ask the recipient to press 1.", true, twilio...)
	add(domain.ChannelDiscord, "Discord", "Post to a Discord channel.", false, field("url", "Webhook URL", "secret"))
	add(domain.ChannelSlack, "Slack", "Post to a Slack channel.", false, field("url", "Webhook URL", "secret"))
	add(domain.ChannelWebhook, "Webhook", "Send signed JSON to an HTTP endpoint.", false, field("url", "Webhook URL", "url"), field("secret", "Signing secret", "secret"))
	return kinds
}

var (
	topic   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	phone   = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)
	account = regexp.MustCompile(`^[a-zA-Z0-9]+$`)
	bot     = regexp.MustCompile(`^[A-Za-z0-9_:-]+$`)
)

func endpoint(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

func subscription(raw json.RawMessage) (webpush.Subscription, error) {
	var sub webpush.Subscription
	if json.Unmarshal(raw, &sub) != nil || !endpoint(sub.Endpoint) {
		return sub, domain.Invalid("endpoint", "use a browser push endpoint")
	}
	// A console form may submit the dotted field names directly.
	if sub.Keys == (webpush.Keys{}) {
		var fields struct {
			Auth   string `json:"keys.auth"`
			P256dh string `json:"keys.p256dh"`
		}
		if json.Unmarshal(raw, &fields) != nil {
			return sub, domain.Invalid("keys", "use the keys from the browser subscription")
		}
		sub.Keys = webpush.Keys{Auth: fields.Auth, P256dh: fields.P256dh}
	}
	decode := func(v string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(v, "="))
		if err != nil {
			return nil
		}
		return b
	}
	if _, err := ecdh.P256().NewPublicKey(decode(sub.Keys.P256dh)); err != nil || len(decode(sub.Keys.Auth)) != 16 {
		return sub, domain.Invalid("keys", "use the keys from the browser subscription")
	}
	return sub, nil
}

func (c *Channels) validate(kind domain.ChannelKind, raw json.RawMessage) (string, error) {
	for _, k := range c.Kinds() {
		if k.Kind != kind {
			continue
		}
		if kind == domain.ChannelWebPush {
			_, err := subscription(raw)
			return k.Name, err
		}
		var cfg map[string]string
		if json.Unmarshal(raw, &cfg) != nil || cfg == nil {
			return "", domain.Invalid("config", "use an object of channel settings")
		}
		if len(cfg) > len(k.Fields) {
			return "", domain.Invalid("config", "unknown channel setting")
		}
		count := 0
		for _, f := range k.Fields {
			v, ok := cfg[f.Name]
			if ok {
				count++
			}
			if f.Required && strings.TrimSpace(v) == "" {
				return "", domain.Invalid(f.Name, "is required")
			}
			if v == "" {
				continue
			}
			if strings.ContainsAny(v, "\r\n\x00") {
				return "", domain.Invalid(f.Name, "use a single line")
			}
			switch {
			case f.Name == "url" || f.Type == "url":
				if !endpoint(v) {
					return "", domain.Invalid(f.Name, "use an HTTP or HTTPS address without credentials")
				}
			case f.Type == "phone":
				if !phone.MatchString(v) {
					return "", domain.Invalid(f.Name, "include the country code starting with +")
				}
			case f.Type == "email":
				if _, err := mail.ParseAddress(v); err != nil {
					return "", domain.Invalid(f.Name, "use a valid email address")
				}
			}
		}
		if count != len(cfg) {
			return "", domain.Invalid("config", "unknown channel setting")
		}
		switch kind {
		case domain.ChannelNtfy:
			if !topic.MatchString(cfg["topic"]) {
				return "", domain.Invalid("topic", "use letters, digits, underscores or hyphens")
			}
			if (cfg["username"] == "") != (cfg["password"] == "") || cfg["token"] != "" && cfg["username"] != "" {
				return "", domain.Invalid("config", "use a token or a username and password")
			}
			if strings.Contains(cfg["server"], "?") {
				return "", domain.Invalid("server", "remove the query string")
			}
		case domain.ChannelTelegram:
			chat, err := strconv.ParseInt(cfg["chatId"], 10, 64)
			if err != nil || chat == 0 || strconv.FormatInt(chat, 10) != cfg["chatId"] {
				return "", domain.Invalid("chatId", "use a numeric chat ID")
			}
			if !bot.MatchString(cfg["botToken"]) {
				return "", domain.Invalid("botToken", "use a Telegram bot token")
			}
		case domain.ChannelTwilioSMS, domain.ChannelTwilioVoice:
			if !account.MatchString(cfg["accountSid"]) {
				return "", domain.Invalid("accountSid", "use a Twilio account SID")
			}
		}
		return k.Name, nil
	}
	return "", domain.Invalid("kind", "unknown channel kind")
}
