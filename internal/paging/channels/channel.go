// Package channels sends notifications without exposing credentials or provider responses.
package channels

import (
	"bytes"
	"context"
	"encoding/base64"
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

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/redact"
)

type Message struct {
	State State     `json:"-"`
	Since time.Time `json:"-"`
	Title string    `json:"title"`
	Body  string    `json:"body"`
	URL   string    `json:"url"`
	// AckURL acknowledges it for whoever opens it, and Button is the value of a button that does so in
	// a chat, where the app says who pressed.
	AckURL string `json:"ackUrl,omitempty"`
	Button string `json:"-"`
	// ArrivedURL is where a device says that it showed the message, and SentAt is when it left.
	ArrivedURL string    `json:"-"`
	SentAt     time.Time `json:"-"`
	// Reports is set for a device that has said before that something arrived.
	Reports bool `json:"-"`
	Urgent  bool `json:"urgent"`
	// Final means nobody has to respond, as with a test message.
	Final bool `json:"final"`
	// CanWait allows a lower level than the loudest. It's only set for a page that isn't urgent and
	// reaches somebody within the hours they chose, so forgetting it is loud.
	CanWait bool `json:"-"`
	// Asks is the action that waits for approval, for a channel without room for the body.
	Asks string `json:"-"`
	// Account is who it's for in a group chat, once they have linked their account.
	Account string `json:"-"`
}

// Post is a page in a chat, with a button to acknowledge it.
func (m Message) Post() ChatPost {
	p := ChatPost{Kind: "page", Title: m.Title, Text: m.Body, Since: m.Since, State: m.State, For: m.Account}
	if m.Button != "" {
		p.Buttons = append(p.Buttons, Button{Label: "Acknowledge", Style: "primary", Value: m.Button})
	}
	if m.URL != "" {
		p.Buttons = append(p.Buttons, Button{Label: "Open", URL: m.URL})
	}
	return p
}

// Details is the body, and the link to the incident room unless the body ends with it.
func (m Message) Details() string {
	if m.URL == "" || strings.HasSuffix(m.Body, "\n"+m.URL) {
		return m.Body
	}
	return m.Body + "\n" + m.URL
}

// Text is the whole message without the link to acknowledge it, for a channel with a button.
func (m Message) Text() string { return m.Title + "\n" + m.Details() }

// Linked is the whole message with every link in it.
func (m Message) Linked() string {
	if m.AckURL == "" {
		return m.Text()
	}
	return m.Text() + "\nAcknowledge: " + m.AckURL
}

const (
	// Pushover takes 250 characters, and a phone call says the title twice.
	longestTitle = 200
	shortened    = "…\n(Shortened. The incident room has the rest.)"
)

// HelpLine starts a line that says what the owner wrote for an app report's problems.
const HelpLine = "What to do: "

// WhatToDo is the owner's help for an app report's problems as one line of a message: HelpLine
// and its first 300 characters as plain text, cut at a word, with "..." when there's more. With
// several reports each note names its own, so a line of an app can't pass for the owner's. Secrets
// are masked before the cut, so a cut can't leave half a secret recognised, and once more after
// the lines are joined: a credential can start on one line and end on the next.
func WhatToDo(report, help string) string {
	head := HelpLine
	if report != "" {
		head = "What to do about " + redact.Secrets(report) + domain.NameSeparator
	}
	text := redact.Secrets(strings.Join(strings.Fields(redact.Secrets(help)), " "))
	r := []rune(text)
	if len(r) <= 300 {
		return head + text
	}
	cut := string(r[:300])
	if i := strings.LastIndexByte(cut, ' '); i > 0 {
		cut = cut[:i]
	}
	return head + cut + "..."
}

// Headline makes a title one short line without control characters, which an
// alert's name can hold and which neither a header nor TwiML allows.
func Headline(title string) string {
	words := strings.FieldsFunc(strings.ToValidUTF8(title, "?"), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	line := []rune(strings.Join(words, " "))
	if len(line) > longestTitle {
		return string(line[:longestTitle-1]) + "…"
	}
	return string(line)
}

// Characters counts the way JavaScript does, which is never less than a provider counts.
func Characters(text string) int {
	n := 0
	for _, r := range text {
		n++
		if r > 0xffff {
			n++
		}
	}
	return n
}

func Octets(text string) int { return len(text) }

// Fit renders the message within the size a provider accepts, because one that's
// too long is refused and nobody is told. What the owner wrote for an app report's
// problems goes first, then only the body is cut, so the links stay.
func (m Message) Fit(limit int, size func(string) int, render func(Message) string) string {
	m.Title = Headline(m.Title)
	text := render(m)
	if size(text) <= limit {
		return text
	}
	// The cut comes from the end, where the owner's notes stand, so they go first.
	body := []rune(m.Body)
	tooLong := sort.Search(len(body), func(n int) bool {
		m.Body = string(body[:n]) + shortened
		return size(render(m)) > limit
	})
	m.Body = string(body[:max(tooLong-1, 0)]) + shortened
	return render(m)
}

// Result is what a provider says about a message it took.
type Result struct {
	// Ref names the message, for asking about it or cancelling it later.
	Ref string
	// CancelToken is all that Cancel needs besides Ref. It's stored encrypted with the page,
	// because a channel can be deleted while the provider still repeats the page.
	CancelToken string
}

type Channel interface {
	Send(context.Context, Message) (Result, error)
}

var (
	// ErrRefused means the provider said no, and would again.
	ErrRefused = errors.New("the provider refused the request")
	// ErrInvalidReply means nobody can tell whether the message arrived.
	ErrInvalidReply = errors.New("the provider did not confirm the request")
	// ErrExpired means the channel's address no longer leads anywhere, so it's switched off.
	ErrExpired = errors.New("the channel's address expired")
)

// PushExpired is the last error of a channel that was switched off because its device has a new
// push address or none, until the device says where it is now.
const PushExpired = "the push address of this browser or phone expired"

// Expired is an ErrExpired in the provider's own words.
func Expired(text string) error { return expired(text) }

type expired string

func (e expired) Error() string      { return string(e) }
func (expired) Is(target error) bool { return target == ErrExpired }

type StatusError int

func (e StatusError) Error() string { return fmt.Sprintf("the provider returned HTTP %d", e) }

// Refused reports whether asking again can't help. Pushover blocks callers that keep
// repeating what it refused.
func Refused(err error) bool {
	if errors.Is(err, ErrRefused) || errors.Is(err, ErrExpired) {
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

// ResponseError describes an answer that isn't a success, by its status alone.
func ResponseError(res *http.Response) error {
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

// Unreachable says why a request failed. The original error holds the address, which can be a secret.
func Unreachable(err error) error {
	switch {
	case errors.Is(err, outbound.ErrPrivate):
		return outbound.ErrPrivate
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the provider timed out")
	case errors.Is(err, context.Canceled):
		return context.Canceled
	default:
		return errors.New("could not reach the provider")
	}
}

// Request sends one request and reads the answer into response, unless that's nil. Its errors
// never hold the address, a header or anything from the answer.
func Request(ctx context.Context, client integration.HTTP, method, endpoint, content string, body []byte, headers map[string]string, response any) error {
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
		return Unreachable(err)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ResponseError(res)
	}
	if response != nil && json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(response) != nil {
		return ErrInvalidReply
	}
	return nil
}

// Form is the content type of url.Values.
const Form = "application/x-www-form-urlencoded"

// Post sends data as JSON.
func Post(ctx context.Context, client integration.HTTP, endpoint string, data, response any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return errors.New("could not encode the notification")
	}
	return Request(ctx, client, http.MethodPost, endpoint, "application/json", b, nil, response)
}

// BasicAuth is the value of the Authorization header.
func BasicAuth(user, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
}
