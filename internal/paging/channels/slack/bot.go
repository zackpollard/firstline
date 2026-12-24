package slack

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// bot is an app that people made in their own workspace. It connects to Slack by itself, so nothing
// has to be reachable from outside.
type bot struct {
	integration.Runtime
	pacer *channels.Pacer
	// The app-level token opens the connection, and the other one is for everything else.
	appToken, token string
	// address is a channel's ID, or the account that a private chat is with.
	address              string
	flat, approve, every bool
	urgency              channels.Priority // of what it sends right now
	off                  *atomic.Bool      // Slack said that Socket Mode is off
}

var (
	_ channels.Chat           = bot{}
	_ channels.Linker         = bot{}
	_ channels.Finder         = bot{}
	_ channels.FormatReporter = bot{}
)

func (b bot) Account() string { return b.token }

// isAccount tells a person's ID from a channel's.
func isAccount(id string) bool { return strings.HasPrefix(id, "U") || strings.HasPrefix(id, "W") }

func (b bot) Address() (string, string) {
	if isAccount(b.address) {
		return b.address, b.address
	}
	return b.address, ""
}

func (b bot) Features() channels.Features {
	return channels.Features{Edit: true, Buttons: true, Threads: true, Under: true, Forms: true, Reactions: true, Rings: isAccount(b.address), Longest: roomy}
}

func (b bot) Preferences() channels.Preferences {
	return channels.Preferences{Topics: !b.flat, Approvals: b.approve, EveryIncident: b.every}
}

func (b bot) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	ts, err := b.Write(ctx, m.Post())
	return channels.Result{Ref: ts}, err
}

// key is for what's remembered about a bot and one of its chats, or about all of them.
func (b bot) key(about string) [sha256.Size]byte {
	return sha256.Sum256([]byte(b.token + "\x00" + about))
}

// privateChats has the ID of the chat with each person. It never changes, and each edit needs it.
var privateChats sync.Map

// channel is what Slack calls the chat.
func (b bot) channel(ctx context.Context) (string, error) {
	if !isAccount(b.address) {
		return b.address, nil
	}
	if id, ok := privateChats.Load(b.key(b.address)); ok {
		return id.(string), nil
	}
	var opened struct{ Channel struct{ ID string } }
	if err := b.call(ctx, "conversations.open", object{"users": b.address}, &opened); err != nil {
		return "", err
	}
	if !strings.HasPrefix(opened.Channel.ID, "D") {
		return "", channels.ErrInvalidReply
	}
	privateChats.Store(b.key(b.address), opened.Channel.ID)
	return opened.Channel.ID, nil
}

// Write treats a topic as done, because a thread starts with the first message in it and has the ID
// of the one it hangs from.
func (b bot) Write(ctx context.Context, p channels.ChatPost) (string, error) {
	if p.Kind == "topic" {
		return p.Message, nil
	}
	if p.PrivateTo != "" {
		b.address = p.PrivateTo
	}
	b.urgency = p.Priority()
	command := unpack(p.Answers.Handle).Reply
	if p.Kind != "reaction" && command == "" {
		if err := b.wait(ctx, p.Message != ""); err != nil {
			return "", err
		}
	}
	if p.Kind != "page" { // paging sees its own through
		var cancel context.CancelFunc
		ctx, cancel = channels.SeeThrough(ctx)
		defer cancel()
	}
	if command != "" {
		return "", b.answer(ctx, command, p)
	}
	channel, err := b.channel(ctx)
	if err != nil {
		return "", err
	}
	if p.Kind == "reaction" {
		return p.Message, b.call(ctx, "reactions.add", object{"channel": channel, "timestamp": p.Message, "name": "thumbsup"}, nil)
	}
	p.Buttons = b.linkThreads(ctx, channel, p.Buttons)
	if p.Message == "" {
		return b.post(ctx, channel, p)
	}
	err = b.send(ctx, editing, object{"channel": channel, "ts": p.Message}, p, nil)
	if !errors.Is(err, errTooOld) {
		if err == nil {
			tooOld.Delete(b.key(""))
		}
		return p.Message, err
	}
	// The workspace doesn't let old messages be changed. A new one each time would be too much for
	// what only shows how things are. But somebody waits for what comes of an action.
	tooOld.Store(b.key(""), true)
	if p.Kind == "approval" || p.Kind == "confirmation" {
		return b.post(ctx, channel, p)
	}
	return p.Message, nil
}

// tooOld has the bots whose workspace doesn't let them change an old message.
var tooOld sync.Map

func (b bot) FormatProblem() channels.ChatProblem {
	if _, ok := tooOld.Load(b.key("")); ok {
		return "This Slack workspace doesn’t let older messages be changed, so cards can be out of date. An owner can allow it in the workspace’s settings, under Message editing."
	}
	return ""
}

// wait holds a message until the channel may get another. Edits have a limit of their own, for the
// whole bot.
func (b bot) wait(ctx context.Context, edit bool) error {
	if edit {
		return b.pacer.Wait(ctx, b.token, editing, b.Now(), 0, 1200*time.Millisecond, b.urgency)
	}
	return b.pacer.Wait(ctx, b.token, b.address, b.Now(), 200*time.Millisecond, time.Second, b.urgency)
}

func (b bot) post(ctx context.Context, channel string, p channels.ChatPost) (string, error) {
	where := object{"channel": channel, "mrkdwn": false, "unfurl_links": false, "unfurl_media": false}
	switch {
	case p.Thread != "":
		where["thread_ts"] = p.Thread
	case p.Kind == "notice" && p.Reply != "" && !isAccount(b.address):
		// Only one person asked, so the answer goes under what they wrote.
		where["thread_ts"] = p.Reply
	}
	var sent struct{ TS string }
	err := b.send(ctx, posting, where, p, &sent)
	if errors.Is(err, channels.ErrNoThread) {
		// What the thread hung from is gone. The next change of the card finds that out and starts
		// over. Until then this belongs in the chat, because a new thread would hang from the same
		// message.
		delete(where, "thread_ts")
		err = b.send(ctx, posting, where, p, &sent)
	}
	if err == nil && sent.TS == "" {
		err = channels.ErrInvalidReply
	}
	return sent.TS, err
}

// send tries a simpler message if Slack refuses how it's built, and a page even without a button.
// Whatever Slack had against it, somebody has to be told.
func (b bot) send(ctx context.Context, method string, where object, p channels.ChatPost, sent any) error {
	mention := ""
	if p.Kind == "page" && !isAccount(b.address) {
		mention = p.For
	}
	// Phones show the text in the notification.
	where["parse"], where["text"] = "none", caption(p, mention, shortest)
	where["blocks"] = render(p, mention)
	err := b.call(ctx, method, where, sent)
	refused := func() bool {
		return errors.Is(err, errForm) || p.Kind == "page" && errors.Is(err, channels.StatusError(http.StatusBadRequest))
	}
	if refused() {
		where["blocks"] = simple(p, mention)
		err = b.call(ctx, method, where, sent)
	}
	if p.Kind == "page" && refused() {
		delete(where, "blocks")
		where["text"] = caption(p, mention, simplest) + escape(links(p), 500)
		err = b.call(ctx, method, where, sent)
	}
	return err
}

func caption(p channels.ChatPost, mention string, most int) string {
	text := escape(p.Plain(), most)
	if mention != "" {
		text = "<@" + mention + "> " + text
	}
	return cmp.Or(text, "Firstline")
}

// linkThreads points buttons at a thread instead of the console.
func (b bot) linkThreads(ctx context.Context, channel string, list []channels.Button) []channels.Button {
	if !slices.ContainsFunc(list, func(v channels.Button) bool { return v.Thread != "" }) {
		return list
	}
	me, err := b.whoami(ctx)
	if err != nil {
		return list
	}
	list = slices.Clone(list)
	for n, v := range list {
		if v.Thread != "" {
			list[n].URL = me.URL + "archives/" + channel + "/p" + strings.ReplaceAll(v.Thread, ".", "")
		}
	}
	return list
}

// identity is who the bot is, and where.
type identity struct {
	URL, User, Team string
	ID              string `json:"user_id"`
	TeamID          string `json:"team_id"`
}

func (b bot) whoami(ctx context.Context) (identity, error) {
	var me identity
	err := b.call(ctx, "auth.test", object{}, &me)
	if err == nil && (me.ID == "" || !strings.HasPrefix(me.URL, "https://")) {
		err = channels.ErrInvalidReply
	}
	return me, err
}

// handle is what it takes to confirm something, and to answer it.
type handle struct {
	Envelope string `json:"envelope,omitempty"`
	Channel  string `json:"channel,omitempty"`
	// Reply is where the answer to a command goes. Only whoever sent the command sees that.
	Reply string `json:"reply,omitempty"`
}

func (h handle) pack() string {
	raw, _ := json.Marshal(h) // strings can always be written
	return string(raw)
}

func unpack(text string) (h handle) {
	_ = json.Unmarshal([]byte(text), &h) // there's none for what nobody asked for
	return h
}

// answer shows something to whoever sent a command, and to nobody else.
func (b bot) answer(ctx context.Context, address string, p channels.ChatPost) error {
	p.Buttons = slices.DeleteFunc(slices.Clone(p.Buttons), func(v channels.Button) bool { return v.URL == "" })
	return channels.Post(ctx, b.HTTP(), address, object{"response_type": "ephemeral", "text": caption(p, "", shortest), "blocks": render(p, "")}, nil)
}

// Tell uses a message that only one person sees. It stays until they reload Slack, so it's left out
// when the chat says the same.
func (b bot) Tell(ctx context.Context, u channels.Incoming, a channels.Answer) error {
	if a.Shown {
		return nil
	}
	b.urgency = channels.Answering
	data := object{"channel": unpack(u.Handle).Channel, "user": u.Account, "text": escape(a.Text, simplest), "blocks": []object{paragraph(styled(clip(a.Text, simplest)))}}
	if u.Thread != "" {
		data["thread_ts"] = u.Thread
	}
	return b.call(ctx, "chat.postEphemeral", data, nil)
}

// appID is in the app-level token, although Slack's documentation doesn't say so.
var appID = regexp.MustCompile(`^xapp-\d+-(A[A-Z0-9]+)-`)

// Link leads to the bot, or at least to its workspace. No link can bring a message, so people send
// the code themselves.
func (b bot) Link(ctx context.Context, code string) (channels.Invite, error) {
	me, err := b.whoami(ctx)
	if err != nil {
		return channels.Invite{}, err
	}
	// If the other token were wrong, they'd only notice that nobody answers.
	if err := b.call(ctx, opening, object{}, nil); err != nil {
		return channels.Invite{}, err
	}
	invite := channels.Invite{URL: me.URL, Text: code}
	if app := appID.FindStringSubmatch(b.appToken); app != nil {
		invite.URL = "https://slack.com/app_redirect?" + url.Values{"app": {app[1]}, "team": {me.TeamID}}.Encode()
	}
	return invite, nil
}

// Find lists the channels that the bot was invited to.
func (b bot) Find(ctx context.Context) (channels.Found, error) {
	var found channels.Found
	ask := url.Values{"types": {"public_channel,private_channel"}, "exclude_archived": {"true"}, "limit": {"200"}}
	for range 10 {
		var page struct {
			Channels []channels.Room
			Next     next `json:"response_metadata"`
		}
		if err := b.call(ctx, "users.conversations", ask, &page); err != nil {
			return found, err
		}
		for _, c := range page.Channels {
			found.Rooms = append(found.Rooms, channels.Room{ID: c.ID, Name: "#" + c.Name})
		}
		if page.Next.Cursor == "" {
			break
		}
		ask.Set("cursor", page.Next.Cursor)
	}
	return found, nil
}

// next is where a list goes on.
type next struct {
	Cursor string `json:"next_cursor"`
}
