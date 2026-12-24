// Package slack brings incidents to Slack with a bot, or only sends pages through a webhook. The bot
// opens its connection itself, so nothing has to reach Firstline from outside.
package slack

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// Channel is an incoming webhook.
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

var (
	channelID = regexp.MustCompile(`^[CG][A-Z0-9]{5,}$`)
	accountID = regexp.MustCompile(`^[UW][A-Z0-9]{5,}$`)
	token     = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)
)

func check(cfg map[string]string) error {
	if cfg["url"] != "" {
		return channels.SecretURL("url")(cfg)
	}
	for _, t := range []struct{ field, start, name string }{{"appToken", "xapp-", "app-level token"}, {"botToken", "xoxb-", "bot token"}} {
		if !strings.HasPrefix(cfg[t.field], t.start) || !token.MatchString(cfg[t.field]) {
			return integration.Invalid(t.field, "use the %s, which starts with %s", t.name, t.start)
		}
	}
	if !channelID.MatchString(cfg["channel"]) && !accountID.MatchString(cfg["channel"]) {
		return integration.Invalid("channel", "use the ID of a channel, such as C0123456789, or link your account")
	}
	return nil
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "slack", Name: "Slack", Description: "Work an incident and talk to the responder in chat.", Docs: "docs/slack.md",
			Fields: []integration.Field{
				{Name: "appToken", Label: "App-level token", Type: "secret", Secret: true, Required: true, Help: "Starts with xapp-."},
				{Name: "botToken", Label: "Bot token", Type: "secret", Secret: true, Required: true, Help: "Starts with xoxb-."},
				{Name: "channel", Label: "Channel or account", Type: "text", Required: true, Help: "Fills itself in when you link your account or choose a chat. It’s the ID of the channel or the account."},
				{Name: "topics", Label: "One thread per incident", Type: "boolean", Default: "true", Help: "Everything about an incident goes under its card, and not into the chat itself."},
				{Name: "everyIncident", Label: "Every incident", Type: "boolean", Help: "Also shows the ones that don’t need you. Slack has no silent messages, so use this in a channel, where only a page mentions you. In your private chat each message makes a sound."},
				{Name: "approve", Label: "Approve from this chat", Type: "boolean", Help: "Anyone who can use this Slack account on an unlocked phone or computer can approve."},
				// The address holds the credential, so it's a secret.
				integration.Required("url", "Webhook URL", "secret"),
			},
			Capabilities: []integration.Capability{{Name: "ack"}, {Name: "chat"}},
			Display: integration.Display{
				Icon: "message",
				Ways: []integration.Way{
					{Label: "a bot", Help: "Cards, buttons and answers. Firstline connects to Slack by itself, so nothing has to reach it from outside.", Fields: []string{"appToken", "botToken", "channel", "topics", "everyIncident", "approve"}, Steps: []integration.Step{
						{Say: "[Make an app in Slack](" + newApp() + "). Choose your workspace and press **Create**. The form has all that Firstline needs. If it’s empty, choose **From a manifest** and paste this.", Code: &integration.Code{Label: "App manifest", Text: manifest}},
						{Say: "Under **Basic Information → App-Level Tokens**, generate a token with the scope `connections:write`. That’s the app-level token."},
						{Say: "Under **OAuth & Permissions**, install the app to your workspace. Then copy the bot token."},
						{Say: "To use a channel, send this there. Your private chat with the bot doesn’t need it.", Code: &integration.Code{Label: "Invitation", Text: "/invite @Firstline"}},
					}},
					{Label: "a webhook address", Help: "Only sends pages. Each links to where you can acknowledge it.", Fields: []string{"url"}},
				},
				Chat: &integration.ChatSetup{Address: "channel", Unlinked: "U00000000", Approval: "approve", Help: "The link opens the bot in Slack. Send it the code there. For a channel, link your account first and choose the channel after that.", Rooms: true},
			},
		},
		Example: `{"appToken":"xapp-private-value","botToken":"xoxb-private-value","channel":"C0123456789"}`,
		Others:  []string{`{"url":"https://example.invalid/private-value"}`},
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			if cfg["url"] != "" {
				return Channel{Client: s.HTTP(), URL: cfg["url"]}
			}
			return bot{Runtime: s, pacer: s.Pacer, appToken: cfg["appToken"], token: cfg["botToken"], address: cfg["channel"], flat: cfg["topics"] == "false", approve: cfg["approve"] == "true", every: cfg["everyIncident"] == "true", off: new(atomic.Bool), ahead: new(atomic.Pointer[time.Duration])}
		},
		Check: check,
		// JSON can need six bytes for a character, and Slack counts characters.
		Longest: 6*(longest+shortest) + 4096,
	}
}
