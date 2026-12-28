package channels

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Chat is optional. A channel without it only sends pages. The IDs of messages, threads and accounts
// are the app's own, whatever they look like, and empty where there's none. Everything that goes
// through here is plain data.
type Chat interface {
	// Account tells bots apart, for example by their token. Only a hash of it is stored. Channels
	// with the same one share its connection.
	Account() string
	// Address is where the channel posts, and whose account that is if it's a private chat. The
	// address of a private chat is that account, also in what comes in from there.
	Address() (room, privateAccount string)
	Features() Features
	Preferences() Preferences

	// Connect opens the one line that the bot listens on, and returns once the app has let it in. The
	// context is only for that. When the line ends, this is called again on the same value, so an app
	// can go on where it was. An error that only somebody can do something about is a ChatProblem.
	Connect(context.Context) (Connection, error)
	// Write sends a post, or changes the one with the ID in Message, and returns the ID.
	Write(context.Context, ChatPost) (string, error)
	// Tell answers a press, so that only whoever pressed sees it.
	Tell(context.Context, Incoming, Answer) error
}

// Connection is how a bot hears what people press and write. Only one is open at a time, wherever
// Firstline runs.
type Connection interface {
	// Read waits for what comes next, and returns nothing after a minute without anything. After is
	// the place in the app's queue, for one that has a queue. An error that is ErrClosed ends the
	// connection. After any other it's read again. Presses can't wait, so nothing else may hold it up.
	Read(ctx context.Context, after int64) ([]Incoming, error)
	// Missed looks up what people wrote in a place since a time when nobody listened, the oldest
	// first. That's for an app without a queue, which forgets what it couldn't deliver, and it returns
	// nothing if this line brings that by itself. It runs beside Read, for several places at once, and
	// again after an error, unless the place is gone or the bot was refused. What it found until then
	// counts too.
	Missed(ctx context.Context, where Place, since time.Time) ([]Incoming, error)
	// Received confirms something with an AnswerBy to the app, by then at the latest. That's once, and
	// before Tell. It's left out if it couldn't be carried out, and for an app with a queue.
	Received(context.Context, Incoming) error
	// Close hangs up, and is quick, because the next connection waits for it.
	Close()
}

// ErrClosed means that a connection has ended, for whatever reason.
var ErrClosed = errors.New("the connection to the chat app ended")

// Place is where people can write something that's for Firstline.
type Place struct{ Room, Thread string }

// Answer is what came of a press. Shown means that the chat shows it too, so an app whose answers
// don't go away by themselves can leave it out.
type Answer struct {
	Text  string
	Shown bool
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

// Linker, Finder and Configurer are optional setup steps.
type Linker interface {
	// Link says how to prove whose account it is. Either opening the URL sends the code to the bot,
	// or the person sends the Text there, which then holds the code.
	Link(ctx context.Context, code string) (Invite, error)
}
type Invite struct{ URL, Text string }

// Finder saves people from looking up the ID of a chat.
type Finder interface {
	Find(context.Context) (Found, error)
}
type Found struct {
	// Rooms are the chats that the bot can post in.
	Rooms []Room
	// Add is a link that brings the bot into more of them, with the permissions that it needs.
	Add string
}
type Room struct{ ID, Name string }

type Configurer interface {
	Configure(context.Context, string, bool) error
}

// Preferences are the switches that the channel's owner has. EveryIncident shows those that nobody is
// paged for too, without a sound.
type Preferences struct{ Topics, Approvals, EveryIncident bool }

type Features struct {
	Edit, Buttons, Threads, Drafts, Files, Reactions, Pins bool
	// Longest is how many characters a post has room for, if that's more than 3400. What's longer
	// can't be approved there.
	Longest int
	// Under means that a thread starts from a message. An incident's card is then posted in the chat
	// itself, and the thread hangs from it. Otherwise the card goes in the thread.
	Under bool
	// Forms means that the app can ask for a text in a window of its own. See Button.Asks.
	Forms bool
	// Command is what people write in front of a command's name, such as "/firstline ". Without it
	// that's a slash.
	Command string
	// Rings means that people hear every post in this chat, because the app can't keep any of them
	// quiet there. The form has to say so.
	Rings bool
	// Queue means that the app keeps what nobody has read yet, and numbers it. Every Incoming then
	// has an ID, and the others an Event.
	Queue bool
}

// Incoming is a press, a text or a command.
type Incoming struct {
	// Update.ID is a place in the app's queue, which starts at 1, and CallbackID is only for a press.
	Update
	// Event is the app's own ID for this, for an app without a queue. Whatever comes twice has to
	// have the same one, and a text also if it was looked up later. It only counts once.
	Event string
	// Command is what somebody asked for through a command of the app, such as "status".
	Command string
	// Form is the text that somebody entered after a press. See Button.Asks.
	Form                   string
	Account, Thread, Reply string
	// Attachment is a photo or a file, and Forwarded a message that somebody else wrote.
	Attachment, Forwarded bool
	// ToBot means that it replies to something the bot said, or mentions it.
	ToBot bool
	// AnswerBy is when Received has to be called at the latest, which leaves enough time to get
	// there. It's zero if the app doesn't wait for that.
	AnswerBy time.Time
	// Handle is all that the app needs to confirm this and to answer it. Nobody else looks at it, and
	// it's never stored or logged.
	Handle string
}
type Button struct {
	Thread            string
	Label, Value, URL string
	Copy, Style       string
	Row               int
	Done              bool
	// Asks means that the app opens a form for a text when it's pressed, if it has Forms. It comes in
	// as a press with that text in Form, and only once somebody sent it.
	Asks bool `json:",omitempty"`
}

// ChatPost is what to say. How it was before is compared by its JSON, so a field that's new has to
// be left out while it's empty.
type ChatPost struct {
	State     State
	Facts     []Fact
	Body      []Block
	Thinking  string
	PrivateTo string

	Kind, Title, Text, Code, File string
	Link                          string `json:",omitempty"` // a Firstline address in the text
	Since                         time.Time
	Message, Thread, Reply        string
	Buttons                       []Button
	// Idle is for a topic that nobody waits for. It should take a turn like a message.
	Idle bool `json:",omitempty"`
	// Answers is what a notice answers, for an app that can show it to that person alone.
	Answers Incoming `json:"-"`
	// Loud is for a new question or approval that somebody has to hear, because no page tells them.
	Loud bool `json:"-"`
	// For is the account that a page or a loud post is for, if it goes to a group and that's known. An
	// app in which messages make no sound by themselves mentions it, and nobody else ever.
	For string `json:"-"`
}

// Sounds reports whether people have to hear this. A change to a message is always quiet.
func (p ChatPost) Sounds() bool { return p.Kind == "page" || p.Loud && p.Message == "" }

// Priority is how much somebody waits for this.
func (p ChatPost) Priority() Priority {
	if p.Sounds() {
		return Paging
	}
	switch p.Kind {
	case "notice", "prompt", "detail", "confirmation":
		return Answering
	case "approval":
		if p.Message != "" {
			return Answering
		}
	}
	return Refreshing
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

// Plain is a post as text alone. Nothing sets a title, a fact or somebody's words apart there, so
// each is one line that starts with what it is. Otherwise a line of an alert's name could pass for
// one of Firstline's own.
func (p ChatPost) Plain() string {
	lines := []string{OneLine(p.Title), p.State.Description, p.Thinking, p.Code}
	if !p.Since.IsZero() {
		lines = append(lines, "Since "+Moment(p.Since))
	}
	for _, f := range p.Facts {
		v := OneLine(f.Label + ": " + f.Value)
		if !f.At.IsZero() {
			v += " " + Moment(f.At) + f.After
		}
		lines = append(lines, v)
	}
	lines = append(lines, p.Text, p.Link)
	var add func(Block)
	add = func(b Block) {
		v := b.Text
		for _, s := range b.Spans {
			if !s.At.IsZero() {
				v += Moment(s.At)
			}
			v += s.Text
		}
		if b.Credit != "" {
			v = OneLine(b.Credit + ": " + v)
		}
		summary := b.Summary
		if !b.At.IsZero() {
			summary += Moment(b.At)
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
