package channels

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Pushover struct {
	Client              *http.Client
	Token, User, Device string
}

const pushoverAPI = "https://api.pushover.net/1/"

// PushoverRepeats is how long Pushover repeats an unacknowledged page by itself.
const PushoverRepeats = time.Hour

type receipt struct {
	Status       *int
	Receipt      string
	Acknowledged int
}

func (p Pushover) Send(ctx context.Context, m Message) (Result, error) {
	data := url.Values{"token": {p.Token}, "user": {p.User}, "title": {headline(m.Title)}, "message": {m.fit(1024, characters, Message.details)}}
	if p.Device != "" {
		data.Set("device", p.Device)
	}
	if m.AckURL != "" {
		data.Set("url", m.AckURL)
		data.Set("url_title", "Acknowledge")
	}
	if m.Urgent || !m.Final {
		data.Set("priority", "2")
		data.Set("retry", "60")
		data.Set("expire", strconv.Itoa(int(PushoverRepeats.Seconds())))
	}
	var out receipt
	if err := request(ctx, p.Client, http.MethodPost, pushoverAPI+"messages.json", form, []byte(data.Encode()), nil, &out); err != nil {
		return Result{}, err
	}
	if err := out.check(); err != nil {
		return Result{}, err
	}
	if (m.Urgent || !m.Final) && out.Receipt == "" {
		return Result{}, errInvalidReply
	}
	return Result{Ref: out.Receipt}, nil
}

func (p Pushover) Poll(ctx context.Context, ref string) (bool, error) {
	var out receipt
	endpoint := pushoverAPI + "receipts/" + url.PathEscape(ref) + ".json?token=" + url.QueryEscape(p.Token)
	if err := request(ctx, p.Client, http.MethodGet, endpoint, "", nil, nil, &out); err != nil {
		return false, err
	}
	return out.Acknowledged == 1, out.check()
}

func (p Pushover) Cancel(ctx context.Context, ref string) error {
	var out receipt
	endpoint := pushoverAPI + "receipts/" + url.PathEscape(ref) + "/cancel.json"
	if err := request(ctx, p.Client, http.MethodPost, endpoint, form, []byte("token="+url.QueryEscape(p.Token)), nil, &out); err != nil {
		return err
	}
	return out.check()
}

func (out receipt) check() error {
	if out.Status == nil {
		return errInvalidReply
	}
	if *out.Status != 1 {
		return errRefused
	}
	return nil
}
