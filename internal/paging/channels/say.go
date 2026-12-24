package channels

import (
	"crypto/sha256"
	"net/url"
	"slices"
	"strings"
	"time"
)

// This is what every chat app does with a text in the same way, and what each of them says in the
// same words.

const (
	// Unseen goes above an action that a chat can't show as a whole, which then has no button to say yes.
	Unseen = "Review the full action in the console. It’s too long for this chat."
	// Rest goes below anything else that was cut.
	Rest = "The rest is in the console."
)

// Command is what somebody can ask a bot for.
type Command struct{ Name, Description string }

// Commands are those that Firstline answers in any chat.
var Commands = []Command{
	{"status", "Health and maintenance"},
	{"incidents", "Open incidents"},
	{"oncall", "Who is on call"},
	{"responder", "What the responder is doing"},
	{"help", "How to use this chat"},
}

// OneLine is a text without the breaks and gaps that could make it look like several.
func OneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// Clip cuts a text to that many characters, counted the way Characters does.
func Clip(text string, most int) string {
	if Characters(text) <= most {
		return text
	}
	for i, r := range text {
		if most--; r > 0xffff {
			most--
		}
		if most < 1 {
			return text[:i] + "…"
		}
	}
	return text
}

// Moment is a time for an app that can't show it in the reader's own zone.
func Moment(at time.Time) string { return at.UTC().Format("2 Jan 15:04 UTC") }

// Mark goes in front of a title. It has a shape for the end and a color for how bad it is, and what
// it means is in the text too.
func (s State) Mark() string {
	if s.Status == "resolved" {
		return "✅ "
	}
	return map[string]string{"critical": "🔴 ", "major": "🟠 ", "minor": "🟡 "}[s.Severity]
}

// Decides reports whether a post has buttons for something that can't be taken back. All that they're
// about has to be there then.
func (p ChatPost) Decides() bool {
	return (p.Kind == "approval" || p.Kind == "confirmation") && slices.ContainsFunc(p.Buttons, func(b Button) bool { return b.Value != "" && !b.Done })
}

// OnlyLinks leaves out the buttons that do something.
func (p ChatPost) OnlyLinks() ChatPost {
	p.Buttons = slices.DeleteFunc(slices.Clone(p.Buttons), func(b Button) bool { return b.URL == "" })
	return p
}

// Spell takes the buttons with some addresses off a post, and returns them as lines of text.
func (p ChatPost) Spell(which func(address string) bool) (ChatPost, []string) {
	var lines []string
	buttons := p.Buttons
	p.Buttons = nil
	for _, b := range buttons {
		if b.URL != "" && which(b.URL) {
			lines = append(lines, OneLine(b.Label)+": "+b.URL)
		} else {
			p.Buttons = append(p.Buttons, b)
		}
	}
	return p, lines
}

// Linkable reports whether an app may take an address for a button. Some refuse the whole message for
// one without a dot in its host, like http://localhost:8080.
func Linkable(address string) bool {
	u, err := url.Parse(address)
	return err == nil && strings.ContainsAny(u.Hostname(), ".:")
}

// Key is for what's remembered about a bot and one of its chats. It doesn't show the token.
func Key(account, about string) [sha256.Size]byte {
	return sha256.Sum256([]byte(account + "\x00" + about))
}

// Because is a refusal together with why, in our own words. People only see those.
func Because(refused, why error) error { return because{refused, why} }

type because struct{ refused, why error }

func (b because) Error() string   { return b.why.Error() }
func (b because) Unwrap() []error { return []error{b.why, b.refused} }
