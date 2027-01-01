package author

import (
	"net/http"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/redact"
)

// A login can come from the service, too. Keep the values until the whole call is over.
type logins struct {
	show   bool
	values []string
	hide   redact.Exact
}

func (l *logins) add(values ...string) {
	for _, value := range values {
		if value = strings.TrimSpace(value); !l.show && value != "" && !slices.Contains(l.values, value) {
			l.values = append(l.values, value)
			l.hide = nil
		}
	}
}

// header reports whether to leave out the whole value, even for a scheme we don't know.
func (l *logins) header(name, value string) bool {
	if l.show {
		return false
	}
	switch http.CanonicalHeaderKey(name) {
	case "Authorization", "Proxy-Authorization":
		if i := strings.IndexAny(value, " \t"); i >= 0 {
			l.found(value[i+1:])
		}
	case "Cookie", "Set-Cookie":
		for part := range strings.SplitSeq(value, ";") {
			_, token, _ := strings.Cut(part, "=")
			l.found(strings.Trim(token, ` "`))
			if strings.EqualFold(name, "Set-Cookie") {
				break // the rest are attributes
			}
		}
	default:
		return false
	}
	l.found(value)
	return true
}

// found takes a value from a header. A short one, such as a language in a cookie, is no login, and would be in the
// middle of ordinary words.
func (l *logins) found(value string) {
	if len(value) >= 6 {
		l.add(value)
	}
}

func (l *logins) mask(text string) string {
	if l.show || text == "" {
		return text
	}
	if l.hide == nil {
		l.hide = redact.Spellings(l.values...)
	}
	return redact.StoredText(l.hide.Mask(text))
}

// The engine itself can stop in the middle of a login, before we get to shorten a problem or a log.
func (l *logins) words(text string, secrets ...string) string {
	if l.show {
		return text
	}
	l.add(secrets...)
	// A problem is cut at 2 KB, a crash and a log later. Leave room for a partial UTF-8 character.
	if len(text) < (2<<10)-3 {
		return l.mask(text)
	}
	text = l.mask(text)
	longest := 0
	for _, value := range l.values {
		for n := min(len(text), len(value)-1); n > longest; n-- {
			if strings.HasSuffix(text, value[:n]) {
				longest = n
				break
			}
		}
	}
	if longest > 0 {
		return text[:len(text)-longest] + "[redacted]"
	}
	return text
}
