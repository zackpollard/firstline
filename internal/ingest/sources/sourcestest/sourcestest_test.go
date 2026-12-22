package sourcestest

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

type message struct{ ID, State string }

func read(r sources.Request) (message, error) {
	var m message
	if json.Unmarshal(r.Body, &m) != nil || m.ID == "" || m.State != "down" && m.State != "up" {
		return m, integration.Invalid("body", "expected an id, and down or up as the state")
	}
	return m, nil
}

func parse(_ context.Context, r sources.Request) ([]sources.Signal, error) {
	m, err := read(r)
	if err != nil {
		return nil, err
	}
	state := sources.OK
	if m.State == "down" {
		state = sources.Firing
	}
	return []sources.Signal{{ExternalKey: m.ID, Name: m.ID, State: state}}, nil
}

func definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "good", Name: "Good", Description: "A test.", Docs: "docs/integrations.md",
			Display: integration.Display{Guide: &integration.Guide{Steps: []integration.Step{{Say: "Send it."}}, Test: integration.Step{Say: "Try it."}}},
		},
		Parse: parse, Example: []byte(`{"id":"bell","state":"down"}`),
		Validate: func(raw json.RawMessage) error {
			if string(raw) != "{}" {
				return integration.Invalid("config", "this source has no settings")
			}
			return nil
		},
	}
}

// parsing changes what a good source returns.
func parsing(change func(sources.Request, []sources.Signal, error) ([]sources.Signal, error)) func(*sources.Definition) {
	return func(d *sources.Definition) {
		d.Parse = func(ctx context.Context, r sources.Request) ([]sources.Signal, error) {
			signals, err := parse(ctx, r)
			return change(r, signals, err)
		}
	}
}

func TestProblems(t *testing.T) {
	if got := Problems(definition()); len(got) > 0 {
		t.Fatal("a good source:", got)
	}
	calls := 0
	for want, change := range map[string]func(*sources.Definition){
		"it has no guide":           func(d *sources.Definition) { d.Display.Guide = nil },
		"it refuses empty settings": func(d *sources.Definition) { d.Validate = func(json.RawMessage) error { return errors.New("no") } },
		"it takes a setting that nobody knows": func(d *sources.Definition) {
			d.Validate = func(json.RawMessage) error { return nil }
		},
		"it repeats the settings": func(d *sources.Definition) {
			d.Validate = func(raw json.RawMessage) error {
				if string(raw) != "{}" {
					return errors.New(string(raw))
				}
				return nil
			}
		},
		"it can't read its own example": func(d *sources.Definition) { d.Example = []byte("ring") },
		"its example says nothing": parsing(func(_ sources.Request, _ []sources.Signal, err error) ([]sources.Signal, error) {
			return nil, err
		}),
		"without a key": parsing(func(_ sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			for i := range s {
				s[i].ExternalKey = " "
			}
			return s, err
		}),
		`in the state "broken"`: parsing(func(_ sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			for i := range s {
				s[i].State = "broken"
			}
			return s, err
		}),
		"another key each time": parsing(func(_ sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			for i := range s {
				calls++
				s[i].ExternalKey = strconv.Itoa(calls)
			}
			return s, err
		}),
		"it reads the same message in two ways": parsing(func(_ sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			if calls++; calls%2 == 0 {
				return append(s, s...), err
			}
			return s, err
		}),
		"it repeats what's in a message": parsing(func(r sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			if err != nil {
				err = errors.New("bad message: " + string(r.Body))
			}
			return s, err
		}),
		"it logs what's in a message": parsing(func(r sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			slog.Info("got a message", "body", string(r.Body))
			return s, err
		}),
		"it panics": parsing(func(r sources.Request, s []sources.Signal, err error) ([]sources.Signal, error) {
			return s[:1], err
		}),
		"it takes anything for an alert": func(d *sources.Definition) {
			d.Parse = func(context.Context, sources.Request) ([]sources.Signal, error) {
				return []sources.Signal{{ExternalKey: "a", State: sources.Firing}}, nil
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
