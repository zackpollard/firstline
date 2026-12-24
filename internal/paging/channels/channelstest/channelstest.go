// Package channelstest is the contract that every kind of channel has to keep.
package channelstest

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/textproto"
	"strings"
	"sync/atomic"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// Problems says how a channel breaks the contract, in each way to connect it. It's empty for a good
// one. A chat has more to keep, which is in ChatProblems.
func Problems(d channels.Definition) []string {
	var out integrationtest.Findings
	chat := false
	for _, example := range d.Examples() {
		one := d
		one.Example = example
		chat = problems(one, &out) || chat
	}
	if chat != d.Has("chat") {
		out.Add("it declares chat but doesn't implement it, or the other way round")
	}
	return out
}

// problems looks at one way to connect a channel, and reports whether it's a chat then.
func problems(d channels.Definition, out *integrationtest.Findings) (chat bool) {
	raw := []byte(d.Example)
	if err := d.Validate(raw); err != nil {
		out.Add("it refuses its own example: %v", err)
		return false
	}
	settings(d, out)
	secrets := d.Secrets(raw)
	for _, f := range d.Fields {
		if f.Type == "secret" && !f.Secret {
			out.Add("%s isn't marked as a secret", f.Name)
		}
	}
	if strings.Contains(d.Example, integrationtest.Secret) && !integrationtest.Holds(strings.Join(secrets, " ")) {
		out.Add("the secret in its example is in a field that isn't marked as one")
	}

	keys, public, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		out.Add("%v", err)
		return false
	}
	open := func(s *integrationtest.Server, mail *mailer, log *slog.Logger) channels.Setup {
		return channels.Setup{Runtime: s.Runtime(log), Mailer: mail, Hook: "https://firstline.invalid/hook/" + integrationtest.Secret, Private: keys, Public: public, Subscriber: "https://firstline.invalid"}
	}
	ch, err := d.Open(open(&integrationtest.Server{}, &mailer{}, nil), raw)
	if err != nil {
		out.Add("it doesn't open with its own example: %v", err)
		return false
	}
	_, chat = ch.(channels.Chat)
	_, receipt := ch.(channels.Receipt)
	_, inbox := ch.(channels.Inbox)
	_, callback := ch.(channels.Callback)
	for name, implemented := range map[string]bool{"receipt": receipt, "updates": inbox, "callback": callback, "repeat": d.Cancel != nil && d.Repeat > 0} {
		if implemented != d.Has(name) {
			out.Add("it declares %s but doesn't implement it, or the other way round", name)
		}
	}

	for name, call := range calls(d) {
		for _, status := range []int{0, 403, 429, 503} {
			server, mail := &integrationtest.Server{Status: status}, &mailer{status: status, says: integrationtest.Secret}
			if name == watchdog {
				mail.says = "busy" // whoever runs the watchdog runs its mail server too, and wants to know
			}
			var result channels.Result
			var err error
			said := integrationtest.Logged(func(log *slog.Logger) {
				setup := open(server, mail, log)
				ch, openErr := d.Open(setup, raw)
				if openErr != nil {
					err = openErr
					return
				}
				result, err = call(context.Background(), setup, ch)
			})
			if len(server.Sent()) == 0 && mail.sent.Load() == 0 {
				out.Add("%s asks nobody through its setup", name)
				break
			}
			if err == nil {
				out.Add("%s takes status %d for success", name, status)
				continue
			}
			if integrationtest.Holds(err.Error(), append(secrets, keys)...) {
				out.Add("%s has a credential or an answer in its error", name)
			}
			if integrationtest.Holds(said, append(secrets, keys)...) {
				out.Add("%s logs a credential or an answer", name)
			}
			if result.Ref != "" {
				out.Add("%s has a reference for a page that wasn't taken", name)
			}
			if name != "sending" {
				continue
			}
			if channels.Refused(err) != (status == 403) {
				out.Add("status %d counts as refused: %t", status, channels.Refused(err))
			}
			if status == 429 && len(server.Sent()) > 0 && channels.RetryAfter(err, time.Now()) != 45*time.Second {
				out.Add("it loses when to try again after a rate limit")
			}
		}
		var err error
		noticed := integrationtest.Notices(func(ctx context.Context, s *integrationtest.Server) {
			setup := open(s, &mailer{hang: true}, nil)
			var ch channels.Channel
			if ch, err = d.Open(setup, raw); err == nil {
				_, err = call(ctx, setup, ch)
			}
		})
		if !noticed {
			out.Add("%s goes on after its time is up", name)
		} else if err == nil {
			out.Add("%s takes no answer for success", name)
		}
	}

	if d.Longest > 0 {
		server := &integrationtest.Server{Status: 503}
		if ch, err := d.Open(open(server, &mailer{}, nil), raw); err == nil {
			m := page
			m.Title, m.Body = strings.Repeat("title ", 1000), strings.Repeat("a long page ", 10_000)
			_, _ = ch.Send(context.Background(), m)
		}
		for _, sent := range server.Sent() {
			if len(sent.Body) > d.Longest {
				out.Add("it sends %d bytes for a long page, and the provider takes %d", len(sent.Body), d.Longest)
			}
		}
	}
	return chat
}

var page = channels.Message{Title: "Photos is down", Body: "A person is needed.", URL: "https://firstline.invalid/app/incidents/9", AckURL: "https://firstline.invalid/ack/abc", Urgent: true}

const watchdog = "the watchdog"

type call func(context.Context, channels.Setup, channels.Channel) (channels.Result, error)

// calls are everything a channel can ask its provider.
func calls(d channels.Definition) map[string]call {
	out := map[string]call{"sending": func(ctx context.Context, _ channels.Setup, ch channels.Channel) (channels.Result, error) {
		return ch.Send(ctx, page)
	}}
	only := func(do func(context.Context, channels.Channel) error) call {
		return func(ctx context.Context, _ channels.Setup, ch channels.Channel) (channels.Result, error) {
			return channels.Result{}, do(ctx, ch)
		}
	}
	if d.Has("receipt") {
		out["polling a receipt"] = only(func(ctx context.Context, ch channels.Channel) error {
			if r, ok := ch.(channels.Receipt); ok {
				_, err := r.Poll(ctx, "1")
				return err
			}
			return nil
		})
	}
	if d.Has("updates") {
		out["reading updates"] = only(func(ctx context.Context, ch channels.Channel) error {
			if r, ok := ch.(channels.Inbox); ok {
				_, err := r.Updates(ctx, 1)
				return err
			}
			return nil
		})
	}
	if d.Cancel != nil {
		out["cancelling"] = func(ctx context.Context, s channels.Setup, _ channels.Channel) (channels.Result, error) {
			return channels.Result{}, d.Cancel(ctx, s.HTTP(), integrationtest.Secret, "1")
		}
	}
	if w := d.Watch; w.Send != nil {
		cfg := channels.WatchConfig{URL: "https://example.invalid/" + integrationtest.Secret, Token: integrationtest.Secret, User: integrationtest.Secret, ChatID: "-42", To: "owner@example.invalid", SMTPReady: true}
		out[watchdog] = func(ctx context.Context, s channels.Setup, _ channels.Channel) (channels.Result, error) {
			ref, err := w.Send(ctx, channels.WatchMessage{Setup: s, WatchConfig: cfg, Outage: "o1", Text: "Firstline doesn't answer.", Repeat: time.Minute})
			return channels.Result{Ref: ref}, err
		}
	}
	return out
}

// settings matter most for a channel with Decode. The fields take care of the others.
func settings(d channels.Definition, out *integrationtest.Findings) {
	var values map[string]any
	if json.Unmarshal([]byte(d.Example), &values) != nil {
		return // it said so when it was validated
	}
	for _, f := range d.Fields {
		saved := values[f.Name]
		if !f.Required || saved == nil && len(d.Display.Ways) > 0 { // it's for another way to connect it
			continue
		}
		delete(values, f.Name)
		raw, _ := json.Marshal(values)
		values[f.Name] = saved
		if err := d.Validate(raw); err == nil {
			out.Add("it takes settings without %s", f.Name)
		} else if integrationtest.Holds(err.Error()) {
			out.Add("it repeats the settings that it refuses")
		}
	}
}

// mailer fails the way the server does.
type mailer struct {
	status int
	says   string
	hang   bool
	sent   atomic.Int32
}

func (*mailer) Enabled() bool { return true }

func (m *mailer) Send(ctx context.Context, _ channels.Mail) error {
	m.sent.Add(1)
	switch {
	case m.hang:
		<-ctx.Done()
		return ctx.Err()
	case m.status == 403:
		return &textproto.Error{Code: 550, Msg: m.says}
	}
	return errors.New("the mail server said " + m.says)
}
