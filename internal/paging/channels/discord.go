package channels

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

type Discord struct {
	Client *http.Client
	URL    string
}

func (d Discord) Send(ctx context.Context, m Message) (Result, error) {
	u, err := url.Parse(d.URL)
	if err != nil {
		return Result{}, errors.New("the Discord webhook URL is invalid")
	}
	// Unless it's asked to wait, Discord reports success for a message it drops.
	query := u.Query()
	query.Set("wait", "true")
	u.RawQuery = query.Encode()
	return Result{}, post(ctx, d.Client, u.String(), map[string]any{"content": m.fit(2000, characters, Message.linked), "allowed_mentions": map[string][]string{"parse": {}}}, nil)
}
