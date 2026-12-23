package channels

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Chat is optional. A channel without it only sends pages. The IDs of messages and threads are the
// provider's own, whatever they look like, and empty where there's none.
type Chat interface {
	Account() string
	CursorLifetime() time.Duration
	Answer(context.Context, Update, string) error
	Features() Features
	Address() (room, privateAccount string)
	Preferences() Preferences

	Read(context.Context, int64) ([]Incoming, error)
	Write(context.Context, ChatPost) (string, error)
}

// SeeThrough is for a post that's about to be sent. The provider can have it before its answer is
// here, so nothing should cut it off: neither a shutdown nor the end of the time for one look at a
// chat. Otherwise nobody would know about the post, and it would be sent again.
func SeeThrough(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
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

// Preferences are the switches that the channel's owner has. EveryIncident shows those that nobody is
// paged for too, without a sound.
type Preferences struct{ Topics, Approvals, EveryIncident bool }

type Features struct{ Rich, Edit, Buttons, Threads, Drafts, Files, Reactions bool }
type Incoming struct {
	Update
	Account, Thread, Reply string
	// Attachment is a photo or a file, and Forwarded a message that somebody else wrote.
	Attachment, Forwarded bool
	// ToBot means that it replies to something the bot said.
	ToBot bool
}
type Button struct {
	Thread            string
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
	Message, Thread, Reply        string
	Buttons                       []Button
	// Idle is for a topic that nobody waits for. It should take a turn like a message.
	Idle bool `json:",omitempty"`
}

// TopicEditor keeps a thread's title and icon in step with the incident.
type TopicEditor interface {
	UpdateTopic(ctx context.Context, thread, name, status string) error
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

// Plain is a post as text alone. Nothing sets a title, a fact or somebody's words apart there, so
// each is one line that starts with what it is. Otherwise a line of an alert's name could pass for
// one of Firstline's own.
func (p ChatPost) Plain() string {
	oneLine := func(text string) string { return strings.Join(strings.Fields(text), " ") }
	lines := []string{oneLine(p.Title), p.State.Description, p.Thinking, p.Code}
	if !p.Since.IsZero() {
		lines = append(lines, "Since "+p.Since.UTC().Format(moment))
	}
	for _, f := range p.Facts {
		v := oneLine(f.Label + ": " + f.Value)
		if !f.At.IsZero() {
			v += " " + f.At.UTC().Format(moment) + f.After
		}
		lines = append(lines, v)
	}
	lines = append(lines, p.Text)
	var add func(Block)
	add = func(b Block) {
		v := b.Text
		for _, s := range b.Spans {
			if !s.At.IsZero() {
				v += s.At.UTC().Format(moment)
			}
			v += s.Text
		}
		if b.Credit != "" {
			v = oneLine(b.Credit + ": " + v)
		}
		summary := b.Summary
		if !b.At.IsZero() {
			summary += b.At.UTC().Format(moment)
		}
		lines = append(lines, summary, v)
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
