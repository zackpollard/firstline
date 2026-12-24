// Package slack brings incidents to Slack, through a bot that people talk to or a webhook that only
// posts pages.
package slack

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"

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
			Kind: "slack", Name: "Slack", Description: "Work an incident and talk to the responder in Slack.", Docs: "docs/slack.md",
			Fields: []integration.Field{
				{Name: "appToken", Label: "App-level token", Type: "secret", Secret: true, Required: true, Help: "Starts with xapp-."},
				{Name: "botToken", Label: "Bot token", Type: "secret", Secret: true, Required: true, Help: "Starts with xoxb-."},
				{Name: "channel", Label: "Channel or account", Type: "text", Required: true, Help: "The ID of a channel that the bot is in, or your own once you’ve linked it."},
				{Name: "topics", Label: "One thread per incident", Type: "boolean", Default: "true", Help: "Everything about an incident goes under its card. Otherwise it goes in the channel."},
				{Name: "everyIncident", Label: "Every incident", Type: "boolean", Help: "Also shows the ones that don’t need you. Slack has no silent messages: in a channel only a page mentions you, but in your private chat each message makes a sound. So use this in a channel."},
				{Name: "approve", Label: "Approve from this chat", Type: "boolean", Help: "Anyone who can use this Slack account on an unlocked phone or computer can approve."},
				// The address holds the credential, so it's a secret.
				integration.Required("url", "Webhook URL", "secret"),
			},
			Capabilities: []integration.Capability{{Name: "ack"}, {Name: "chat"}},
			Display: integration.Display{
				Icon: "message",
				Ways: []integration.Way{
					{Label: "a bot", Help: "Buttons, threads and answers. Firstline connects to Slack, so Slack doesn’t have to reach it.", Fields: []string{"appToken", "botToken", "channel", "topics", "everyIncident", "approve"}, Steps: []integration.Step{
						{Say: "[Make an app in Slack](" + newApp() + "). Choose your workspace and press **Create**. The form has all that Firstline needs. If it’s empty, choose **From a manifest** and paste this.", Code: &integration.Code{Label: "App manifest", Text: manifest}},
						{Say: "Under **Basic Information → App-Level Tokens**, generate a token with the scope `connections:write`. That’s the app-level token."},
						{Say: "Under **OAuth & Permissions**, install the app to your workspace. Then copy the bot token."},
						{Say: "To use a channel, send this there. Your private chat with the bot doesn’t need it.", Code: &integration.Code{Label: "Invitation", Text: "/invite @Firstline"}},
					}},
					{Label: "a webhook address", Help: "Only posts pages. A page links to where you can acknowledge it.", Fields: []string{"url"}},
				},
				Chat: &integration.ChatSetup{Address: "channel", Unlinked: "U00000000", Approval: "approve", Help: "Open the bot in Slack and send it the code. For a channel, link your account first and then choose the channel.", Rooms: true},
			},
		},
		Example: `{"appToken":"xapp-private-value","botToken":"xoxb-private-value","channel":"C0123456789"}`,
		Others:  []string{`{"url":"https://example.invalid/private-value"}`},
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			if cfg["url"] != "" {
				return Channel{Client: s.HTTP(), URL: cfg["url"]}
			}
			return bot{Runtime: s, pacer: s.Pacer, appToken: cfg["appToken"], token: cfg["botToken"], address: cfg["channel"], flat: cfg["topics"] == "false", approve: cfg["approve"] == "true", every: cfg["everyIncident"] == "true", off: new(atomic.Bool)}
		},
		Check: check,
		// JSON can need six bytes for a character, and Slack counts characters.
		Longest: 6*(longest+shortest) + 4096,
	}
}
