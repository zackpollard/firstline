package discord

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// bot works in one channel of a server, or in somebody's private chat. An account is written as @
// and its ID, also as the address of a private chat, because Discord's IDs all look alike.
type bot struct {
	integration.Runtime
	pacer                *channels.Pacer
	token, address       string
	flat, approve, every bool
	urgency              channels.Priority
	session              *session
}

var (
	_ channels.Channel    = bot{}
	_ channels.Chat       = bot{}
	_ channels.Linker     = bot{}
	_ channels.Finder     = bot{}
	_ channels.Configurer = bot{}
)

func (b bot) Account() string { return b.token }

func (b bot) Address() (string, string) {
	if strings.HasPrefix(b.address, "@") {
		return b.address, b.address
	}
	return b.address, ""
}

// Features leaves out pins, because Discord tells the whole channel about each one. There's no
// TopicEditor for the same reason, and because a thread can hardly ever be renamed.
func (b bot) Features() channels.Features {
	_, private := b.Address()
	return channels.Features{Edit: true, Buttons: true, Threads: private == "", Under: private == "", Files: true, Reactions: true, Forms: true}
}

func (b bot) Preferences() channels.Preferences {
	return channels.Preferences{Topics: !b.flat, Approvals: b.approve, EveryIncident: b.every}
}

func (b bot) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	id, err := b.Write(ctx, m.Post())
	return channels.Result{Ref: id}, err
}

func (b bot) Write(ctx context.Context, p channels.ChatPost) (string, error) {
	b.urgency = p.Priority()
	if h := unpack(p.Answers); h.Token != "" && p.Kind == "notice" {
		return "", b.whisper(ctx, h, rich(p))
	}
	address := b.address
	if p.PrivateTo != "" {
		address, p.Thread, p.Reply = p.PrivateTo, "", ""
	}
	if p.Kind != "reaction" && (p.Kind != "topic" || p.Idle) { // the others aren't messages, so they don't take a turn
		if err := b.pacer.Wait(ctx, b.token, address, b.Now(), 20*time.Millisecond, time.Second, b.urgency); err != nil {
			return "", err
		}
	}
	if p.Kind != "page" { // paging sees its own through
		var cancel context.CancelFunc
		ctx, cancel = channels.SeeThrough(ctx)
		defer cancel()
	}
	var id string
	err := b.at(ctx, address, p.Thread, func(channel string) (err error) {
		switch p.Kind {
		case "topic":
			id, err = b.branch(ctx, address, channel, p)
		case "reaction":
			id, err = p.Message, b.ask(ctx, address, http.MethodPut, "/channels/"+channel+"/messages/"+p.Message+"/reactions/%F0%9F%91%8D/@me", nil, nil)
		default:
			id, err = b.post(ctx, address, channel, p)
		}
		return err
	})
	return id, explain(err, p.Thread)
}

// post sends a message or changes one. It tries a simpler one if Discord refuses how it's built, and
// a page even without a button. Whatever Discord had against it, somebody has to be told.
func (b bot) post(ctx context.Context, address, channel string, p channels.ChatPost) (string, error) {
	refused := func(err error) bool { return errors.Is(err, channels.StatusError(http.StatusBadRequest)) }
	noLink := func(string) bool { return false }
	id, err := b.deliver(ctx, address, channel, p, render(p))
	if refused(err) {
		id, err = b.deliver(ctx, address, channel, p, simple(p, noLink))
	}
	if p.Kind == "page" && refused(err) {
		id, err = b.deliver(ctx, address, channel, p, simple(p.OnlyLinks(), noLink))
	}
	return id, err
}

func (b bot) deliver(ctx context.Context, address, channel string, p channels.ChatPost, m message) (string, error) {
	method, path := http.MethodPost, "/channels/"+channel+"/messages"
	if p.Message != "" {
		// Only so many edits of an old message are allowed, and that's no reason to hold up the others.
		method, path, address = http.MethodPatch, path+"/"+p.Message, address+"/"+p.Message
	} else {
		if p.Kind != "page" {
			m.Flags |= silent
		}
		if p.Reply != "" {
			m.Reference = &reference{Message: p.Reply}
		}
	}
	var body any = m
	if m.file != "" {
		body = upload{m, m.file}
	}
	var sent struct{ ID string }
	err := b.ask(ctx, address, method, path, body, &sent)
	if code(err) == archivedThread {
		// A message opens a thread again, but an edit doesn't.
		if err = b.ask(ctx, address, http.MethodPatch, "/channels/"+channel, object{"archived": false}, nil); err == nil {
			err = b.ask(ctx, address, method, path, body, &sent)
		}
	}
	if err == nil && sent.ID == "" {
		err = channels.ErrInvalidReply
	}
	return sent.ID, err
}

// quiet is how many minutes nobody has to write in a thread before Discord puts it away. It lasts a
// weekend.
const quiet = 3 * 24 * 60

// branch starts the thread of a card. It gets the card's ID.
func (b bot) branch(ctx context.Context, address, channel string, p channels.ChatPost) (string, error) {
	var thread struct{ ID string }
	name := channels.Clip(channels.Headline(p.Title), 100)
	if name == "" {
		name = "Incident"
	}
	// Threads have a limit of their own, and what's asked now can go under the card meanwhile.
	err := b.ask(ctx, address+"/threads", http.MethodPost, "/channels/"+channel+"/messages/"+p.Message+"/threads", object{"name": name, "auto_archive_duration": quiet}, &thread)
	if code(err) == alreadyHasThread {
		// Somebody was faster, or it was deleted since. A message only ever has one.
		if there := b.ask(ctx, address, http.MethodGet, "/channels/"+p.Message, nil, &thread); there != nil && code(there) != unknownChannel {
			return "", there
		}
		err = nil
		if thread.ID == "" {
			return "", channels.StatusError(http.StatusBadRequest)
		}
	}
	if err == nil && thread.ID == "" {
		err = channels.ErrInvalidReply
	}
	return thread.ID, err
}

// handle is what it takes to answer a press or a command. Its token works for a quarter of an hour.
type handle struct {
	ID, App, Token string
	Command        bool `json:",omitempty"`
}

func (h handle) pack() string {
	raw, _ := json.Marshal(h) // strings can always be written
	return string(raw)
}

func unpack(u channels.Incoming) (h handle) {
	_ = json.Unmarshal([]byte(u.Handle), &h) // a text has none
	return h
}

// The ways to answer a press or a command.
const (
	answerNow    = 4
	answerLater  = 5 // shows that it's being worked on
	answerSilent = 6
	answerForm   = 9
)

func (b bot) reply(ctx context.Context, h handle, kind int, data any) error {
	b.urgency = channels.Answering
	answer := object{"type": kind}
	if data != nil {
		answer["data"] = data
	}
	return b.ask(ctx, h.ID, http.MethodPost, "/interactions/"+h.ID+"/"+h.Token+"/callback", answer, nil)
}

// whisper says something that only whoever pressed or asked can see.
func (b bot) whisper(ctx context.Context, h handle, m message) error {
	b.urgency = channels.Answering
	path := "/webhooks/" + h.App + "/" + h.Token
	var err error
	if h.Command {
		err = b.ask(ctx, h.ID, http.MethodPatch, path+"/messages/@original", m, nil)
	} else {
		m.Flags |= forOnePerson
		err = b.ask(ctx, h.ID, http.MethodPost, path, m, nil)
	}
	if errors.Is(err, channels.StatusError(http.StatusNotFound)) { // it wasn't confirmed, so this has to do that
		m.Flags |= forOnePerson
		err = b.reply(ctx, h, answerNow, m)
	}
	return err
}

// Tell leaves out what the chat shows anyway, because the answer stays until somebody closes it.
func (b bot) Tell(ctx context.Context, u channels.Incoming, answer channels.Answer) error {
	if answer.Shown {
		return nil
	}
	return b.whisper(ctx, unpack(u), message{Content: escape(channels.Clip(answer.Text, 900)), Components: []component{}, Flags: noPreviews})
}
