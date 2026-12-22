package telegram

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"mime/multipart"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

type object = map[string]any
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
	Text                                          string
	Photo, Document, Video, Audio, Voice, Sticker any
}

func (t Channel) Features() channels.Features {
	return channels.Features{Rich: t.FormatProblem() == "", Edit: true, Buttons: true, Threads: true, Drafts: true, Commands: true, Reactions: true, Files: true}
}
func (t Channel) Address() (string, string) {
	if strings.HasPrefix(t.ChatID, "-") {
		return t.ChatID, ""
	}
	return t.ChatID, t.ChatID
}

// number is the chat's ID for the few methods that take nothing but an integer.
func (t Channel) number() int64 {
	n, _ := strconv.ParseInt(t.ChatID, 10, 64) // which was checked when it was saved
	return n
}
func (t Channel) Preferences() (bool, bool) { return !t.Flat, t.Approve }
func (t Channel) Link(ctx context.Context, code string) (string, error) {
	var me struct{ Username string }
	if err := t.call(ctx, "getMe", object{}, &me); err != nil {
		return "", err
	}
	if me.Username == "" || !username.MatchString(me.Username) {
		return "", channels.ErrInvalidReply
	}
	return "https://t.me/" + me.Username + "?start=" + code, nil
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
		u := channels.Incoming{Update: channels.Update{ID: v.ID, CallbackID: q.ID, Token: q.Data, Recipient: strconv.FormatInt(m.Chat.ID, 10), MessageID: m.ID, Text: m.Text}, Thread: m.Thread, Attachment: m.Photo != nil || m.Document != nil || m.Audio != nil || m.Video != nil || m.Voice != nil || m.Sticker != nil}
		if m.From.ID > 0 && !m.From.Bot {
			u.Account = strconv.FormatInt(m.From.ID, 10)
		}
		if m.Reply != nil {
			u.Reply = m.Reply.ID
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
	if p.Thread != 0 {
		data["message_thread_id"] = p.Thread
	}
	switch p.Kind {
	case "topic":
		data["name"] = clip(p.Title, 128)
		return "createForumTopic", data
	case "pin", "unpin":
		data["message_id"] = p.Message
		if p.Kind == "pin" {
			data["disable_notification"] = true
		}
		return p.Kind + "ChatMessage", data
	case "reaction":
		data["message_id"] = p.Message
		data["reaction"] = []object{{"type": "emoji", "emoji": "👍"}}
		return "setMessageReaction", data
	}
	method := "sendMessage"
	if p.Kind == "draft" {
		method = "sendMessageDraft"
		data["chat_id"] = t.number()
		data["draft_id"] = p.Message
	} else if p.Message != 0 {
		method = "editMessageText"
		delete(data, "message_thread_id")
		data["message_id"] = p.Message
	} else {
		data["disable_notification"] = p.Kind != "page"
		if p.Reply != 0 {
			data["reply_parameters"] = object{"message_id": p.Reply, "allow_sending_without_reply": true}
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
			if utf8.RuneCountInString(text) > 32768 {
				text = string([]rune(text)[:32767]) + "…"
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
	if (p.Kind == "prompt" || p.Kind == "question" && len(rows) == 0) && p.Message == 0 {
		data["reply_markup"] = object{"force_reply": true, "input_field_placeholder": "Type your reply"}
	}
	return method, data
}

// priority is how much somebody waits for this.
func priority(p channels.ChatPost) channels.Priority {
	switch p.Kind {
	case "page":
		return channels.Paging
	case "notice", "prompt", "detail", "confirmation":
		return channels.Answering
	case "approval":
		if p.Message != 0 {
			return channels.Answering
		}
	}
	return channels.Refreshing
}

// wait holds a message until the chat and the bot may send another. What isn't a message
// doesn't take a turn.
func (t Channel) wait(ctx context.Context, p channels.ChatPost) error {
	switch p.Kind {
	case "reaction", "topic", "pin", "unpin":
		return nil
	}
	if t.pacer == nil {
		return nil
	}
	interval := time.Second
	if strings.HasPrefix(t.ChatID, "-") {
		interval = 3 * time.Second
	}
	return t.pacer.Wait(ctx, t.Token, t.ChatID, t.now(), 35*time.Millisecond, interval, priority(p))
}

func (t Channel) Write(ctx context.Context, p channels.ChatPost) (int64, error) {
	if p.PrivateTo != "" {
		t.ChatID = p.PrivateTo
	}
	if p.Kind == "draft" && p.Message == 0 {
		return 0, channels.ErrInvalidReply
	}
	if err := t.wait(ctx, p); err != nil {
		return 0, err
	}
	if p.File != "" {
		return t.document(ctx, p)
	}
	p.Buttons = t.linkThreads(ctx, p.Buttons)
	key := sha256.Sum256([]byte(t.Token + "\x00" + t.ChatID))
	_, plain := refused.Load(key)
	n, err := t.write(ctx, p, plain)
	if !plain && errors.Is(err, errFormat) {
		refused.Store(key, true)
		return t.write(ctx, p, true)
	}
	return n, err
}

// linkThreads points buttons at a topic, which only has an address in a private chat.
func (t Channel) linkThreads(ctx context.Context, buttons []channels.Button) []channels.Button {
	if _, private := t.Address(); private == "" || !slices.ContainsFunc(buttons, func(b channels.Button) bool { return b.Thread != 0 }) {
		return buttons
	}
	var me struct{ Username string }
	if err := t.call(ctx, "getMe", object{}, &me); err != nil || !username.MatchString(me.Username) {
		return buttons
	}
	buttons = slices.Clone(buttons)
	for i, b := range buttons {
		if b.Thread != 0 {
			buttons[i].URL = fmt.Sprintf("https://t.me/%s/%d", me.Username, b.Thread)
		}
	}
	return buttons
}

func (t Channel) write(ctx context.Context, p channels.ChatPost, plain bool) (int64, error) {
	if (p.Kind == "text" || p.Kind == "detail") && p.Message == 0 {
		text := p.Plain()
		if plain && channels.Characters(text) > 4096 || utf8.RuneCountInString(text) > 32768 {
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
		return 0, err
	}
	if method == "createForumTopic" {
		result.ID = result.Thread
	}
	if result.ID == 0 {
		return 0, channels.ErrInvalidReply
	}
	return result.ID, nil
}

func (t Channel) document(ctx context.Context, p channels.ChatPost) (int64, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	fields := map[string]string{"chat_id": t.ChatID, "disable_notification": "true"}
	if p.Thread != 0 {
		fields["message_thread_id"] = strconv.FormatInt(p.Thread, 10)
	}
	if p.Reply != 0 {
		fields["reply_parameters"] = fmt.Sprintf(`{"message_id":%d,"allow_sending_without_reply":true}`, p.Reply)
	}
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			return 0, err
		}
	}
	part, err := w.CreateFormFile("document", "output.txt")
	if err != nil {
		return 0, err
	}
	if _, err = part.Write([]byte(p.File)); err != nil {
		return 0, err
	}
	if err = w.Close(); err != nil {
		return 0, err
	}
	var sent message
	err = t.post(ctx, "sendDocument", w.FormDataContentType(), buf.Bytes(), &sent)
	if err == nil && sent.ID == 0 {
		err = channels.ErrInvalidReply
	}
	return sent.ID, err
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
	if strings.HasPrefix(console, "https://") {
		return t.call(ctx, "setChatMenuButton", object{"chat_id": t.number(), "menu_button": object{"type": "web_app", "text": "Console", "web_app": object{"url": console}}}, nil)
	}
	return nil
}

func (t Channel) UpdateTopic(ctx context.Context, thread int64, name, state string) error {
	var icons []struct {
		ID    string `json:"custom_emoji_id"`
		Emoji string
	}
	if err := t.call(ctx, "getForumTopicIconStickers", object{}, &icons); err != nil {
		return err
	}
	data := object{"chat_id": t.ChatID, "message_thread_id": thread, "name": clip(name, 128)}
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
