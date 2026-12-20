package channels

import (
	"context"
	"net/http"
	"strings"
)

type Slack struct {
	Client *http.Client
	URL    string
}

// Slack acts on <!channel> and <url|text> even with mrkdwn off.
var slackText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func (s Slack) Send(ctx context.Context, m Message) (Result, error) {
	text := m.fit(4000, characters, func(m Message) string { return slackText.Replace(m.linked()) })
	return Result{}, post(ctx, s.Client, s.URL, map[string]any{"text": text, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}, nil)
}
