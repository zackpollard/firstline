package watchdog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/id"
)

const pushover = "https://api.pushover.net/1/"
const telegram = "https://api.telegram.org/bot"

// pushoverExpiry is how long Pushover repeats a page, the longest it allows.
const pushoverExpiry = 3 * time.Hour

// rejected is a provider's HTTP status when it isn't a success.
type rejected int

func (r rejected) Error() string { return fmt.Sprintf("the provider answered with HTTP %d", int(r)) }

// request makes one call. Its errors leave out the address, which may hold a token.

func (w *watch) request(ctx context.Context, method, endpoint, kind string, data []byte, token string, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
	if err != nil {
		return errors.New("invalid address")
	}
	if kind != "" {
		req.Header.Set("Content-Type", kind)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		if outer, ok := errors.AsType[*url.Error](err); ok {
			err = outer.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return rejected(resp.StatusCode)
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

func (w *watch) send(ctx context.Context, ch channel, d *delivery, message string, recovered bool) (string, error) {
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
			button := map[string]string{"text": "Acknowledge", "callback_data": w.button(d)}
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
			body.Set("expire", strconv.Itoa(int(pushoverExpiry.Seconds())))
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
			d.Receipt, d.Next = "", time.Time{}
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
	err := w.request(ctx, "POST", target, "application/x-www-form-urlencoded", []byte(body.Encode()), "", nil)
	// A receipt Pushover doesn't know, or won't let this token cancel, stays that way.
	status, refused := errors.AsType[rejected](err)
	return err == nil || refused && status/100 == 4 && status != http.StatusTooManyRequests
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
		if q.ID == "" || strconv.FormatInt(q.Message.Chat.ID, 10) != ch.ChatID {
			continue
		}
		current := q.Data == w.button(d)
		text := "Acknowledged"
		if !current {
			text = "This page is out of date. If there's a newer one, acknowledge that."
		}
		if err := w.post(ctx, base+"answerCallbackQuery", map[string]string{"callback_query_id": q.ID, "text": text}, nil); err != nil {
			w.log.Warn("Could not dismiss the Telegram button", "error", err)
		}
		if current {
			return true
		}
	}
	return false
}

// button is what a Telegram page's button sends back. It stands for the problems the
// page named, so an old page can't acknowledge one that came later.
func (w *watch) button(d *delivery) string {
	return w.state.Outage + "." + id.Hash(strings.Join(d.Told, "\n"))[:16]
}
