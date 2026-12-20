package watchdog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/zackpollard/firstline/internal/core"
)

const pushover = "https://api.pushover.net/1/"
const telegram = "https://api.telegram.org/bot"

func (w *watch) request(ctx context.Context, method, endpoint, kind string, data []byte, token string, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return err
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return errors.New("the provider rejected the request")
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(result)
}

func (w *watch) post(ctx context.Context, target string, body, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return w.request(ctx, "POST", target, "application/json", data, "", result)
}

func (w *watch) send(ctx context.Context, ch channel, message string, recovered bool) (string, error) {
	switch ch.Kind {
	case "email":
		return "", w.mail.Send(ctx, core.Mail{To: ch.To, Subject: message, Text: message})
	case "webhook":
		return "", w.post(ctx, ch.URL, map[string]any{"outage": w.state.Outage, "message": message, "recovered": recovered}, nil)
	case "ntfy":
		return "", w.request(ctx, "POST", ch.URL, "text/plain", []byte(message), ch.Token, nil)
	case "telegram":
		body := map[string]any{"chat_id": ch.ChatID, "text": message}
		if !recovered {
			button := map[string]string{"text": "Acknowledge", "callback_data": w.state.Outage}
			body["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]string{{button}}}
		}
		var reply struct{ OK bool }
		if err := w.post(ctx, telegram+ch.Token+"/sendMessage", body, &reply); err != nil {
			return "", err
		}
		if !reply.OK {
			return "", errors.New("message rejected by Telegram")
		}
		return "", nil
	case "pushover":
		body := url.Values{"token": {ch.Token}, "user": {ch.User}, "message": {message}}
		if !recovered {
			retry := int(w.cfg.Repeat.Seconds())
			body.Set("priority", "2")
			body.Set("retry", strconv.Itoa(min(3600, max(30, retry))))
			body.Set("expire", "10800")
		}
		var reply struct {
			Receipt string
			Status  int
		}
		err := w.request(ctx, "POST", pushover+"messages.json", "application/x-www-form-urlencoded", []byte(body.Encode()), "", &reply)
		if err != nil {
			return "", err
		}
		if reply.Status != 1 || (!recovered && reply.Receipt == "") {
			return "", errors.New("message rejected by Pushover")
		}
		return reply.Receipt, nil
	}
	return "", errors.New("unknown watchdog channel")
}

func (w *watch) acknowledged(ctx context.Context, ch channel, d *delivery) bool {
	switch ch.Kind {
	case "pushover":
		if d.Receipt == "" {
			return false
		}
		target := pushover + "receipts/" + url.PathEscape(d.Receipt) + ".json?token=" + url.QueryEscape(ch.Token)
		var reply struct{ Acknowledged, Expired int }
		if err := w.request(ctx, "GET", target, "", nil, "", &reply); err != nil {
			return false
		}
		if reply.Expired == 1 || reply.Acknowledged == 1 {
			d.Receipt = ""
		}
		return reply.Acknowledged == 1
	case "telegram":
		return w.telegramAck(ctx, ch, d)
	}
	return false
}

func (w *watch) cancel(ctx context.Context, ch channel, receipt string) bool {
	target := pushover + "receipts/" + url.PathEscape(receipt) + "/cancel.json"
	body := url.Values{"token": {ch.Token}}
	return w.request(ctx, "POST", target, "application/x-www-form-urlencoded", []byte(body.Encode()), "", nil) == nil
}

func (w *watch) telegramAck(ctx context.Context, ch channel, d *delivery) bool {
	var reply struct {
		Result []struct {
			ID       int64 `json:"update_id"`
			Callback struct {
				ID, Data string
				Message  struct{ Chat struct{ ID int64 } }
			} `json:"callback_query"`
		}
	}
	base := telegram + ch.Token + "/"
	if err := w.post(ctx, base+"getUpdates", map[string]any{"offset": d.Offset, "allowed_updates": []string{"callback_query"}}, &reply); err != nil {
		return false
	}
	for _, u := range reply.Result {
		d.Offset = max(d.Offset, u.ID+1)
		q := u.Callback
		if q.ID != "" && q.Data == w.state.Outage && strconv.FormatInt(q.Message.Chat.ID, 10) == ch.ChatID {
			if err := w.post(ctx, base+"answerCallbackQuery", map[string]string{"callback_query_id": q.ID, "text": "Acknowledged"}, nil); err != nil {
				w.log.Warn("Could not dismiss the Telegram button")
			}
			return true
		}
	}
	return false
}
