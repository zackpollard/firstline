// Package pushover sends pages through Pushover, which repeats them until someone acknowledges.
package pushover

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type Channel struct {
	Client              integration.HTTP
	Token, User, Device string
}

const api = "https://api.pushover.net/1/"

// repeats is how long Pushover repeats an unacknowledged page by itself. A test shows that it does,
// and nothing would ever cancel that one.
const (
	repeats     = time.Hour
	testRepeats = 2 * time.Minute
)

type receipt struct {
	Status       *int
	Receipt      string
	Acknowledged int
}

func (p Channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	data := url.Values{"token": {p.Token}, "user": {p.User}, "title": {channels.Headline(m.Title)}, "message": {m.Fit(1024, channels.Characters, channels.Message.Details)}}
	if p.Device != "" {
		data.Set("device", p.Device)
	}
	if m.AckURL != "" {
		data.Set("url", m.AckURL)
		data.Set("url_title", "Acknowledge")
	}
	// An app can play the highest priority in silent mode. The next one sounds once, even in the
	// quiet hours that somebody set in Pushover.
	emergency := !m.CanWait && (m.Urgent || !m.Final)
	if emergency {
		lasts := repeats
		if m.Final {
			lasts = testRepeats
		}
		data.Set("priority", "2")
		data.Set("retry", "60")
		data.Set("expire", strconv.Itoa(int(lasts.Seconds())))
	} else if !m.Final {
		data.Set("priority", "1")
	}
	var out receipt
	if err := channels.Request(ctx, p.Client, http.MethodPost, api+"messages.json", channels.Form, []byte(data.Encode()), nil, &out); err != nil {
		return channels.Result{}, err
	}
	if err := out.check(); err != nil {
		return channels.Result{}, err
	}
	if emergency && out.Receipt == "" {
		return channels.Result{}, channels.ErrInvalidReply
	}
	return channels.Result{Ref: out.Receipt, CancelToken: p.Token}, nil
}

func (p Channel) Poll(ctx context.Context, ref string) (bool, error) {
	var out receipt
	endpoint := api + "receipts/" + url.PathEscape(ref) + ".json?token=" + url.QueryEscape(p.Token)
	if err := channels.Request(ctx, p.Client, http.MethodGet, endpoint, "", nil, nil, &out); err != nil {
		return false, err
	}
	return out.Acknowledged == 1, out.check()
}

func (p Channel) Cancel(ctx context.Context, ref string) error {
	var out receipt
	endpoint := api + "receipts/" + url.PathEscape(ref) + "/cancel.json"
	if err := channels.Request(ctx, p.Client, http.MethodPost, endpoint, channels.Form, []byte("token="+url.QueryEscape(p.Token)), nil, &out); err != nil {
		return err
	}
	return out.check()
}

func (out receipt) check() error {
	if out.Status == nil {
		return channels.ErrInvalidReply
	}
	if *out.Status != 1 {
		return channels.ErrRefused
	}
	return nil
}

func Definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "pushover", Name: "Pushover", Description: "Repeats until acknowledged.", Docs: "docs/integrations.md#channels",
			Fields: []integration.Field{
				integration.Required("token", "Application token", "secret"),
				integration.Required("user", "User key", "secret"),
				integration.Optional("device", "Device", "text"),
			},
			Capabilities: []integration.Capability{{Name: "ack"}, {Name: "receipt"}, {Name: "repeat"}},
			Display: integration.Display{Icon: "bell", Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "**On an iPhone**, turn on critical alerts for **emergency priority** in Pushover's settings, and choose how loud they are. Pages then sound in silent mode and through a Focus. They're off until you do that."},
					{Say: "**On Android**, hold **Do Not Disturb** in the quick settings until its own page opens. Press **Apps**, then **Add apps**, choose Pushover and allow all its notifications. For silent mode, let Pushover play its sounds as alarms, which is in its own settings."},
				},
				Test: integration.Step{Say: "Switch the phone to silent, lock it and send a test. It has to sound, and again a minute later."},
				Notes: []integration.Step{
					{Say: "A page repeats every minute for an hour, until somebody acknowledges it. Only one that isn't urgent and reaches you within the hours you chose sounds just once."},
				},
			}},
		},
		Example: `{"token":"private-value","user":"private-value"}`,
		Build: func(s channels.Setup, cfg map[string]string) channels.Channel {
			return Channel{Client: s.HTTP(), Token: cfg["token"], User: cfg["user"], Device: cfg["device"]}
		},
		Repeat: repeats,
		Cancel: func(ctx context.Context, c integration.HTTP, token, ref string) error {
			return (Channel{Client: c, Token: token}).Cancel(ctx, ref)
		},
		Longest: 8 << 10,
		Watch: channels.Watchdog{
			Env: []channels.WatchEnv{
				{Name: "PUSHOVER_TOKEN", Into: func(c *channels.WatchConfig) *string { return &c.Token }},
				{Name: "PUSHOVER_USER", Into: func(c *channels.WatchConfig) *string { return &c.User }},
			},
			Check: func(ch channels.WatchConfig) string {
				if ch.User == "" || ch.Token == "" {
					return "a token and a user key"
				}
				return ""
			},
			Send: watchSend, Poll: watchPoll, Cancel: watchCancel,
		},
	}
}

func watchPoll(ctx context.Context, ch channels.WatchMessage, d *channels.WatchState) bool {
	if d.Receipt == "" {
		return false
	}
	target := api + "receipts/" + url.PathEscape(d.Receipt) + ".json?token=" + url.QueryEscape(ch.Token)
	var reply struct{ Acknowledged, Expired int }
	if err := channels.Request(ctx, ch.HTTP(), "GET", target, "", nil, nil, &reply); err != nil {
		return false
	}
	if reply.Expired == 1 || reply.Acknowledged == 1 {
		d.Receipt, d.Next = "", time.Time{}
	}
	return reply.Acknowledged == 1
}

func watchCancel(ctx context.Context, ch channels.WatchMessage, receipt string) bool {
	target := api + "receipts/" + url.PathEscape(receipt) + "/cancel.json"
	body := url.Values{"token": {ch.Token}}
	err := channels.Request(ctx, ch.HTTP(), "POST", target, channels.Form, []byte(body.Encode()), nil, nil)
	// A receipt Pushover doesn't know, or won't let this token cancel, stays that way.
	status, refused := errors.AsType[channels.StatusError](err)
	return err == nil || refused && status/100 == 4 && status != http.StatusTooManyRequests
}

func watchSend(ctx context.Context, ch channels.WatchMessage) (string, error) {
	body := url.Values{"token": {ch.Token}, "user": {ch.User}, "message": {ch.Text}}
	if !ch.Recovered {
		retry := int(ch.Repeat.Seconds())
		body.Set("priority", "2")
		body.Set("retry", strconv.Itoa(min(3600, max(30, retry))))
		body.Set("expire", strconv.Itoa(int(channels.WatchExpiry.Seconds())))
	}
	var reply struct {
		Receipt string
		Status  int
	}
	err := channels.Request(ctx, ch.HTTP(), "POST", api+"messages.json", channels.Form, []byte(body.Encode()), nil, &reply)
	if err != nil {
		return "", err
	}
	if reply.Status != 1 || (!ch.Recovered && reply.Receipt == "") {
		return "", errors.New("message rejected by Pushover")
	}
	return reply.Receipt, nil
}
