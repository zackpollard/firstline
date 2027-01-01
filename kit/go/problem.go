package firstline

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Kind is what sort of problem it is.
type Kind string

const (
	// Other is what a Problem without a kind is.
	Other Kind = "other"
	// Invalid means that the setting in Field is wrong.
	Invalid Kind = "invalid"
	// Status means that a service said no with the status in Code. Expect makes these.
	Status Kind = "status"
	// Refused means that the service doesn't take this page, and won't if it's sent again.
	Refused Kind = "refused"
	// Expired means that nobody gets pages this way any more. It switches the channel off.
	Expired Kind = "expired"
	// Uncertain means that nobody can tell whether the page arrived.
	Uncertain Kind = "uncertain"
	// NoThread means that the conversation is gone.
	NoThread Kind = "no_thread"

	// These four come out of Fetch, and a plugin can't make one.

	// Private means that the address is in a network that this plugin can't reach.
	Private Kind = "private"
	// Timeout means that the answer took longer than 10 seconds.
	Timeout Kind = "timeout"
	// Unreachable means that there was no answer, or that it broke off.
	Unreachable Kind = "unreachable"
	// TooLarge means that the answer has more than 2 MB.
	TooLarge Kind = "too_large"
)

var kinds = []Kind{Invalid, Refused, Expired, Uncertain, Status, NoThread, Other}

// Problem is something to say to a person, as the error of a function. Any other error is a mistake in the
// plugin: its text goes to the plugin's own page, and people only read that there's a mistake.
//
// What doesn't belong together is a mistake too, because it would do nothing without a word. An error
// that wraps a Problem counts as that Problem.
type Problem struct {
	Text string
	Kind Kind
	// Field is the setting that's wrong. Invalid needs it, and no other kind has one.
	Field string
	// Code is the status of the answer. Status needs it, and no other kind has one.
	Code int
	// After is how long the service wants to be left alone, up to a day. Only Status has it.
	After time.Duration

	ours bool // Firstline or this package made it, so nobody takes it for the author's words
}

func (p *Problem) Error() string { return p.Text }

// Say makes a problem of a sentence.
func Say(format string, a ...any) error { return &Problem{Text: fmt.Sprintf(format, a...)} }

// wrong says what's the matter with a problem that an author made.
func (p *Problem) wrong() string {
	switch {
	case p.ours:
		return ""
	case p.Text == "":
		return "a problem needs a text"
	case p.Kind != "" && !slices.Contains(kinds, p.Kind):
		var names []string
		for _, k := range kinds {
			names = append(names, string(k))
		}
		return fmt.Sprintf("a problem can't have the kind %q. It can be %s", p.Kind, strings.Join(names, ", "))
	case (p.Kind == Invalid) != (p.Field != ""):
		return "a problem of the kind invalid needs Field, the setting that's wrong, and no other kind has one"
	case (p.Kind == Status) != (p.Code != 0):
		return "a problem of the kind status needs Code, the status of the answer, and no other kind has one"
	case p.Code != 0 && (p.Code < 100 || p.Code > 999):
		return "a problem's Code has to be a status such as 429"
	case p.After != 0 && p.Kind != Status || p.After < 0:
		return "a problem's After is how long to wait, and only the kind status has it"
	}
	return ""
}

const day = 24 * 60 * 60

func (p *Problem) wire() *problem {
	return &problem{Kind: p.Kind, Field: cut(p.Field, 64), Text: cut(p.Text, 2<<10), Code: p.Code, After: min(int64((p.After+time.Second-1)/time.Second), day), Ours: p.ours}
}

// theirs is a problem that came from Firstline.
func (p *problem) theirs() *Problem {
	return &Problem{Kind: p.Kind, Field: p.Field, Text: p.Text, Code: p.Code, After: seconds(p.After), ours: true}
}

func seconds(n int64) time.Duration { return time.Duration(min(max(n, 0), day)) * time.Second }
