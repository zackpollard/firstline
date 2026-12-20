package channels

import (
	"context"
	"net/http"
)

type Discord struct {
	Client *http.Client
	URL    string
}

func (d Discord) Send(ctx context.Context, m Message) (Result, error) {
	return Result{}, post(ctx, d.Client, d.URL, map[string]any{"content": m.linked(), "allowed_mentions": map[string][]string{"parse": {}}}, nil)
}
