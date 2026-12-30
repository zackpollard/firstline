// Package discord brings incidents to Discord with a bot, or only sends pages through a webhook. The
// bot opens its connection itself, so nothing has to reach Firstline from outside.
package discord

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// Channel is a webhook.
type Channel struct {
	Client integration.HTTP
	URL    string
}

func (d Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	u, err := url.Parse(d.URL)
	if err != nil {
		return channels.Result{}, errors.New("the Discord webhook URL is invalid")
	}
	// Unless it's asked to wait, Discord reports success for a message it drops.
	query := u.Query()
	query.Set("wait", "true")
	u.RawQuery = query.Encode()
	return channels.Result{}, channels.Post(ctx, d.Client, u.String(), map[string]any{"content": m.Fit(2000, channels.Characters, readable), "allowed_mentions": map[string][]string{"parse": {}}}, nil)
}

// formatting is what Discord could take for Markdown. A link has to stay as it is. For Discord it ends
// before a <, so what comes after that could be another one.
var formatting = regexp.MustCompile("https?://[^\\s<]+|[\\\\*_~`|<>#\\[\\]]")

// brackets is what could turn a text into a link even in a page without a script: the
// backslash too, or \\[x\\](url) becomes one again. A link has to stay as it is.
var brackets = regexp.MustCompile(`https?://[^\s<]+|[\\\[\]]`)

// escapeMarks puts a backslash before each character the regexp found on its own; a longer
// match is a link, which stays as it is.
func escapeMarks(line string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(line, func(s string) string {
		if len(s) > 1 {
			return s
		}
		return `\` + s
	})
}

const bar = "│ " // starts each line of a script in an approval

// readable is the whole message. If it has a script, that goes in a code block, because Discord hides
// what's between two || and swallows pairs of * and _. Those in the text around it could also pair up
// with one in the script, so they're escaped. Brackets and the backslash are escaped whether or not
// there is a script: an app's text is never a link.
func readable(m channels.Message) string {
	text := m.Linked()
	if !strings.Contains("\n"+text, "\n"+bar) {
		return escapeMarks(text, brackets)
	}
	var b strings.Builder
	inScript := false
	for line := range strings.SplitSeq(text, "\n") {
		if starts := strings.HasPrefix(line, bar); starts != inScript {
			b.WriteString("```\n")
			inScript = starts
		}
		if inScript && strings.Contains(line, "```") {
			line = strings.ReplaceAll(line, "``", "`\u200b`") // three would end the block
		} else if !inScript {
			line = escapeMarks(line, formatting)
		}
		b.WriteString(line + "\n")
	}
	if inScript {
		b.WriteString("```")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// address is the ID of a channel, or @ and the ID of the account that a private chat is with.
var address = regexp.MustCompile(`^@?[1-9][0-9]{16,19}$`)

// nobody has more digits than an ID can have.
const nobody = "@99999999999999999999"

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "discord", Name: "Discord", Description: "Work an incident and talk to the responder in chat.", Docs: "docs/discord.md",
			Fields: []integration.Field{
				integration.Required("botToken", "Bot token", "secret"),
				{Name: "channel", Label: "Channel or account", Type: "text", Required: true, Help: "Fills itself in when you link your account or choose a chat. It’s the ID of the channel, or @ and the ID of the account."},
				{Name: "topics", Label: "One thread per incident", Type: "boolean", Default: "true", Help: "Everything about an incident goes under its card, and not into the chat itself. A private chat has no threads."},
				{Name: "everyIncident", Label: "Every incident", Type: "boolean", Help: "Also shows the ones that don’t need you, without a sound."},
				{Name: "approve", Label: "Approve from this chat", Type: "boolean", Help: "Anyone who can use this Discord account on an unlocked phone or computer can approve."},
				// The address holds the credential, so it's a secret.
				integration.Required("url", "Webhook URL", "secret"),
			},
			Capabilities: []integration.Capability{{Name: "ack"}, {Name: "chat"}},
			Display: integration.Display{
				Icon: "message",
				Ways: []integration.Way{
					{
						Label: "a bot", Help: "Cards, buttons and answers. Firstline connects to Discord by itself, so nothing has to reach it from outside.", Fields: []string{"botToken", "channel", "topics", "everyIncident", "approve"},
						Steps: []integration.Step{
							{Say: "[Make an app in Discord](https://discord.com/developers/applications). Press **New Application** and name it Firstline."},
							{Say: "Under **Installation**, set **Install Link** to **None**. Then turn off **Public Bot** under **Bot**, so nobody else can add the bot to a server of theirs."},
							{Say: "Under **Bot**, press **Reset Token** and copy the bot token."},
							{Say: "To use a private channel, add the bot to it in the channel’s settings, once it’s in your server. Your private chat with the bot doesn’t need it."},
						},
					},
					{Label: "a webhook address", Help: "Only sends pages. Each links to where you can acknowledge it.", Fields: []string{"url"}},
				},
				Chat: &integration.ChatSetup{
					Address: "channel", Unlinked: nobody, Approval: "approve", Rooms: true,
					Help: "The link adds the bot to your server, or opens its profile if it’s there already. Open its private chat from its name and send it the code. For a channel, link your account first and choose the channel after that.",
				},
			},
		},
		Example: `{"botToken":"private-value","channel":"100000000000000001"}`,
		Others:  []string{`{"url":"https://example.invalid/private-value"}`},
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			if cfg["url"] != "" {
				return Channel{Client: s.HTTP(), URL: cfg["url"]}
			}
			return bot{
				Runtime: s, pacer: s.Pacer, token: cfg["botToken"], address: cfg["channel"], session: &session{},
				flat: cfg["topics"] == "false", approve: cfg["approve"] == "true", every: cfg["everyIncident"] == "true",
			}
		},
		Check: func(cfg map[string]string) error {
			if cfg["url"] != "" {
				return channels.SecretURL("url")(cfg)
			}
			if !address.MatchString(cfg["channel"]) {
				return integration.Invalid("channel", "use the ID of a channel, such as 100000000000000001, or link your account")
			}
			if strings.ContainsFunc(cfg["botToken"], unicode.IsSpace) {
				return integration.Invalid("botToken", "use the bot token, which has no spaces in it")
			}
			return nil
		},
		// JSON can need six bytes for a character, and Discord counts characters.
		Longest: 6*longestText + 1024,
	}
}
