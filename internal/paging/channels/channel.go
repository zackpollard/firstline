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
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/zackpollard/firstline/internal/outbound"
)

type Message struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	URL    string `json:"url"`
	AckURL string `json:"ackUrl,omitempty"`
	Urgent bool   `json:"urgent"`
	// Final means nobody has to respond, as with a test message.
	Final bool `json:"final"`
}

func (m Message) details() string {
	if m.URL == "" || strings.HasSuffix(m.Body, "\n"+m.URL) {
		return m.Body
	}
	return m.Body + "\n" + m.URL
}

func (m Message) text() string { return m.Title + "\n" + m.details() }

func (m Message) linked() string {
	if m.AckURL == "" {
		return m.text()
	}
	return m.text() + "\nAcknowledge: " + m.AckURL
}

const (
	// Pushover takes 250 characters, and a phone call says the title twice.
	longestTitle = 200
	shortened    = "…\n(Shortened. The incident room has the rest.)"
)

// headline makes a title one short line without control characters, which an
// alert's name can hold and which neither a header nor TwiML allows.
func headline(title string) string {
	words := strings.FieldsFunc(strings.ToValidUTF8(title, "?"), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	line := []rune(strings.Join(words, " "))
	if len(line) > longestTitle {
		return string(line[:longestTitle-1]) + "…"
	}
	return string(line)
}

// characters counts the way JavaScript does, which is never less than a provider counts.
func characters(text string) int {
	n := 0
	for _, r := range text {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func octets(text string) int { return len(text) }

// fit renders the message within the size a provider accepts, because one that's
// too long is refused and nobody is told. Only the body is cut, so the links stay.
func (m Message) fit(limit int, size func(string) int, render func(Message) string) string {
	m.Title = headline(m.Title)
	text := render(m)
	if size(text) <= limit {
		return text
	}
	body := []rune(m.Body)
	tooLong := sort.Search(len(body), func(n int) bool {
		m.Body = string(body[:n]) + shortened
		return size(render(m)) > limit
	})
	m.Body = string(body[:max(tooLong-1, 0)]) + shortened
	return render(m)
}

type Result struct{ Ref string }
type Channel interface {
	Send(context.Context, Message) (Result, error)
}

var errRefused = errors.New("the provider refused the request")
var errInvalidReply = errors.New("the provider did not confirm the request")
var errTransport = errors.New("could not reach the provider")

type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("the provider returned HTTP %d", e) }

// Refused reports whether asking again can't help. Pushover blocks callers that keep
// repeating what it refused.
func Refused(err error) bool {
	if errors.Is(err, errRefused) || errors.Is(err, ErrExpired) {
		return true
	}
	code, ok := errors.AsType[StatusError](err)
	return ok && code >= 400 && code < 500 && code != http.StatusRequestTimeout && code != http.StatusTooEarly && code != http.StatusTooManyRequests
}

type rateLimit struct {
	StatusError
	after string
}

func (e rateLimit) Unwrap() error { return e.StatusError }

func responseError(res *http.Response) error {
	code := StatusError(res.StatusCode)
	if code == http.StatusTooManyRequests {
		return rateLimit{code, res.Header.Get("Retry-After")}
	}
	return code
}

// RetryAfter accepts both forms of the HTTP header without exposing its value in logs.
func RetryAfter(err error, now time.Time) time.Duration {
	limit, ok := errors.AsType[rateLimit](err)
	if !ok {
		return 0
	}
	if seconds, err := strconv.ParseUint(limit.after, 10, 63); err == nil {
		return time.Duration(min(seconds, uint64((1<<63-1)/time.Second))) * time.Second
	}
	if at, err := http.ParseTime(limit.after); err == nil {
		return max(0, at.Sub(now))
	}
	return 0
}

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
		return responseError(res)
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
