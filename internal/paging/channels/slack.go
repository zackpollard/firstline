package channels

import (
	"context"
	"net/http"
)

type Slack struct {
	Client *http.Client
	URL    string
}

func (s Slack) Send(ctx context.Context, m Message) (Result, error) {
	return Result{}, post(ctx, s.Client, s.URL, map[string]any{"text": m.linked(), "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}, nil)
}
