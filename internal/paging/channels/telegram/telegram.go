// Package telegram sends pages through a bot, with a button to acknowledge them.
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client        integration.HTTP
	Token, ChatID string
}

// confirmed is added to a message once its button has been pressed.
const confirmed = "\nAcknowledged"

type update struct {
	ID       int64 `json:"update_id"`
	Callback struct {
		ID, Data string
		Message  struct {
			ID   int64 `json:"message_id"`
			Chat struct{ ID int64 }
			Text string
		}
	} `json:"callback_query"`
}

func (t Channel) call(ctx context.Context, method string, data, result any) error {
	var reply struct {
		OK        bool
		ErrorCode int `json:"error_code"`
		Result    json.RawMessage
	}
	if err := channels.Post(ctx, t.Client, api+t.Token+"/"+method, data, &reply); err != nil {
		return err
	}
	if !reply.OK && reply.ErrorCode >= 400 {
		return channels.StatusError(reply.ErrorCode)
	}
	if !reply.OK || result != nil && json.Unmarshal(reply.Result, result) != nil {
		return channels.ErrInvalidReply
	}
	return nil
}

func (t Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	data := map[string]any{"chat_id": t.ChatID, "text": m.Fit(4096-len(confirmed), channels.Characters, channels.Message.Text), "link_preview_options": map[string]bool{"is_disabled": true}}
	if m.AckURL != "" {
		button := map[string]string{"text": "Acknowledge", "callback_data": path.Base(m.AckURL)}
		data["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{{button}}}
	}
	var msg struct {
		ID int64 `json:"message_id"`
	}
	if err := t.call(ctx, "sendMessage", data, &msg); err != nil {
		return channels.Result{}, err
	}
	if msg.ID == 0 {
		return channels.Result{}, channels.ErrInvalidReply
	}
	return channels.Result{Ref: strconv.FormatInt(msg.ID, 10)}, nil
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
		out = append(out, channels.Update{ID: u.ID, CallbackID: q.ID, Token: q.Data, Recipient: strconv.FormatInt(q.Message.Chat.ID, 10), MessageID: q.Message.ID, Text: q.Message.Text})
	}
	return out, nil
}

// Answer tells whoever pressed a button what came of it.
func (t Channel) Answer(ctx context.Context, u channels.Update, text string) error {
	return t.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": u.CallbackID, "text": text}, nil)
}

func (t Channel) Confirm(ctx context.Context, u channels.Update) error {
	answer := t.Answer(ctx, u, "Acknowledged")

	err := t.call(ctx, "editMessageText", map[string]any{"chat_id": t.ChatID, "message_id": u.MessageID, "text": u.Text + confirmed, "link_preview_options": map[string]bool{"is_disabled": true}}, nil)
	if err != nil {
		return err
	}
	return answer
}

var bot = regexp.MustCompile(`^[A-Za-z0-9_:-]+$`)

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "telegram", Name: "Telegram", Description: "A bot message with an acknowledgement button.", Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				integration.Required("botToken", "Bot token", "secret"),
				integration.Required("chatId", "Numeric chat ID", "text"),
			},
			Capabilities: []integration.Capability{{Name: "ack"}, {Name: "updates"}},
			Display:      integration.Display{Icon: "send"},
		},
		Example: `{"chatId":"-42","botToken":"private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), Token: cfg["botToken"], ChatID: cfg["chatId"]}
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
		Longest: 6*4096 + 1024,
		Watch: channels.Watchdog{
			Env: []channels.WatchEnv{
				{Name: "TELEGRAM_TOKEN", Into: func(c *channels.WatchConfig) *string { return &c.Token }},
				{Name: "TELEGRAM_CHAT_ID", Into: func(c *channels.WatchConfig) *string { return &c.ChatID }},
			},
			Check: func(ch channels.WatchConfig) string {
				if _, err := strconv.ParseInt(ch.ChatID, 10, 64); err != nil || ch.Token == "" || strings.ContainsAny(ch.Token, "/?#") {
					return "a bot token and a numeric chatId"
				}
				return ""
			},
			Send: watchSend, Poll: watchPoll,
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
		current := q.Data == ch.Button
		text := "Acknowledged"
		if !current {
			text = "This page is out of date. If there's a newer one, acknowledge that."
		}
		if err := channels.Post(ctx, ch.HTTP(), base+"answerCallbackQuery", map[string]string{"callback_query_id": q.ID, "text": text}, nil); err != nil {
			ch.Log(integration.Unreachable)
		}
		if current {
			return true
		}
	}
	return false
}

func watchSend(ctx context.Context, ch channels.WatchMessage) (string, error) {
	body := map[string]any{"chat_id": ch.ChatID, "text": ch.Text}
	if !ch.Recovered {
		button := map[string]string{"text": "Acknowledge", "callback_data": ch.Button}
		body["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{{button}}}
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
