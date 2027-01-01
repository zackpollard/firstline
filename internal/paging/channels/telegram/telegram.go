// Package telegram sends pages through a bot, with a button to acknowledge them.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client               integration.HTTP
	Token, ChatID        string
	Flat, Approve, Every bool
	pacer                *channels.Pacer
	now                  func() time.Time
	urgency              channels.Priority // of what it sends right now
}

// confirmed is added to a message once its button has been pressed.
const confirmed = "\nAcknowledged"

type update struct {
	ID       int64 `json:"update_id"`
	Callback struct {
		ID, Data string
		From     struct{ ID int64 }
		Message  struct {
			ID   int64 `json:"message_id"`
			Chat struct{ ID int64 }
			Text string
		}
	} `json:"callback_query"`
}

// reply is what the Bot API puts around every answer.
type reply struct {
	Description string
	OK          bool
	ErrorCode   int `json:"error_code"`
	Result      json.RawMessage
	Parameters  struct {
		Retry int `json:"retry_after"`
	}
}

func (t Channel) call(ctx context.Context, method string, data, result any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return channels.ErrInvalidReply
	}
	return t.post(ctx, method, "application/json", body, result)
}

// about is what a request counts against: a chat, its topics, or the bot itself. Reading, and
// answering a press, count against none of them. A chat that had enough new topics still takes
// messages.
func (t Channel) about(method string) string {
	switch method {
	case "getUpdates", "answerCallbackQuery":
		return ""
	case "getMe", "getForumTopicIconStickers", "setChatMenuButton":
		return "bot"
	case "createForumTopic", "editForumTopic":
		return t.ChatID + "/topics"
	}
	if strings.HasPrefix(method, "getMy") || strings.HasPrefix(method, "setMy") {
		return "bot"
	}
	return t.ChatID
}

func (t Channel) post(ctx context.Context, method, content string, body []byte, result any) error {
	send := func() error { return t.request(ctx, method, content, body, result) }
	about := t.about(method)
	if about == "" {
		return send()
	}
	return t.pacer.Do(t.Token, about, t.now, t.urgency, send)
}

func (t Channel) request(ctx context.Context, method, content string, body []byte, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, api+t.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return channels.ErrInvalidReply
	}
	req.Header.Set("Content-Type", content)
	res, err := t.Client.Do(req)
	if err != nil {
		return channels.Unreachable(err)
	}
	defer res.Body.Close()
	var answer reply
	decode := json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&answer)
	if res.StatusCode >= 400 || answer.ErrorCode >= 400 {
		return refusal(res, answer)
	}
	if decode != nil || !answer.OK || result != nil && json.Unmarshal(answer.Result, result) != nil {
		return channels.ErrInvalidReply
	}
	return nil
}

// refusal says why Telegram didn't do something, in our words and never in its own. It's nil when
// there was nothing left to do.
func refusal(res *http.Response, answer reply) error {
	if answer.ErrorCode >= 400 {
		res.StatusCode = answer.ErrorCode
	}
	switch res.StatusCode {
	case http.StatusTooManyRequests:
		if answer.Parameters.Retry > 0 {
			res.Header.Set("Retry-After", strconv.Itoa(answer.Parameters.Retry))
		}
	case http.StatusBadRequest, http.StatusForbidden:
		reason := strings.ReplaceAll(strings.ToLower(answer.Description), "_", " ")
		if strings.Contains(reason, "message is not modified") {
			return nil // it says so already
		}
		if why := explain(res.StatusCode, reason); why != nil {
			return channels.Because(channels.StatusError(res.StatusCode), why)
		}
	}
	return channels.ResponseError(res)
}

func explain(code int, reason string) error {
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(reason, word) })
	}
	switch {
	case code == http.StatusBadRequest && has("rich") && has("not allowed", "unsupported", "forbidden", "not supported", "restricted"):
		return errFormat
	case has("thread not found", "topic deleted"):
		return channels.ErrNoThread // which needs nobody, because a new card is posted
	case has("blocked"):
		return channels.ChatProblem("The bot is blocked. Unblock it and press Start.")
	case has("rights", "permission"):
		return channels.ChatProblem("Give the bot permission to send and pin messages and manage topics.")
	case has("parse", "format"):
		return channels.ChatProblem("The chat refused this format. Open the incident in the console and test the channel.")
	}
	return nil
}

func (t Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	n, err := t.Write(ctx, m.Post())
	if err != nil {
		return channels.Result{}, err
	}
	return channels.Result{Ref: n}, nil
}

func (t Channel) Updates(ctx context.Context, offset int64) ([]channels.Update, error) {
	var updates []update
	err := t.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 0, "allowed_updates": []string{"callback_query"}}, &updates)
	if err != nil {
		return nil, err
	}
	out := make([]channels.Update, 0, len(updates))
	for _, u := range updates {
		q := u.Callback
		out = append(out, channels.Update{ID: u.ID, CallbackID: q.ID, Token: q.Data, Recipient: strconv.FormatInt(q.Message.Chat.ID, 10), MessageID: text(q.Message.ID), Text: q.Message.Text})
	}
	return out, nil
}

// Answer tells whoever pressed a button what came of it.
func (t Channel) Answer(ctx context.Context, u channels.Update, text string) error {
	return t.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": u.CallbackID, "text": channels.Clip(text, 200)}, nil)
}

func (t Channel) Confirm(ctx context.Context, u channels.Update) error {
	answer := t.Answer(ctx, u, "Acknowledged")
	err := t.call(ctx, "editMessageText", map[string]any{"chat_id": t.ChatID, "message_id": number(u.MessageID), "text": u.Text + confirmed, "link_preview_options": map[string]bool{"is_disabled": true}}, nil)
	if err != nil {
		return err
	}
	return answer
}

var bot = regexp.MustCompile(`^[A-Za-z0-9_:-]+$`)
var username = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "telegram", Name: "Telegram", Description: "Work an incident and talk to the responder in chat.", Docs: "docs/telegram.md",
			Fields: []integration.Field{
				integration.Required("botToken", "Bot token", "secret"),
				integration.Required("chatId", "Numeric chat ID", "text"),
				{Name: "topics", Label: "One topic per incident", Type: "boolean", Default: "true", Help: "Requires permission to manage topics in a forum group."},
				{Name: "everyIncident", Label: "Every incident", Type: "boolean", Help: "Also shows the ones that don't need you, without a sound."},
				{Name: "approve", Label: "Approve from this chat", Type: "boolean", Help: "Anyone who can use this Telegram account on an unlocked phone or computer can approve."},
			},
			Capabilities: []integration.Capability{{Name: "ack"}, {Name: "updates"}, {Name: "chat"}},
			Display:      integration.Display{Icon: "send", Chat: &integration.ChatSetup{Address: "chatId", Unlinked: "1", Approval: "approve", Help: "Press Start in a private chat. For a group, link privately first and enter the group ID."}},
		},
		Example: `{"chatId":"-42","botToken":"private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{pacer: s.Pacer, now: s.Now, Client: s.HTTP(), Token: cfg["botToken"], ChatID: cfg["chatId"], Flat: cfg["topics"] == "false", Approve: cfg["approve"] == "true", Every: cfg["everyIncident"] == "true"}
		},
		Check: func(cfg map[string]string) error {
			chat, err := strconv.ParseInt(cfg["chatId"], 10, 64)
			if err != nil || chat == 0 || strconv.FormatInt(chat, 10) != cfg["chatId"] {
				return integration.Invalid("chatId", "use a numeric chat ID")
			}
			if !bot.MatchString(cfg["botToken"]) {
				return integration.Invalid("botToken", "use a Telegram bot token")
			}
			return nil
		},
		// JSON can need six bytes for a character, and Telegram counts characters.
		Longest: 6*32768 + 1024,
		Watch: channels.Watchdog{
			Env: []channels.WatchEnv{
				{Name: "TELEGRAM_TOKEN", Into: func(c *channels.WatchConfig) *string { return &c.Token }},
				{Name: "TELEGRAM_CHAT_ID", Into: func(c *channels.WatchConfig) *string { return &c.ChatID }},
				{Name: "TELEGRAM_USER", Into: func(c *channels.WatchConfig) *string { return &c.User }},
			},
			Check: func(ch channels.WatchConfig) string {
				if _, err := strconv.ParseInt(ch.ChatID, 10, 64); err != nil || ch.Token == "" || strings.ContainsAny(ch.Token, "/?#") {
					return "a bot token and a numeric chatId"
				}
				return ""
			},
			Acts: watchActs, Send: watchSend, Poll: watchPoll,
		},
	}
}

// Telegram forgets updates after a day and can later start over at a random ID.
func (t Channel) CursorLifetime() time.Duration { return 24 * time.Hour }

func (t Channel) Account() string { return t.Token }
func (t Channel) Matches(u channels.Update) bool {
	return t.ChatID == u.Recipient
}

const api = "https://api.telegram.org/bot"

// watchActs says who may run an action. A private chat has one person in it. A group needs a list.
func watchActs(ch channels.WatchConfig) string {
	const needs = "user with the numeric IDs of the people who may run an action, separated by commas"
	if ch.User == "" {
		if strings.HasPrefix(ch.ChatID, "-") {
			return needs + ", because its chat is a group"
		}
		return ""
	}
	for _, user := range watchUsers(ch) {
		if n, err := strconv.ParseInt(user, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != user {
			return needs
		}
	}
	return ""
}

func watchUsers(ch channels.WatchConfig) []string {
	users := strings.Split(ch.User, ",")
	for i := range users {
		users[i] = strings.TrimSpace(users[i])
	}
	return users
}

func watchPoll(ctx context.Context, ch channels.WatchMessage, d *channels.WatchState) bool {
	var reply struct{ Result []update }
	base := api + ch.Token + "/"
	if err := channels.Post(ctx, ch.HTTP(), base+"getUpdates", map[string]any{"offset": d.Offset, "allowed_updates": []string{"callback_query"}}, &reply); err != nil {
		return false
	}
	for _, u := range reply.Result {
		d.Offset = max(d.Offset, u.ID+1)
		q := u.Callback
		if q.ID == "" || strconv.FormatInt(q.Message.Chat.ID, 10) != ch.ChatID {
			continue
		}
		by, current := strconv.FormatInt(q.From.ID, 10), q.Data == ch.Button
		text, pressed := "This button is out of date. Use the newest message.", slices.IndexFunc(ch.Actions, func(a channels.WatchAction) bool { return a.Data == q.Data })
		switch {
		case current:
			text = "Acknowledged"
		case pressed < 0:
		case by != ch.ChatID && !slices.Contains(watchUsers(ch.WatchConfig), by):
			text, pressed = "You can't use this button. The watchdog's settings say who can.", -1
		default:
			text = ch.Actions[pressed].Answer
		}
		if err := channels.Post(ctx, ch.HTTP(), base+"answerCallbackQuery", map[string]string{"callback_query_id": q.ID, "text": channels.Clip(text, 200)}, nil); err != nil {
			ch.Log(integration.Unreachable)
		}
		if current {
			return true
		}
		if pressed >= 0 {
			// Telegram only forgets a press once it's asked for the next one. This one must never
			// come again, also if the watchdog can't save how far it has read.
			_ = channels.Post(ctx, ch.HTTP(), base+"getUpdates", map[string]any{"offset": d.Offset, "limit": 1, "allowed_updates": []string{"callback_query"}}, nil)
			d.Pressed = &channels.WatchPress{Data: q.Data, By: by}
			return false
		}
	}
	return false
}

func watchSend(ctx context.Context, ch channels.WatchMessage) (string, error) {
	body := map[string]any{"chat_id": ch.ChatID, "text": ch.Text}
	var rows [][]map[string]string
	if !ch.Recovered && ch.Button != "" {
		rows = append(rows, []map[string]string{{"text": "Acknowledge", "callback_data": ch.Button}})
	}
	for _, a := range ch.Actions {
		rows = append(rows, []map[string]string{{"text": a.Name, "callback_data": a.Data}})
	}
	if rows != nil {
		body["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}
	var reply struct{ OK bool }
	if err := channels.Post(ctx, ch.HTTP(), api+ch.Token+"/sendMessage", body, &reply); err != nil {
		return "", err
	}
	if !reply.OK {
		return "", errors.New("message rejected by Telegram")
	}
	return "", nil
}
