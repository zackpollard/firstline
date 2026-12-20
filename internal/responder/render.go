package responder

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// forModel turns a queued message into what the agent reads. Only Firstline's own
// words and what signed-in people wrote stay plain text.
func (s *Service) forModel(ctx context.Context, m domain.Message) (domain.Message, error) {
	name, err := s.name(ctx, m.AuthorID)
	if err != nil {
		return m, err
	}
	body := m.Body
	switch m.Kind {
	case domain.MessageHuman:
		if name != "" {
			body = "From a person on the team.\n" + name + "\nThey say:\n" + m.Body
		} else {
			body = "From another program using Firstline's tools, not from a person.\n" + redact.Untrusted("message from a program", m.Body)
		}
	case domain.MessageAnswer:
		q, err := s.d.Store.Question(ctx, m.RefID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return m, err
		}
		answer := m.Body
		if name == "" {
			answer = redact.Untrusted("answer", answer)
		}
		body = lines("Someone answered your question.", name, redact.Untrusted("your question", q.Body), "The answer:", answer)
	case domain.MessageAck:
		if name != "" {
			body = "A person acknowledged the page and is now aware of the incident.\n" + name
		}
	case domain.MessageFollowup:
		body = "The follow-up you scheduled is due.\n" + redact.Untrusted("your note to yourself", m.Body)
	}
	m.Body = fmt.Sprintf("[message %s, %s]\n%s", m.ID, stamp(m.CreatedAt), body)
	return m, nil
}

// name returns the name of a signed-in person for the model, or "" when the ID isn't
// one. People choose their own names, so it's data like any other.
func (s *Service) name(ctx context.Context, userID string) (string, error) {
	if author(userID).Kind != domain.ActorUser {
		return "", nil
	}
	u, err := s.d.Store.User(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return redact.Untrusted("their name", oneLine(u.Name)), nil
}

const (
	nameLimit  = 200      // bytes of a name that comes from outside
	quoteLimit = 24 << 10 // bytes of one block in a message Firstline writes
)

// quoteList marks a list from outside as data, and keeps whoever wrote it from filling
// the model's context. It says how many items didn't fit.
func quoteList(source string, items []string) string {
	size := 0
	for i, item := range items {
		if size += len(item) + 1; size > quoteLimit {
			items = append(slices.Clone(items[:i]), fmt.Sprintf("- %d more, left out", len(items)-i))
			break
		}
	}
	return redact.Untrusted(source, strings.Join(items, "\n"))
}

// lines joins the parts that aren't empty.
func lines(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n")
}

func stamp(t time.Time) string { return t.UTC().Format("2 Jan 15:04 UTC") }

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// cut shortens text to at most n bytes without splitting a character.
func cut(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n] + " [...]"
}
