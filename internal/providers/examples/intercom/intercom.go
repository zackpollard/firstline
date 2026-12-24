// Package intercom is a fictional chat app that holds a connection. It brings each press and each
// text once, with an ID, and wants to hear within three seconds that it got there. An incident's
// thread hangs from its card and has the same ID. A person's own room always rings. A house without a bot can still have its pages read out.
package intercom

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	api = "https://intercom.invalid/api/"
	// longest is how many characters a message can have.
	longest = 4000
	// margin is what a confirmation needs to get there. The app waits for three seconds.
	margin = time.Second
)

type app struct {
	integration.Runtime
	pacer                *channels.Pacer
	key, room            string
	flat, approve, every bool
	urgency              channels.Priority
}

var (
	_ channels.Chat   = app{}
	_ channels.Linker = app{}
	_ channels.Finder = app{}
)

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "intercom", Name: "Intercom", Description: "Talk to the house.", Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				integration.Required("key", "Bot key", "secret"),
				integration.Required("room", "Room", "text"),
				{Name: "topics", Label: "One thread per incident", Type: "boolean", Default: "true"},
				{Name: "everyIncident", Label: "Every incident", Type: "boolean", Help: "Also shows the ones that don't need you, without a sound. In your own room each one rings."},
				{Name: "approve", Label: "Approve from this chat", Type: "boolean"},
				integration.Required("speaker", "Speaker address", "secret"),
			},
			Capabilities: []integration.Capability{{Name: "chat"}},
			Display: integration.Display{
				Icon: "message",
				Ways: []integration.Way{
					{Label: "a bot", Fields: []string{"key", "room", "topics", "everyIncident", "approve"}, Steps: []integration.Step{{Say: "Add a bot to the house and copy its key.", Code: &integration.Code{Label: "Bot", Text: "name: Firstline"}}}},
					{Label: "a speaker", Help: "Only reads pages out.", Fields: []string{"speaker"}},
				},
				Chat: &integration.ChatSetup{Address: "room", Unlinked: "@nobody", Approval: "approve", Help: "Send the bot the code that Firstline shows.", Rooms: true},
			},
		},
		Example: `{"key":"private-value","room":"hall"}`,
		Others:  []string{`{"speaker":"https://intercom.invalid/speak/private-value"}`},
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			if cfg["speaker"] != "" {
				return speaker{s.HTTP(), cfg["speaker"]}
			}
			return app{Runtime: s, pacer: s.Pacer, key: cfg["key"], room: cfg["room"], flat: cfg["topics"] == "false", approve: cfg["approve"] == "true", every: cfg["everyIncident"] == "true"}
		},
		Check: func(cfg map[string]string) error {
			if cfg["speaker"] != "" {
				return channels.SecretURL("speaker")(cfg)
			}
			return nil
		},
		// JSON can need six bytes for a character.
		Longest: 6*longest + 1024,
	}
}

// speaker only sends pages.
type speaker struct {
	client  integration.HTTP
	address string
}

func (s speaker) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	return channels.Result{}, channels.Post(ctx, s.client, s.address, map[string]string{"text": m.Fit(longest, channels.Characters, channels.Message.Linked)}, nil)
}

func (a app) Account() string { return a.key }

// Address is private for a person's own room, which is called like their account.
func (a app) Address() (string, string) {
	if strings.HasPrefix(a.room, "@") {
		return a.room, a.room
	}
	return a.room, ""
}

func (a app) Features() channels.Features {
	_, private := a.Address()
	return channels.Features{Edit: true, Buttons: true, Threads: true, Under: true, Forms: true, Pins: true, Rings: private != ""}
}

func (a app) Preferences() channels.Preferences {
	return channels.Preferences{Topics: !a.flat, Approvals: a.approve, EveryIncident: a.every}
}

// ask sends one request to the bot's interface. What it's about counts against the limits.
func (a app) ask(ctx context.Context, what, about string, data, answer any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return channels.ErrInvalidReply
	}
	return a.pacer.Do(a.key, about, a.Now, a.urgency, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+what, strings.NewReader(string(raw)))
		if err != nil {
			return channels.ErrInvalidReply
		}
		req.Header.Set("Authorization", "Bearer "+a.key)
		req.Header.Set("Content-Type", "application/json")
		res, err := a.HTTP().Do(req)
		if err != nil {
			return channels.Unreachable(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			var refused struct{ Gone string }
			if json.NewDecoder(res.Body).Decode(&refused) == nil && refused.Gone != "" {
				if refused.Gone == "thread" {
					return channels.ErrNoThread
				}
				return channels.StatusError(http.StatusBadRequest)
			}
			return channels.ResponseError(res)
		}
		if answer != nil && json.NewDecoder(res.Body).Decode(answer) != nil {
			return channels.ErrInvalidReply
		}
		return nil
	})
}

type button struct {
	Label string `json:"label"`
	Value string `json:"value,omitempty"`
	URL   string `json:"url,omitempty"`
	Asks  bool   `json:"asks,omitempty"`
	Done  bool   `json:"done,omitempty"`
}

type message struct {
	Room    string   `json:"room"`
	Thread  string   `json:"thread,omitempty"`
	ID      string   `json:"id,omitempty"`
	Reply   string   `json:"reply,omitempty"`
	Text    string   `json:"text"`
	Code    string   `json:"code,omitempty"`
	Buttons []button `json:"buttons,omitempty"`
	// Ring is the one person who hears it. Without that it makes no sound.
	Ring string `json:"ring,omitempty"`
}

func (a app) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	id, err := a.Write(ctx, m.Post())
	return channels.Result{Ref: id}, err
}

func (a app) Write(ctx context.Context, p channels.ChatPost) (string, error) {
	room := a.room
	if p.PrivateTo != "" {
		room = p.PrivateTo
	}
	a.urgency = p.Priority()
	if p.Kind == "topic" && !p.Idle || p.Kind == "pin" || p.Kind == "unpin" {
		// These aren't messages, so they don't take a turn.
	} else if err := a.pacer.Wait(ctx, a.key, room, a.Now(), 50*time.Millisecond, time.Second, a.urgency); err != nil {
		return "", err
	}
	if p.Kind != "page" { // paging sees its own through
		var cancel context.CancelFunc
		ctx, cancel = channels.SeeThrough(ctx)
		defer cancel()
	}
	var answer struct{ ID string }
	switch p.Kind {
	case "topic":
		err := a.ask(ctx, "thread", room, map[string]string{"message": p.Message, "name": channels.Headline(p.Title)}, &answer)
		return answer.ID, err
	case "pin", "unpin":
		return p.Message, a.ask(ctx, p.Kind, room, map[string]string{"message": p.Message}, nil)
	}
	m := a.render(p)
	m.Room = room
	if err := a.ask(ctx, "post", room, m, &answer); err != nil {
		return "", err
	}
	if answer.ID == "" {
		return "", channels.ErrInvalidReply
	}
	return answer.ID, nil
}

// render fits a post into a message. The app shows a text as it is, so nothing in it can pass for a
// link or a mention. An action that isn't there as a whole can't be approved.
func (a app) render(p channels.ChatPost) message {
	m := message{Thread: p.Thread, ID: p.Message, Reply: p.Reply, Code: p.Code}
	p.Code = ""
	m.Text = p.Plain()
	if p.File != "" {
		m.Text, m.Code = m.Text+"\nThe rest is in the console.", p.File
	}
	whole := channels.Characters(m.Text)+channels.Characters(m.Code) <= longest
	if !whole {
		m.Text = clip(m.Text, longest/2)
		m.Code = clip(m.Code, longest/2)
	}
	if p.Kind == "page" {
		_, private := a.Address()
		m.Ring = cmp.Or(p.For, private)
	}
	for _, b := range p.Buttons {
		if !whole && b.URL == "" && (p.Kind == "approval" || p.Kind == "confirmation") {
			continue
		}
		if len(m.Buttons) == 25 {
			break
		}
		m.Buttons = append(m.Buttons, button{Label: clip(b.Label, 60), Value: b.Value, URL: b.URL, Asks: b.Asks, Done: b.Done})
	}
	return m
}

func clip(text string, most int) string {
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

// Tell uses the ID of the press, which works for a while after it.
func (a app) Tell(ctx context.Context, u channels.Incoming, answer channels.Answer) error {
	a.urgency = channels.Answering
	return a.ask(ctx, "tell", "", map[string]any{"press": u.Handle, "text": clip(answer.Text, 200)}, nil)
}

func (a app) Link(ctx context.Context, code string) (channels.Invite, error) {
	var bot struct{ Name string }
	if err := a.ask(ctx, "me", "", nil, &bot); err != nil {
		return channels.Invite{}, err
	}
	return channels.Invite{URL: "https://intercom.invalid/talk/" + bot.Name, Text: code}, nil
}

func (a app) Find(ctx context.Context) (channels.Found, error) {
	var found channels.Found
	err := a.ask(ctx, "rooms", "", nil, &found.Rooms)
	found.Add = "https://intercom.invalid/add"
	return found, err
}

// event is what comes in on a line, or from a look at what was said before.
type event struct {
	Type, ID, By, Room, Thread, Message, Reply, Text, Button, Form string
	Forwarded, ToBot                                               bool
}

func (e event) incoming() channels.Incoming {
	return channels.Incoming{
		Update:  channels.Update{MessageID: e.Message, Token: e.Button, Recipient: e.Room, Text: e.Text},
		Event:   e.ID,
		Account: e.By, Thread: e.Thread, Reply: e.Reply, Form: e.Form, Forwarded: e.Forwarded, ToBot: e.ToBot,
	}
}

type line struct {
	app
	socket *channels.Socket
	mu     sync.Mutex
	missed []channels.Incoming
}

// Connect gets a ticket first. The app forgets what it couldn't deliver, so this looks up the texts
// of the time in which nobody listened. It does so once it listens, or one could fall in between.
func (a app) Connect(ctx context.Context, gap channels.Gap) (channels.Connection, error) {
	var ticket struct{ Address string }
	if err := a.ask(ctx, "line", "", nil, &ticket); err != nil {
		return nil, err
	}
	socket, err := channels.Dial(ctx, a, ticket.Address)
	if err != nil {
		return nil, err
	}
	l := &line{app: a, socket: socket}
	if raw, err := socket.Next(ctx); err != nil {
		l.Close()
		return nil, err
	} else if e := (event{}); json.Unmarshal(raw, &e) != nil || e.Type != "welcome" {
		l.Close()
		return nil, channels.ErrInvalidReply
	}
	if !gap.Since.IsZero() {
		for _, place := range gap.Places {
			var said []event
			if err := a.ask(ctx, "said", "", map[string]any{"room": place.Room, "thread": place.Thread, "since": gap.Since}, &said); err != nil {
				a.Log(integration.Unreachable)
				continue // what's said from now on matters more
			}
			for _, e := range said {
				l.missed = append(l.missed, e.incoming())
			}
		}
	}
	return l, nil
}

func (l *line) Read(ctx context.Context, _ int64) ([]channels.Incoming, error) {
	l.mu.Lock()
	missed := l.missed
	l.missed = nil
	l.mu.Unlock()
	if len(missed) > 0 {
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
		var e event
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		switch e.Type {
		case "press":
			u := e.incoming()
			u.CallbackID, u.Handle, u.AnswerBy = e.ID, e.ID, l.Now().Add(3*time.Second-margin)
			return []channels.Incoming{u}, nil
		case "text":
			u := e.incoming()
			u.Handle, u.AnswerBy = e.ID, l.Now().Add(3*time.Second-margin)
			return []channels.Incoming{u}, nil
		case "moving": // it hangs up soon, and wants another line before that
			return nil, channels.ErrClosed
		}
	}
}

func (l *line) Received(ctx context.Context, u channels.Incoming) error {
	return l.socket.Send(ctx, map[string]string{"got": u.Handle})
}

func (l *line) Close() { l.socket.Close(1000) }
