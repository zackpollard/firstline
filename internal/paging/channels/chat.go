package channels

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Chat is optional. A channel without it only sends pages.
type Chat interface {
	Account() string
	CursorLifetime() time.Duration
	Answer(context.Context, Update, string) error
	Features() Features
	Address() (room, privateAccount string)
	Preferences() (topics, approvals bool)

	Read(context.Context, int64) ([]Incoming, error)
	Write(context.Context, ChatPost) (int64, error)
}

// Approvals reports whether stored settings let the channel's owner approve from the chat.
func (d Definition) Approvals(raw json.RawMessage) bool {
	var cfg map[string]string
	return d.Display.Chat != nil && json.Unmarshal(raw, &cfg) == nil && cfg[d.Display.Chat.Approval] == "true"
}

// Linker and Configurer are optional setup steps.
type Linker interface {
	Link(context.Context, string) (string, error)
}
type Configurer interface {
	Configure(context.Context, string, bool) error
}

type Features struct{ Rich, Edit, Buttons, Threads, Drafts, Files, Commands, Reactions bool }
type Incoming struct {
	Update
	Account       string
	Thread, Reply int64
	Attachment    bool
}
type Button struct {
	Thread            int64
	Label, Value, URL string
	Copy, Style       string
	Row               int
	Done              bool
}
type ChatPost struct {
	State     State
	Facts     []Fact
	Body      []Block
	Thinking  string
	PrivateTo string

	Kind, Title, Text, Code, File string
	Since                         time.Time
	Message, Thread, Reply        int64
	Buttons                       []Button
}

// TopicEditor keeps a thread's title and icon in step with the incident.
type TopicEditor interface {
	UpdateTopic(context.Context, int64, string, string) error
}

// FormatReporter explains when an adapter has switched to a simpler format.
type FormatReporter interface{ FormatProblem() ChatProblem }

// ErrNoThread means that the thread a post belongs in is gone.
var ErrNoThread = errors.New("the topic was deleted")

// ChatProblem is fixed guidance written by the adapter, never a provider's response.
type ChatProblem string

func (p ChatProblem) Error() string { return string(p) }

type State struct{ Severity, Status, Description string }
type Fact struct {
	Label, Value string
	At           time.Time
	After        string // follows the time
}
type Span struct {
	Text       string
	Bold, Code bool
	At         time.Time
}
type Block struct {
	Kind, Text, Language, Credit, Summary string
	// At is a time that belongs to the summary, and Open shows what's folded from the start.
	At       time.Time
	Open     bool
	Spans    []Span
	Children []Block
}

// moment is a time for an app that can't show it in the reader's own zone.
const moment = "2 Jan 15:04 UTC"

func (p ChatPost) Plain() string {
	lines := []string{p.Title, p.State.Description, p.Thinking, p.Code}
	if !p.Since.IsZero() {
		lines = append(lines, "Since "+p.Since.UTC().Format(moment))
	}
	for _, f := range p.Facts {
		v := f.Label + ": " + f.Value
		if !f.At.IsZero() {
			v = strings.TrimSuffix(v, " ") + " " + f.At.UTC().Format(moment) + f.After
		}
		lines = append(lines, v)
	}
	lines = append(lines, p.Text)
	var add func(Block)
	add = func(b Block) {
		v := b.Text
		for _, s := range b.Spans {
			if !s.At.IsZero() {
				v += s.At.UTC().Format(moment) + " "
			}
			v += s.Text
		}
		summary := b.Summary
		if !b.At.IsZero() {
			summary += b.At.UTC().Format(moment)
		}
		lines = append(lines, summary, v, b.Credit)
		for _, child := range b.Children {
			add(child)
		}
	}
	for _, b := range p.Body {
		add(b)
	}
	var out []string
	for _, l := range lines {
		if l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
