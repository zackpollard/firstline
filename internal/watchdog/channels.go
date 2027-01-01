package watchdog

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

func (w *watch) ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.cfg.Ping, nil)
	if err != nil {
		return errors.New("invalid address")
	}
	resp, err := w.client.Do(req)
	if err != nil {
		if outer, ok := errors.AsType[*url.Error](err); ok {
			return outer.Err
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the provider answered with HTTP %d", resp.StatusCode)
	}
	return nil
}

func (ch channel) adapter() channels.Watchdog {
	e, _ := channels.Providers.Lookup(ch.Kind)
	return e.Provider.Watch
}

func (ch channel) config() channels.WatchConfig {
	return channels.WatchConfig{URL: ch.URL, Token: ch.Token, User: ch.User, ChatID: ch.ChatID, To: ch.To}
}

func (w *watch) message(ch channel) channels.WatchMessage {
	setup := channels.Setup{Runtime: integration.NewRuntime(w.client, w.clk, w.log)}
	if e, _ := channels.Providers.Lookup(ch.Kind); e.Has("smtp") {
		setup.Mailer = w.mail
	}
	return channels.WatchMessage{Setup: setup, WatchConfig: ch.config(), Outage: w.state.Outage, Repeat: w.cfg.Repeat}
}

func (w *watch) send(ctx context.Context, ch channel, d *delivery, message string, recovered bool) (string, error) {
	m := w.message(ch)
	m.Button, m.Text, m.Recovered = w.button(d), message, recovered
	if !recovered && w.offers(ch) {
		m.Actions = w.buttons()
	}
	return w.post(ctx, ch, m)
}

func (w *watch) post(ctx context.Context, ch channel, m channels.WatchMessage) (string, error) {
	send := ch.adapter().Send
	if send == nil {
		return "", errors.New("unknown watchdog channel")
	}
	receipt, err := send(ctx, m)
	return receipt, integration.Conceal(err, ch.Token, ch.User, ch.URL)
}

func (w *watch) acknowledged(ctx context.Context, ch channel, d *delivery) bool {
	poll := ch.adapter().Poll
	if poll == nil {
		return false
	}
	m := w.message(ch)
	m.Button = w.button(d)
	open := w.answers()
	if w.offers(ch) {
		m.Actions = append(w.buttons(), open...)
	}
	state := channels.WatchState{Receipt: d.Receipt, Offset: d.Offset, Next: d.Next}
	ack := poll(ctx, m, &state)
	d.Receipt, d.Offset, d.Next = state.Receipt, state.Offset, state.Next
	if state.Pressed != nil {
		w.pressed(ctx, ch, *state.Pressed, open)
	}
	return ack
}

func (w *watch) cancel(ctx context.Context, ch channel, receipt string) bool {
	cancel := ch.adapter().Cancel
	return cancel != nil && cancel(ctx, w.message(ch), receipt)
}

// button is what the button of a page sends back. It stands for the problems the
// page named, so an old page can't acknowledge one that came later.
func (w *watch) button(d *delivery) string {
	return w.state.Outage + "." + id.Hash(strings.Join(d.Told, "\n"))[:16]
}
