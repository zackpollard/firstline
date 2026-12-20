package channels

import (
	"context"
	"net/http"
	"net/url"
)

type Pushover struct {
	Client              *http.Client
	Token, User, Device string
}

const pushoverAPI = "https://api.pushover.net/1/"

type receipt struct {
	Status       int
	Receipt      string
	Acknowledged int
}

func (p Pushover) Send(ctx context.Context, m Message) (Result, error) {
	data := url.Values{"token": {p.Token}, "user": {p.User}, "title": {m.Title}, "message": {m.Body}}
	if p.Device != "" {
		data.Set("device", p.Device)
	}
	if m.URL != "" {
		data.Set("message", m.Body+"\n"+m.URL)
	}
	if m.AckURL != "" {
		data.Set("url", m.AckURL)
		data.Set("url_title", "Acknowledge")
	}
	if m.Urgent || !m.Final {
		data.Set("priority", "2")
		data.Set("retry", "60")
		data.Set("expire", "3600")
	}
	var out receipt
	if err := request(ctx, p.Client, http.MethodPost, pushoverAPI+"messages.json", form, []byte(data.Encode()), nil, &out); err != nil {
		return Result{}, err
	}
	if out.Status != 1 || (m.Urgent || !m.Final) && out.Receipt == "" {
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
	if out.Status != 1 {
		return false, errInvalidReply
	}
	return out.Acknowledged == 1, nil
}

func (p Pushover) Cancel(ctx context.Context, ref string) error {
	var out receipt
	endpoint := pushoverAPI + "receipts/" + url.PathEscape(ref) + "/cancel.json"
	if err := request(ctx, p.Client, http.MethodPost, endpoint, form, []byte("token="+url.QueryEscape(p.Token)), nil, &out); err != nil {
		return err
	}
	if out.Status != 1 {
		return errInvalidReply
	}
	return nil
}
