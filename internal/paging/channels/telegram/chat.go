package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

type object = map[string]any

// longest is how many characters a rich message can have.
const longest = 32768

type message struct {
	ID     int64 `json:"message_id"`
	Thread int64 `json:"message_thread_id"`
	Chat   struct {
		ID   int64
		Type string
	}
	From struct {
		ID  int64
		Bot bool `json:"is_bot"`
	}
	Reply                                         *message `json:"reply_to_message"`
	Origin                                        any      `json:"forward_origin"`
	Text                                          string
	Photo, Document, Video, Audio, Voice, Sticker any
}

func (t Channel) Features() channels.Features {
	f := channels.Features{Edit: true, Buttons: true, Threads: true, Drafts: true, Reactions: true, Files: true, Pins: true, Queue: true}
	if t.FormatProblem() == "" {
		f.Longest = longest
	}
	return f
}
func (t Channel) Address() (string, string) {
	if strings.HasPrefix(t.ChatID, "-") {
		return t.ChatID, ""
	}
	return t.ChatID, t.ChatID
}

// number is an ID the way Telegram wants it, and text the way everything else has it. Telegram
// has none that's zero.
func number(id string) int64 {
	n, _ := strconv.ParseInt(id, 10, 64)
	return n
}
func text(id int64) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatInt(id, 10)
}
func (t Channel) Preferences() channels.Preferences {
	return channels.Preferences{Topics: !t.Flat, Approvals: t.Approve, EveryIncident: t.Every}
}
func (t Channel) name(ctx context.Context) (string, error) {
	var me struct{ Username string }
	if err := t.call(ctx, "getMe", object{}, &me); err != nil {
		return "", err
	}
	if !username.MatchString(me.Username) {
		return "", channels.ErrInvalidReply
	}
	return me.Username, nil
}
func (t Channel) Link(ctx context.Context, code string) (channels.Invite, error) {
	name, err := t.name(ctx)
	if err != nil {
		return channels.Invite{}, err
	}
	return channels.Invite{URL: "https://t.me/" + name + "?start=" + code}, nil
}

// named is a command for one bot of a group, by name.
var named = regexp.MustCompile(`^/\w+@(\w+)(\s|$)`)

// ours reports whether a text is for this bot, and not a command for another one.
func (t Channel) ours(ctx context.Context, text string) bool {
	to := named.FindStringSubmatch(text)
	if to == nil {
		return true
	}
	name, err := t.name(ctx)
	return err != nil || strings.EqualFold(name, to[1])
}

// polling is a connection to a bot whose updates Telegram keeps for a day, so there's nothing to
// open, to confirm or to close.
type polling struct{ Channel }

func (polling) Received(context.Context, channels.Incoming) error { return nil }
func (polling) Close()                                            {}

func (t Channel) Connect(context.Context, channels.Gap) (channels.Connection, error) {
	return polling{t}, nil
}

func (t Channel) Tell(ctx context.Context, u channels.Incoming, a channels.Answer) error {
	return t.Answer(ctx, u.Update, a.Text)
}

func (t Channel) Read(ctx context.Context, offset int64) ([]channels.Incoming, error) {
	var updates []struct {
		ID       int64 `json:"update_id"`
		Message  message
		Callback struct {
			ID, Data string
			From     struct {
				ID  int64
				Bot bool `json:"is_bot"`
			}
			Message message
		} `json:"callback_query"`
	}
	if err := t.call(ctx, "getUpdates", object{"offset": offset, "timeout": 50, "allowed_updates": []string{"message", "callback_query"}}, &updates); err != nil {
		return nil, err
	}
	var list []channels.Incoming
	for _, v := range updates {
		m, q := v.Message, v.Callback
		if q.ID != "" {
			m = q.Message
			m.From = q.From
		}
		u := channels.Incoming{Update: channels.Update{ID: v.ID, CallbackID: q.ID, Token: q.Data, Recipient: text(m.Chat.ID), MessageID: text(m.ID), Text: m.Text}, Thread: text(m.Thread), Forwarded: m.Origin != nil, Attachment: m.Photo != nil || m.Document != nil || m.Audio != nil || m.Video != nil || m.Voice != nil || m.Sticker != nil}
		if m.From.ID > 0 && !m.From.Bot {
			u.Account = text(m.From.ID)
		}
		if m.Reply != nil {
			u.Reply = text(m.Reply.ID)
			// Whatever is written in a topic replies to the message that started it.
			bot, _, _ := strings.Cut(t.Token, ":")
			u.ToBot = m.Reply.ID != m.Thread && text(m.Reply.From.ID) == bot
		}
		if q.ID == "" && !t.ours(ctx, m.Text) {
			u.Text = ""
		}
		list = append(list, u)
	}
	return list, nil
}
func clip(s string, n int) string {
	if channels.Characters(s) <= n {
		return s
	}
	for i, r := range s {
		n--
		if r > 0xffff {
			n--
		}
		if n < 1 {
			return s[:i] + "…"
		}
	}
	return s
}

var refused sync.Map
var errFormat = errors.New("rich messages refused")

func (t Channel) FormatProblem() channels.ChatProblem {
	if _, ok := refused.Load(sha256.Sum256([]byte(t.Token + "\x00" + t.ChatID))); ok {
		return "This chat refused rich messages. Firstline is using simpler text. Check the bot’s permission to send rich messages."
	}
	return ""
}

func (t Channel) payload(p channels.ChatPost, plain bool) (string, object) {
	data := object{"chat_id": t.ChatID}
	if p.PrivateTo != "" {
		data["chat_id"] = p.PrivateTo
	}
	if p.Thread != "" && p.Kind != "reaction" { // a message has the same ID in every topic
		data["message_thread_id"] = number(p.Thread)
	}
	switch p.Kind {
	case "topic":
		data["name"] = clip(p.Title, 128)
		return "createForumTopic", data
	case "pin", "unpin":
		data["message_id"] = number(p.Message)
		if p.Kind == "pin" {
			data["disable_notification"] = true
		}
		return p.Kind + "ChatMessage", data
	case "reaction":
		data["message_id"] = number(p.Message)
		data["reaction"] = []object{{"type": "emoji", "emoji": "👍"}}
		return "setMessageReaction", data
	}
	method := "sendMessage"
	if p.Kind == "draft" {
		method = "sendMessageDraft"
		data["chat_id"] = number(t.ChatID)
		data["draft_id"] = number(p.Message)
	} else if p.Message != "" {
		method = "editMessageText"
		delete(data, "message_thread_id")
		data["message_id"] = number(p.Message)
	} else {
		data["disable_notification"] = p.Kind != "page"
		if p.Reply != "" {
			data["reply_parameters"] = object{"message_id": number(p.Reply), "allow_sending_without_reply": true}
		}
	}
	content := blocks(p)
	complete := fits(content)
	if plain {
		text := p.Plain()
		if channels.Characters(text) > 4096 && p.Kind == "approval" {
			text = "Review the full action in the console. It is too long for this chat.\n" + text
		}
		data["text"] = "<pre>" + html.EscapeString(clip(text, 4096)) + "</pre>"
		data["parse_mode"] = "HTML"
	} else {
		if !complete {
			text := p.Plain()
			if p.Kind == "approval" {
				text = "Review the full action in the console. It is too long for this chat.\n" + text
			}
			if utf8.RuneCountInString(text) > longest {
				text = string([]rune(text)[:longest-1]) + "…"
			}
			content = []object{{"type": "paragraph", "text": text}}
		}
		data["rich_message"] = object{"blocks": content, "skip_entity_detection": true}
		switch method {
		case "sendMessage":
			method = "sendRichMessage"
		case "sendMessageDraft":
			method = "sendRichMessageDraft"
		}
	}
	var rows [][]object
	last := -1
	for _, b := range p.Buttons {
		if (plain && channels.Characters(p.Plain()) > 4096 || !complete) && (p.Kind == "approval" || p.Kind == "confirmation") && b.URL == "" {
			continue
		}

		button := object{"text": clip(b.Label, 60)}
		switch {
		case b.Done:
			button["disabled"] = object{}
		case b.Copy != "":
			if utf8.RuneCountInString(b.Copy) > 256 {
				continue
			}
			button["copy_text"] = object{"text": b.Copy}
		case b.URL != "":
			button["url"] = b.URL
		default:
			if len(b.Value) == 0 || len(b.Value) > 64 {
				continue
			}
			button["callback_data"] = b.Value
		}
		if b.Style != "" {
			button["style"] = b.Style
		}
		if len(rows) == 0 || b.Row != last || len(rows[len(rows)-1]) == 8 {
			rows = append(rows, []object{})
		}
		rows[len(rows)-1] = append(rows[len(rows)-1], button)
		last = b.Row
	}
	if len(rows) > 0 {
		data["reply_markup"] = object{"inline_keyboard": rows}
	}
	if (p.Kind == "prompt" || p.Kind == "question" && len(rows) == 0) && p.Message == "" {
		data["reply_markup"] = object{"force_reply": true, "input_field_placeholder": "Type your reply"}
	}
	return method, data
}

// wait holds a message until the chat and the bot may send another. What isn't a message
// doesn't take a turn, but many topics at once do.
func (t Channel) wait(ctx context.Context, p channels.ChatPost) error {
	switch p.Kind {
	case "reaction", "pin", "unpin":
		return nil
	case "topic":
		if !p.Idle {
			return nil
		}
	}
	if t.pacer == nil {
		return nil
	}
	interval := time.Second
	if strings.HasPrefix(t.ChatID, "-") {
		interval = 3 * time.Second
	}
	return t.pacer.Wait(ctx, t.Token, t.ChatID, t.now(), 35*time.Millisecond, interval, p.Priority())
}

func (t Channel) Write(ctx context.Context, p channels.ChatPost) (string, error) {
	if p.PrivateTo != "" {
		t.ChatID = p.PrivateTo
	}
	if p.Kind == "draft" && p.Message == "" {
		return "", channels.ErrInvalidReply
	}
	t.urgency = p.Priority()
	if err := t.wait(ctx, p); err != nil {
		return "", err
	}
	if p.Kind != "page" { // paging sees its own through
		var cancel context.CancelFunc
		ctx, cancel = channels.SeeThrough(ctx)
		defer cancel()
	}
	if p.File != "" {
		return t.document(ctx, p)
	}
	p.Buttons = t.linkThreads(ctx, p.Buttons)
	p = spellLinks(p, func(link string) bool { return !linkable(link) })
	key := sha256.Sum256([]byte(t.Token + "\x00" + t.ChatID))
	_, plain := refused.Load(key)
	n, err := t.write(ctx, p, plain)
	if !plain && errors.Is(err, errFormat) {
		refused.Store(key, true)
		n, err = t.write(ctx, p, true)
	}
	if p.Kind == "page" && errors.Is(err, channels.StatusError(http.StatusBadRequest)) {
		// Whatever Telegram had against it, somebody has to be told. So this leaves out all that
		// can be left out.
		return t.write(ctx, spellLinks(p, func(string) bool { return true }), true)
	}
	return n, err
}

// linkable reports whether Telegram takes an address on a button. It refuses the whole message
// for one without a dot in its host, like http://localhost:8080.
func linkable(link string) bool {
	u, err := url.Parse(link)
	return err == nil && strings.ContainsAny(u.Hostname(), ".:")
}

// spellLinks writes the addresses of some buttons in the text instead.
func spellLinks(p channels.ChatPost, which func(string) bool) channels.ChatPost {
	buttons := p.Buttons
	p.Buttons, p.Body = nil, slices.Clone(p.Body)
	for _, b := range buttons {
		if b.URL == "" || !which(b.URL) {
			p.Buttons = append(p.Buttons, b)
			continue
		}
		p.Body = append(p.Body, channels.Block{Text: b.Label + ": " + b.URL})
	}
	return p
}

// linkThreads points buttons at a topic, which only has an address in a private chat.
func (t Channel) linkThreads(ctx context.Context, buttons []channels.Button) []channels.Button {
	if _, private := t.Address(); private == "" || !slices.ContainsFunc(buttons, func(b channels.Button) bool { return b.Thread != "" }) {
		return buttons
	}
	name, err := t.name(ctx)
	if err != nil {
		return buttons
	}
	buttons = slices.Clone(buttons)
	for i, b := range buttons {
		if b.Thread != "" {
			buttons[i].URL = "https://t.me/" + name + "/" + b.Thread
		}
	}
	return buttons
}

func (t Channel) write(ctx context.Context, p channels.ChatPost, plain bool) (string, error) {
	if (p.Kind == "text" || p.Kind == "detail") && p.Message == "" {
		text := p.Plain()
		if plain && channels.Characters(text) > 4096 || utf8.RuneCountInString(text) > longest {
			p.File = text
			return t.document(ctx, p)
		}
	}
	method, data := t.payload(p, plain)
	var result struct {
		ID     int64 `json:"message_id"`
		Thread int64 `json:"message_thread_id"`
	}
	if method != "sendMessage" && method != "sendRichMessage" && method != "createForumTopic" {
		return p.Message, t.call(ctx, method, data, nil)
	}
	if err := t.call(ctx, method, data, &result); err != nil {
		return "", err
	}
	if method == "createForumTopic" {
		result.ID = result.Thread
	}
	if result.ID == 0 {
		return "", channels.ErrInvalidReply
	}
	return text(result.ID), nil
}

func (t Channel) document(ctx context.Context, p channels.ChatPost) (string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fields := map[string]string{"chat_id": t.ChatID, "disable_notification": "true"}
	if p.Thread != "" {
		fields["message_thread_id"] = p.Thread
	}
	if p.Reply != "" {
		fields["reply_parameters"] = fmt.Sprintf(`{"message_id":%d,"allow_sending_without_reply":true}`, number(p.Reply))
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return "", err
		}
	}
	part, err := w.CreateFormFile("document", "output.txt")
	if err != nil {
		return "", err
	}
	if _, err = part.Write([]byte(p.File)); err != nil {
		return "", err
	}
	if err = w.Close(); err != nil {
		return "", err
	}
	var sent message
	err = t.post(ctx, "sendDocument", w.FormDataContentType(), buf.Bytes(), &sent)
	if err == nil && sent.ID == 0 {
		err = channels.ErrInvalidReply
	}
	return text(sent.ID), err
}

func (t Channel) Configure(ctx context.Context, console string, canRead bool) error {
	var commands []object
	if canRead {
		for _, v := range [][2]string{{"status", "Health and maintenance"}, {"incidents", "Open incidents"}, {"oncall", "Who is on call"}, {"responder", "What the responder is doing"}, {"help", "How to use this chat"}} {
			commands = append(commands, object{"command": v[0], "description": v[1]})
		}
	}
	_, account := t.Address()
	if account == "" {
		var me struct{ ID int64 }
		if err := t.call(ctx, "getMe", object{}, &me); err != nil {
			return err
		}
		var actor struct {
			Status string
			Pin    bool `json:"can_pin_messages"`
			Topics bool `json:"can_manage_topics"`
		}
		if err := t.call(ctx, "getChatMember", object{"chat_id": t.ChatID, "user_id": me.ID}, &actor); err != nil {
			return err
		}
		if actor.Status == "kicked" || actor.Status == "left" {
			return channels.ChatProblem("The bot was removed from this group. Add it again.")
		}
		if !actor.Pin && !actor.Topics && !t.Flat {
			return channels.ChatProblem("Allow the bot to pin messages and manage topics in this group.")
		}
		if !actor.Pin {
			return channels.ChatProblem("Allow the bot to pin messages in this group.")
		}
		if !actor.Topics && !t.Flat {
			return channels.ChatProblem("Allow the bot to manage topics in this group.")
		}
		return nil
	}
	var current struct{ Name string }
	if err := t.call(ctx, "getMyName", object{}, &current); err != nil {
		return err
	}
	if current.Name == "" {
		if err := t.call(ctx, "setMyName", object{"name": "Firstline"}, nil); err != nil {
			return err
		}
	}
	if !t.Flat {
		if err := t.call(ctx, "setMySettings", object{"has_topics_enabled": true}, nil); err != nil {
			return err
		}
	}
	if err := t.call(ctx, "setMyDescription", object{"description": "Firstline sends incident pages here. Reply to a card to talk to the responder."}, nil); err != nil {
		return err
	}
	if err := t.call(ctx, "setMyCommands", object{"scope": object{"type": "chat", "chat_id": t.ChatID}, "commands": append([]object{}, commands...)}, nil); err != nil {
		return err
	}
	if strings.HasPrefix(console, "https://") && linkable(console) {
		return t.call(ctx, "setChatMenuButton", object{"chat_id": number(t.ChatID), "menu_button": object{"type": "web_app", "text": "Console", "web_app": object{"url": console}}}, nil)
	}
	return nil
}

func (t Channel) UpdateTopic(ctx context.Context, thread, name, state string) error {
	var icons []struct {
		ID    string `json:"custom_emoji_id"`
		Emoji string
	}
	if err := t.call(ctx, "getForumTopicIconStickers", object{}, &icons); err != nil {
		return err
	}
	data := object{"chat_id": t.ChatID, "message_thread_id": number(thread), "name": clip(name, 128)}
	want := map[string]string{"triggered": "🔥", "investigating": "🔍", "identified": "🔧", "monitoring": "👀", "resolved": "✅"}[state]
	for _, icon := range icons {
		if icon.Emoji == want && icon.ID != "" {
			data["icon_custom_emoji_id"] = icon.ID
			break
		}
	}
	if _, ok := data["icon_custom_emoji_id"]; !ok {
		data["name"] = clip(want+" "+name, 128)
	}
	return t.call(ctx, "editForumTopic", data, nil)
}
