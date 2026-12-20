// Package channels sends notifications without exposing credentials or provider responses.
package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/zackpollard/firstline/internal/outbound"
)

type Message struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	AckURL string `json:"ackUrl,omitempty"`
	Urgent bool   `json:"urgent"`
	Final  bool   `json:"final"`
}

func (m Message) text() string {
	text := m.Title + "\n" + m.Body
	if m.URL != "" {
		text += "\n" + m.URL
	}
	return text
}

func (m Message) linked() string {
	text := m.text()
	if m.AckURL != "" {
		text += "\nAcknowledge: " + m.AckURL
	}
	return text
}

type Result struct{ Ref string }
type Channel interface {
	Send(context.Context, Message) (Result, error)
}

var errInvalidReply = errors.New("the provider did not confirm the request")
var errTransport = errors.New("could not reach the provider")

type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("the provider returned HTTP %d", e) }

func transport(err error) error {
	switch {
	case errors.Is(err, outbound.ErrPrivate):
		return outbound.ErrPrivate
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the provider timed out")
	case errors.Is(err, context.Canceled):
		return context.Canceled
	default:
		return errTransport
	}
}

func request(ctx context.Context, client *http.Client, method, endpoint, content string, body []byte, headers map[string]string, response any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("the provider address is invalid")
	}
	if content != "" {
		req.Header.Set("Content-Type", content)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := client.Do(req)
	if err != nil {
		return transport(err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return StatusError(res.StatusCode)
	}
	if response != nil && json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(response) != nil {
		return errInvalidReply
	}
	return nil
}

const form = "application/x-www-form-urlencoded"

func post(ctx context.Context, client *http.Client, endpoint string, data, response any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return errors.New("could not encode the notification")
	}
	return request(ctx, client, http.MethodPost, endpoint, "application/json", b, nil, response)
}
