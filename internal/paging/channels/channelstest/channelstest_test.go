package channelstest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

type channel struct {
	c    integration.HTTP
	send func(context.Context, integration.HTTP, channels.Message) (channels.Result, error)
}

func (c channel) Send(ctx context.Context, m channels.Message) (channels.Result, error) {
	return c.send(ctx, c.c, m)
}

type polled struct{ channel }

func (polled) Poll(context.Context, string) (bool, error) { return false, nil }

const address = "https://example.invalid/" + integrationtest.Secret

func post(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
	return channels.Result{}, channels.Post(ctx, c, address, m.Fit(500, channels.Octets, channels.Message.Text), nil)
}

func definition() channels.Definition {
	return channels.Definition{
		Info: integration.Info{
			Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md",
			Fields: []integration.Field{integration.Required("url", "URL", "secret"), integration.Optional("name", "Name", "text")},
		},
		Example: `{"url":"` + address + `"}`,
		Build: func(s channels.Setup, _ map[string]string) channels.Channel {
			return channel{s.HTTP(), post}
		},
		Longest: 1000,
	}
}

func sending(send func(context.Context, integration.HTTP, channels.Message) (channels.Result, error)) func(*channels.Definition) {
	return func(d *channels.Definition) {
		d.Build = func(s channels.Setup, _ map[string]string) channels.Channel { return channel{s.HTTP(), send} }
	}
}

// A contract that lets a broken channel through is worth nothing, so break one in every way.
func TestProblems(t *testing.T) {
	if got := Problems(definition()); len(got) > 0 {
		t.Fatal("a good channel:", got)
	}
	for want, change := range map[string]func(*channels.Definition){
		"it refuses its own example":    func(d *channels.Definition) { d.Example = `{}` },
		"it takes settings without url": decoding(func(json.RawMessage) error { return nil }),
		"it repeats the settings": decoding(func(raw json.RawMessage) error {
			if !strings.Contains(string(raw), "url") {
				return errors.New("no url for " + integrationtest.Secret)
			}
			return nil
		}),
		"url isn't marked as a secret": func(d *channels.Definition) { d.Fields[0].Secret = false },
		"in a field that isn't marked": func(d *channels.Definition) { d.Fields[0] = integration.Required("url", "URL", "text") },
		"it declares receipt":          func(d *channels.Definition) { d.Capabilities = []integration.Capability{{Name: "receipt"}} },
		"it declares repeat":           func(d *channels.Definition) { d.Capabilities = []integration.Capability{{Name: "repeat"}} },
		"sending asks nobody through its setup": sending(func(context.Context, integration.HTTP, channels.Message) (channels.Result, error) {
			return channels.Result{}, nil
		}),
		"sending takes status 503 for success": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			if code, ok := errors.AsType[channels.StatusError](err); ok && code == 503 {
				err = nil
			}
			return channels.Result{}, err
		}),
		"sending has a credential or an answer in its error": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			if err != nil {
				err = errors.New(address)
			}
			return channels.Result{}, err
		}),
		"sending logs a credential or an answer": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			slog.Info("sending", "to", address)
			return post(ctx, c, m)
		}),
		"sending has a reference": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			return channels.Result{Ref: "1"}, err
		}),
		"status 403 counts as refused: false": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			if err != nil {
				err = errors.New("it failed")
			}
			return channels.Result{}, err
		}),
		"status 503 counts as refused: true": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			if err != nil {
				err = channels.ErrRefused
			}
			return channels.Result{}, err
		}),
		"it loses when to try again": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			if code, ok := errors.AsType[channels.StatusError](err); ok {
				err = code
			}
			return channels.Result{}, err
		}),
		"sending goes on after its time is up": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			return post(context.WithoutCancel(ctx), c, m)
		}),
		"sending takes no answer for success": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			_, err := post(ctx, c, m)
			if ctx.Err() != nil {
				err = nil
			}
			return channels.Result{}, err
		}),
		"bytes for a long page": sending(func(ctx context.Context, c integration.HTTP, m channels.Message) (channels.Result, error) {
			return channels.Result{}, channels.Post(ctx, c, address, m.Text(), nil)
		}),
		"polling a receipt asks nobody": func(d *channels.Definition) {
			d.Capabilities = []integration.Capability{{Name: "receipt"}}
			d.Build = func(s channels.Setup, _ map[string]string) channels.Channel { return polled{channel{s.HTTP(), post}} }
		},
		"cancelling takes status 403 for success": func(d *channels.Definition) {
			d.Capabilities, d.Repeat = []integration.Capability{{Name: "repeat"}}, time.Hour
			d.Cancel = func(ctx context.Context, c integration.HTTP, _, _ string) error {
				req, _ := http.NewRequestWithContext(ctx, http.MethodPost, address, nil)
				res, err := c.Do(req)
				if err != nil {
					return errors.New("unreachable")
				}
				defer res.Body.Close()
				_, _ = io.Copy(io.Discard, res.Body)
				return nil
			}
		},
		"the watchdog has a credential": func(d *channels.Definition) {
			d.Watch.Send = func(ctx context.Context, m channels.WatchMessage) (string, error) {
				if err := channels.Post(ctx, m.HTTP(), m.URL, m.Text, nil); err != nil {
					return "", errors.New(m.URL)
				}
				return "", nil
			}
		},
	} {
		t.Run(want, func(t *testing.T) {
			d := definition()
			change(&d)
			if got := strings.Join(Problems(d), "\n"); !strings.Contains(got, want) {
				t.Errorf("got %q", got)
			}
		})
	}
}

// decoding replaces the check of the fields.
func decoding(check func(json.RawMessage) error) func(*channels.Definition) {
	return func(d *channels.Definition) {
		build := d.Build
		d.Build = nil
		d.Decode = func(raw json.RawMessage) (func(channels.Setup) channels.Channel, error) {
			return func(s channels.Setup) channels.Channel { return build(s, nil) }, check(raw)
		}
	}
}
