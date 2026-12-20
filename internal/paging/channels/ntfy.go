package channels

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
)

type Ntfy struct {
	Client                                   *http.Client
	Server, Topic, Token, Username, Password string
}

func basic(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}

func (n Ntfy) Send(ctx context.Context, m Message) (Result, error) {
	headers := map[string]string{"Title": headline(m.Title), "Priority": "5"}
	if m.URL != "" {
		headers["Click"] = m.URL
	}
	if m.AckURL != "" {
		headers["Actions"] = "view, Acknowledge, " + m.AckURL
	}
	if n.Token != "" {
		headers["Authorization"] = "Bearer " + n.Token
	} else if n.Username != "" {
		headers["Authorization"] = basic(n.Username, n.Password)
	}
	// ntfy turns a longer message into an attachment, which no phone shows.
	body := m.fit(4096, octets, Message.details)
	return Result{}, request(ctx, n.Client, http.MethodPost, strings.TrimRight(n.Server, "/")+"/"+n.Topic, "text/plain; charset=utf-8", []byte(body), headers, nil)
}
