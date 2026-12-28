package responder

import (
	"bytes"
	"context"
	"encoding/json"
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
			body = "From a person on the team.\n" + name + "\nThey say:\n" + redact.Secrets(m.Body)
		} else {
			body = "From another program using Firstline's tools, not from a person.\n" + redact.Untrusted("message from a program", m.Body)
		}
	case domain.MessageAnswer:
		q, err := s.d.Store.Question(ctx, m.RefID)
		if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return m, err
		}
		answer := redact.Secrets(m.Body)
		if name == "" {
			answer = redact.Untrusted("answer", answer)
		}
		body = lines("Someone answered your question.", name, redact.Untrusted("your question", q.Body), "The answer:", answer)
	case domain.MessageAck:
		body = lines("A person acknowledged the page and is now aware of the incident. That asks for nothing. Unless it lets you do something you were waiting to do, end your turn without writing anything.", name)
	case domain.MessageFollowup:
		if !strings.HasPrefix(m.RefID, idleMark) && !strings.HasPrefix(m.RefID, lookMark) {
			body = "The follow-up you scheduled is due.\n" + redact.Untrusted("your note to yourself", m.Body)
		}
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
	listBudget = 16 << 10 // bytes of one list in a message Firstline writes
)

// quoteList marks a list from outside as data, and keeps whoever wrote it from filling
// the model's context. It says how many items didn't fit.
func quoteList(source string, items []string) string {
	shown, _ := fitting(items)
	return redact.Untrusted(source, strings.Join(shown, "\n"))
}

// checkList is a quoteList that follows the sentence counting the checks on it, and says
// where the rest are.
func checkList(list []string) string {
	more := ""
	if _, left := fitting(list); left > 0 {
		more = fmt.Sprintf(" %d are left out here. `get_checks` has those that joined last.", left)
	}
	return more + "\n" + quoteList("checks", list)
}

func fitting(items []string) (shown []string, left int) {
	size := 0
	for i, item := range items {
		if size += len(item) + 1; size > listBudget {
			left = len(items) - i
			return append(slices.Clone(items[:i]), fmt.Sprintf("- %d more, left out", left)), left
		}
	}
	return items, 0
}

// lines joins the parts that aren't empty.
func lines(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), "\n")
}

func stamp(t time.Time) string { return t.UTC().Format("2 Jan 15:04 UTC") }

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// short makes one line of at most n bytes from text from outside. Credentials go first,
// because half of one no longer looks like one. They go again once the lines are joined:
// that can complete the start of a private key, and masking it later would hide all that follows.
func short(text string, n int) string { return cut(redact.Secrets(oneLine(redact.Secrets(text))), n) }

// arguments are those of a call, short enough for a list of them. Some secrets only show by the name of
// their field, and what can't be masked is left out.
func arguments(raw json.RawMessage, n int) string {
	masked, err := redact.JSON(raw)
	var b bytes.Buffer
	if err != nil || json.Compact(&b, []byte(masked)) != nil {
		return "(arguments left out)"
	}
	return short(b.String(), n)
}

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
