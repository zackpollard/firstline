package slack

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	// Slack waits three seconds for a confirmation, and this much is left for it to get there.
	patience = 3*time.Second - time.Second

	// What was missed is looked up in the newest messages of a chat, in pages.
	pages, perPage = 5, 200
	// lookups is how many run at once, so that a press doesn't have to wait for all of them.
	lookups = 5

	socketModeOff channels.ChatProblem = "Socket Mode is off for the Slack app. Turn it on in the app’s settings."
)

// line is a connection in Socket Mode.
type line struct {
	bot
	me     identity
	socket *channels.Socket
	missed []channels.Incoming
	// forms are being opened.
	forms sync.WaitGroup
	alive context.Context //nolint:containedctx // It ends what the connection has started.
	stop  context.CancelFunc
}

type envelope struct {
	ID           string `json:"envelope_id"`
	Type, Reason string
	Payload      json.RawMessage
}

// Connect asks for an address, which works once. Slack brings what it couldn't deliver a few times
// more, but not for long. So this also looks up the texts from when nobody listened. It does so once
// it listens, or one could fall in between.
func (b bot) Connect(ctx context.Context, gap channels.Gap) (channels.Connection, error) {
	me, err := b.whoami(ctx)
	if err != nil {
		return nil, err
	}
	var opened struct{ URL string }
	if err := b.call(ctx, opening, object{}, &opened); err != nil {
		if b.off.Load() && channels.Refused(err) {
			err = errors.Join(err, socketModeOff)
		}
		return nil, err
	}
	socket, err := channels.Dial(ctx, b, opened.URL)
	if err != nil {
		return nil, err
	}
	l := &line{bot: b, me: me, socket: socket}
	l.alive, l.stop = context.WithCancel(context.WithoutCancel(ctx))
	var hello envelope
	raw, err := socket.Next(ctx)
	switch {
	case err != nil:
	case json.Unmarshal(raw, &hello) != nil:
		err = channels.ErrInvalidReply
	case hello.Type == "disconnect":
		err = l.ended(hello.Reason)
	case hello.Type != "hello":
		err = channels.ErrInvalidReply
	}
	if err != nil {
		l.Close()
		return nil, err
	}
	b.off.Store(false)
	if !gap.Since.IsZero() {
		l.missed = l.lookUp(ctx, gap)
	}
	return l, nil
}

func (l *line) Close() {
	l.stop()
	l.socket.Close(1000)
	l.forms.Wait()
}

// ended is why Slack hangs up. It wants a new connection every few hours.
func (l *line) ended(reason string) error {
	if reason != "link_disabled" {
		return channels.ErrClosed
	}
	l.off.Store(true)
	return errors.Join(channels.ErrClosed, socketModeOff)
}

func (l *line) Read(ctx context.Context, _ int64) ([]channels.Incoming, error) {
	if missed := l.missed; len(missed) > 0 {
		l.missed = nil
		return missed, nil
	}
	wait, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		raw, err := l.socket.Next(wait)
		if err != nil {
			if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
				return nil, nil
			}
			return nil, err
		}
		var e envelope
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if e.Type == "disconnect" {
			return nil, l.ended(e.Reason)
		}
		if u, ok := l.unwrap(e); ok {
			return []channels.Incoming{u}, nil
		}
	}
}

func (l *line) Received(ctx context.Context, u channels.Incoming) error {
	envelope := unpack(u.Handle).Envelope
	if envelope == "" {
		return nil // it was looked up
	}
	return l.confirm(ctx, envelope)
}

func (l *line) confirm(ctx context.Context, envelope string) error {
	return l.socket.Send(ctx, object{"envelope_id": envelope})
}

// unwrap is what somebody pressed, wrote or asked for. Everything else is confirmed right here, or
// Slack would send it again or show an error.
func (l *line) unwrap(e envelope) (u channels.Incoming, ok bool) {
	var waits bool // for a form to open
	h := handle{Envelope: e.ID}
	switch e.Type {
	case "events_api":
		var p struct{ Event message }
		if json.Unmarshal(e.Payload, &p) == nil && p.Event.Type == "message" {
			h.Channel = p.Event.Channel
			u, ok = l.said(p.Event, l.room(p.Event.Channel, p.Event.User))
		}
	case "slash_commands":
		var c struct {
			Text    string
			Channel string `json:"channel_id"`
			User    string `json:"user_id"`
			Reply   string `json:"response_url"`
			Trigger string `json:"trigger_id"`
		}
		if json.Unmarshal(e.Payload, &c) == nil && c.User != "" && c.Trigger != "" {
			h.Channel, h.Reply = c.Channel, c.Reply
			words := append(strings.Fields(c.Text), "help")
			u, ok = channels.Incoming{Event: "command:" + c.Trigger, Command: strings.TrimPrefix(words[0], "/"), Account: c.User}, true
			u.Recipient = l.room(c.Channel, c.User)
		}
	case "interactive":
		var i interaction
		if json.Unmarshal(e.Payload, &i) == nil {
			h.Channel = i.Channel.ID
			u, waits, ok = l.pressed(i)
			if waits {
				l.forms.Go(func() { l.askFor(e.ID, u, i) })
				return u, false
			}
			if i.Type == "view_submission" {
				h.Channel = i.about().Channel
			}
		}
	}
	if !ok {
		if e.ID != "" {
			_ = l.confirm(l.alive, e.ID) // the next look at the connection says if it's gone
		}
		return u, false
	}
	u.Handle, u.AnswerBy = h.pack(), l.Now().Add(patience)
	return u, true
}

// room is the address of a chat. A private one's is the person it's with.
func (l *line) room(channel, user string) string {
	if strings.HasPrefix(channel, "D") {
		return user
	}
	return channel
}

// message is the same in an event and in what's looked up, except that only an event has a channel.
type message struct {
	Type, Subtype, Channel, User, Text, TS string

	Bot    string `json:"bot_id"`
	Thread string `json:"thread_ts"`
	// Parent is who wrote what the thread hangs from, and Latest the ID of the last answer there.
	Parent      string `json:"parent_user_id"`
	Latest      string `json:"latest_reply"`
	Files       []struct{}
	Attachments []struct {
		Share bool `json:"is_share"` // somebody passed on a message
	}
}

// answers reports whether a message is in a thread. The one that the thread hangs from isn't.
func (m message) answers() bool { return m.Thread != "" && m.Thread != m.TS }

// said is a text that a person wrote. Edits, joins and the like have a subtype.
func (l *line) said(m message, room string) (u channels.Incoming, ok bool) {
	if !slices.Contains([]string{"", "file_share", "thread_broadcast"}, m.Subtype) || m.TS == "" || m.Bot != "" || m.User == "" || m.User == l.me.ID || m.User == "USLACKBOT" {
		return u, false
	}
	u = channels.Incoming{
		Update:  channels.Update{MessageID: m.TS, Recipient: room, Text: l.plain(m.Text)},
		Event:   "message:" + room + ":" + m.TS,
		Account: m.User, Attachment: len(m.Files) > 0,
		ToBot: strings.Contains(m.Text, "<@"+l.me.ID+">"),
	}
	for _, a := range m.Attachments {
		u.Forwarded = u.Forwarded || a.Share
	}
	if m.answers() {
		u.Thread, u.Reply = m.Thread, m.Thread
		u.ToBot = u.ToBot || m.Parent == l.me.ID
	}
	return u, true
}

// marked is what Slack puts in angle brackets: a mention or a link, and maybe what it's called.
var marked = regexp.MustCompile(`<([^<>|]*)(?:\|([^<>]*))?>`)

var unescaped = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">")

// plain is a text the way it was typed, without the bot's name in front.
func (l *line) plain(text string) string {
	self := "<@" + l.me.ID + ">"
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), self))
	text = marked.ReplaceAllStringFunc(text, func(all string) string {
		parts := marked.FindStringSubmatch(all)
		what, name := parts[1], parts[2]
		switch {
		case all == self:
			return "@" + l.me.User
		case strings.HasPrefix(what, "@"), strings.HasPrefix(what, "#"):
			if name != "" {
				return what[:1] + name
			}
			return what
		case strings.HasPrefix(what, "!"):
			if name != "" {
				return name
			}
			return "@" + what[1:]
		case name == "" || strings.HasSuffix(what, name):
			return what
		}
		return name + " (" + what + ")"
	})
	return unescaped.Replace(text)
}

type interaction struct {
	Type      string
	Trigger   string `json:"trigger_id"`
	User      struct{ ID string }
	Channel   struct{ ID string }
	Container struct{ Type string }
	Message   message
	Actions   []struct {
		ID    string `json:"action_id"`
		At    string `json:"action_ts"`
		Value string
		Text  struct{ Text string }
	}
	View struct {
		ID       string
		Metadata string `json:"private_metadata"`
		State    struct {
			Values map[string]map[string]struct{ Value string }
		}
	}
}

// asked is what a form is about. It's kept in the form, so it doesn't matter who gets the text.
type asked struct {
	Token   string `json:"token"`
	Room    string `json:"room"`
	Channel string `json:"channel"`
	Message string `json:"message"`
	Thread  string `json:"thread,omitempty"`
}

func (i interaction) about() (a asked) {
	_ = json.Unmarshal([]byte(i.View.Metadata), &a) // a form of ours always has it
	return a
}

// pressed is a press on a button of a message, or the text from a form. A button that asks has to
// open its form first.
func (l *line) pressed(i interaction) (u channels.Incoming, asks, ok bool) {
	u.Account = i.User.ID
	switch {
	case i.User.ID == "":
	case i.Type == "view_submission":
		a := i.about()
		u.CallbackID, u.Event = i.View.ID, "form:"+i.View.ID
		u.Token, u.Recipient, u.MessageID, u.Thread = a.Token, a.Room, a.Message, a.Thread
		u.Form = i.View.State.Values[field][field].Value
		return u, false, a.Token != "" && i.View.ID != ""
	case i.Type == "block_actions" && i.Container.Type == "message" && len(i.Actions) > 0 && i.Message.TS != "":
		a := i.Actions[0]
		u.Token, u.Recipient, u.MessageID = a.Value, l.room(i.Channel.ID, i.User.ID), i.Message.TS
		if i.Message.answers() {
			u.Thread = i.Message.Thread
		}
		u.CallbackID = strings.Join([]string{i.User.ID, i.Channel.ID, i.Message.TS, a.At}, ":")
		u.Event = "press:" + u.CallbackID
		does, _, _ := strings.Cut(a.ID, "-")
		return u, does == ask && a.Value != "", does == press && a.Value != ""
	}
	return u, false, false
}

// field is the name of the only one in a form.
const field = "text"

// askFor opens a form. That only works for a moment, so whoever pressed is told by Slack if it fails.
func (l *line) askFor(envelope string, u channels.Incoming, i interaction) {
	ctx, cancel := context.WithTimeout(l.alive, patience)
	defer cancel()
	about, _ := json.Marshal(asked{Token: u.Token, Room: u.Recipient, Channel: i.Channel.ID, Message: u.MessageID, Thread: u.Thread})
	b := l.bot
	b.urgency = channels.Answering
	err := b.call(ctx, "views.open", object{"trigger_id": i.Trigger, "view": object{
		"type": "modal", "private_metadata": string(about),
		"title": plainText("Firstline"), "submit": plainText("Send"), "close": plainText("Cancel"),
		"blocks": []object{{
			"type": "input", "block_id": field, "label": plainText(clip(i.Actions[0].Text.Text, longestLabel)),
			"element": object{"type": "plain_text_input", "action_id": field, "multiline": true, "max_length": 3000, "focus_on_load": true},
		}},
	}}, nil)
	if err != nil {
		l.Log(integration.Refused)
		return
	}
	_ = l.confirm(ctx, envelope) // the form is there, so this only ends a spinner
}

// lookUp finds what people wrote while nobody listened, the oldest first in each place.
func (l *line) lookUp(ctx context.Context, gap channels.Gap) []channels.Incoming {
	found := make([][]channels.Incoming, len(gap.Places))
	turn := make(chan struct{}, lookups)
	var all sync.WaitGroup
	for n, place := range gap.Places {
		all.Go(func() {
			turn <- struct{}{}
			defer func() { <-turn }()
			var err error
			if place.Thread != "" {
				found[n], err = l.thread(ctx, place, gap.Since)
			} else {
				found[n], err = l.history(ctx, place, gap)
			}
			if err != nil {
				l.Log(integration.Unreachable) // what's said from now on matters more
			}
		})
	}
	all.Wait()
	return slices.Concat(found...)
}

type page struct {
	Messages []message
	Next     next `json:"response_metadata"`
}

// history also looks into threads that nobody asked about, because an answer to any message starts
// one. Such a message can be older than the gap, so this looks at some of those too.
func (l *line) history(ctx context.Context, place channels.Place, gap channels.Gap) ([]channels.Incoming, error) {
	b := l.bot
	b.address = place.Room
	channel, err := b.channel(ctx)
	if err != nil {
		return nil, err
	}
	var out []channels.Incoming
	q := url.Values{"channel": {channel}, "limit": {strconv.Itoa(perPage)}}
	looked := 0
	for range pages {
		var p page
		if err := b.call(ctx, "conversations.history", q, &p); err != nil {
			return out, err
		}
		before := false
		for _, m := range p.Messages {
			if since(m.Latest, gap.Since) && !slices.Contains(gap.Places, channels.Place{Room: place.Room, Thread: m.TS}) {
				more, err := l.thread(ctx, channels.Place{Room: place.Room, Thread: m.TS}, gap.Since)
				if err != nil {
					l.Log(integration.Unreachable)
				}
				out = append(out, more...)
			}
			if !since(m.TS, gap.Since) {
				before = true
			} else if u, ok := l.said(m, place.Room); ok {
				out = append(out, u)
			}
		}
		looked += len(p.Messages)
		if before && looked >= perPage || p.Next.Cursor == "" {
			break
		}
		q.Set("cursor", p.Next.Cursor)
	}
	slices.SortStableFunc(out, func(a, b channels.Incoming) int { return strings.Compare(a.MessageID, b.MessageID) })
	return out, nil
}

func (l *line) thread(ctx context.Context, place channels.Place, from time.Time) ([]channels.Incoming, error) {
	b := l.bot
	b.address = place.Room
	channel, err := b.channel(ctx)
	if err != nil {
		return nil, err
	}
	var out []channels.Incoming
	q := url.Values{"channel": {channel}, "ts": {place.Thread}, "oldest": {strconv.FormatInt(from.Unix(), 10)}, "limit": {strconv.Itoa(perPage)}}
	for range pages {
		var p page
		if err := b.call(ctx, "conversations.replies", q, &p); err != nil {
			return out, err
		}
		for _, m := range p.Messages { // the first one is what the thread hangs from
			if u, ok := l.said(m, place.Room); ok && m.answers() && since(m.TS, from) {
				out = append(out, u)
			}
		}
		if p.Next.Cursor == "" {
			break
		}
		q.Set("cursor", p.Next.Cursor)
	}
	return out, nil
}

// since reports whether a message came after a time. Its ID is when that was.
func since(ts string, from time.Time) bool {
	seconds, _, _ := strings.Cut(ts, ".")
	n, err := strconv.ParseInt(seconds, 10, 64)
	return err == nil && n >= from.Unix()
}
