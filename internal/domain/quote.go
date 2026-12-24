package domain

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// shortestQuote is how many characters a part of a text needs to say something by itself. A shorter
// text has to be quoted whole.
const shortestQuote = 10

var sameMarks = strings.NewReplacer("’", "'", "‘", "'", "“", `"`, "”", `"`)

// Quotes reports whether a text really has these words, apart from case, spacing, the kind of
// quotation marks and what's around the words. What a model says that somebody wrote is only worth
// something once this holds.
func Quotes(text, words string) bool {
	text, words = quotable(text), quotable(words)
	if words == "" {
		return false
	}
	return text == words || utf8.RuneCountInString(words) >= shortestQuote && strings.Contains(text, words)
}

func quotable(s string) string {
	s = strings.Join(strings.Fields(strings.ToLower(sameMarks.Replace(s))), " ")
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
}
