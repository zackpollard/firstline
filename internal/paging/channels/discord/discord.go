// Package discord posts pages to a Discord channel.
package discord

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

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

// formatting is what Discord could take for Markdown. A link has to stay as it is.
var formatting = regexp.MustCompile("https?://\\S+|[\\\\*_~`|<>#\\[\\]]")

const bar = "│ " // starts each line of a script in an approval

// readable is the whole message. If it has a script, that goes in a code block, because Discord hides
// what's between two || and swallows pairs of * and _. Those in the text around it could also pair up
// with one in the script, so they're escaped.
func readable(m channels.Message) string {
	text := m.Linked()
	if !strings.Contains("\n"+text, "\n"+bar) {
		return text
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
			line = formatting.ReplaceAllStringFunc(line, func(s string) string {
				if len(s) > 1 {
					return s
				}
				return `\` + s
			})
		}
		b.WriteString(line + "\n")
	}
	if inScript {
		b.WriteString("```")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "discord", Name: "Discord", Description: "Post to a Discord channel.", Docs: "docs/integrations.md#channels",
			// The address holds the credential, so it's a secret.
			Fields:  []integration.Field{integration.Required("url", "Webhook URL", "secret")},
			Display: integration.Display{Icon: "message"},
		},
		Example: `{"url":"https://example.invalid/private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), URL: cfg["url"]}
		},
		Check: channels.SecretURL("url"),
		// JSON can need six bytes for a character, and Discord counts characters.
		Longest: 6*2000 + 1024,
	}
}
