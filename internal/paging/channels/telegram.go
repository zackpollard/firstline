package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"path"
	"strconv"
)

type Telegram struct {
	Client        *http.Client
	Token, ChatID string
}

type Update struct {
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

func (t Telegram) call(ctx context.Context, method string, data, result any) error {
	var reply struct {
		OK     bool
		Result json.RawMessage
	}
	if err := post(ctx, t.Client, "https://api.telegram.org/bot"+t.Token+"/"+method, data, &reply); err != nil {
		return err
	}
	if !reply.OK || result != nil && json.Unmarshal(reply.Result, result) != nil {
		return errInvalidReply
	}
	return nil
}

func (t Telegram) Send(ctx context.Context, m Message) (Result, error) {
	data := map[string]any{"chat_id": t.ChatID, "text": m.text(), "link_preview_options": map[string]bool{"is_disabled": true}}
	if m.AckURL != "" {
		button := map[string]string{"text": "Acknowledge", "callback_data": path.Base(m.AckURL)}
		data["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{{button}}}
	}
	var msg struct {
		ID int64 `json:"message_id"`
	}
	if err := t.call(ctx, "sendMessage", data, &msg); err != nil {
		return Result{}, err
	}
	if msg.ID == 0 {
		return Result{}, errInvalidReply
	}
	return Result{Ref: strconv.FormatInt(msg.ID, 10)}, nil
}

func (t Telegram) Updates(ctx context.Context, offset int64) ([]Update, error) {
	var updates []Update
	err := t.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 0, "allowed_updates": []string{"callback_query"}}, &updates)
	return updates, err
}

func (t Telegram) Confirm(ctx context.Context, u Update) error {
	cb := u.Callback
	answer := t.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": cb.ID, "text": "Acknowledged"}, nil)
	err := t.call(ctx, "editMessageText", map[string]any{"chat_id": t.ChatID, "message_id": cb.Message.ID, "text": cb.Message.Text + "\nAcknowledged", "link_preview_options": map[string]bool{"is_disabled": true}}, nil)
	if err != nil {
		return err
	}
	return answer
}
