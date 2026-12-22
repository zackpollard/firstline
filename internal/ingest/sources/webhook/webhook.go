// Package webhook receives JSON from anything else, and lets people say how to read it.
package webhook

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

type mapping struct {
	Key       string   `json:"key"`
	Name      string   `json:"name"`
	State     string   `json:"state"`
	Summary   string   `json:"summary"`
	URL       string   `json:"url"`
	Time      string   `json:"time"`
	Labels    string   `json:"labels"`
	ArrayPath string   `json:"arrayPath"`
	Firing    []string `json:"firing"`
	OK        []string `json:"ok"`
}

func read(config json.RawMessage) (mapping, error) {
	m := usual()
	if len(config) > 0 {
		dec := json.NewDecoder(bytes.NewReader(config))
		dec.DisallowUnknownFields()
		if dec.Decode(&m) != nil {
			return m, integration.Invalid("config", "expected webhook field paths and lists of firing and ok values")
		}
	}
	if m.Key == "" || m.State == "" || len(m.Firing) == 0 || len(m.OK) == 0 {
		return m, integration.Invalid("config", "key, state, firing and ok must not be empty")
	}
	for _, list := range [][]string{m.Firing, m.OK} {
		for i, v := range list {
			list[i] = strings.ToLower(v)
			if list[i] == "" {
				return m, integration.Invalid("config", "state values must not be empty")
			}
		}
	}
	for _, v := range m.Firing {
		if slices.Contains(m.OK, v) {
			return m, integration.Invalid("config", "a state cannot mean both firing and ok")
		}
	}
	return m, nil
}

func lookup(v any, path string) any {
	for key := range strings.SplitSeq(path, ".") {
		obj, ok := v.(sources.Object)
		if !ok {
			return nil
		}
		v = obj[key]
	}
	return v
}

func parse(_ context.Context, r sources.Request) ([]sources.Signal, error) {
	m, err := read(r.Config)
	if err != nil {
		return nil, err
	}
	if !json.Valid(r.Body) {
		return nil, integration.Invalid("body", "expected a valid JSON payload")
	}
	entries := []json.RawMessage{r.Body}
	if m.ArrayPath != "" {
		raw := json.RawMessage(r.Body)
		for key := range strings.SplitSeq(m.ArrayPath, ".") {
			var obj map[string]json.RawMessage
			_ = json.Unmarshal(raw, &obj) // what isn't an object has nothing at the path
			raw = obj[key]
		}
		if entries = nil; json.Unmarshal(raw, &entries) != nil || entries == nil {
			return nil, integration.Invalid("arrayPath", "expected an array at the configured path")
		}
	}
	out := make([]sources.Signal, 0, len(entries))
	for _, raw := range entries {
		var v any
		if err := sources.JSON(raw, &v); err != nil {
			return nil, err
		}
		sig, err := m.signal(v)
		if err != nil {
			return nil, err
		}
		if len(entries) > 1 {
			sig.Payload = string(raw)
		}
		out = append(out, sig)
	}
	return out, nil
}

func (m mapping) signal(v any) (sources.Signal, error) {
	field := func(path string) string { return sources.Scalar(lookup(v, path)) }
	sig := sources.Signal{ExternalKey: field(m.Key), Name: field(m.Name), Summary: field(m.Summary), URL: field(m.URL)}
	if sig.ExternalKey == "" {
		return sig, integration.Invalid("key", "found no text or number at %q", m.Key)
	}
	state := strings.ToLower(field(m.State))
	switch {
	case slices.Contains(m.Firing, state):
		sig.State = sources.Firing
	case slices.Contains(m.OK, state):
		sig.State = sources.OK
	default:
		return sig, integration.Invalid("status", "what's at %q is neither a configured firing value nor an ok value", m.State)
	}
	if raw := lookup(v, m.Labels); raw != nil {
		labels, ok := raw.(sources.Object)
		if !ok {
			return sig, integration.Invalid("labels", "expected an object")
		}
		sig.Labels = map[string]string{}
		for k, v := range labels {
			if sources.Scalar(v) == "" && v != "" {
				return sig, integration.Invalid("labels", "expected text, numbers or booleans")
			}
			sig.Labels[k] = sources.Scalar(v)
		}
	}
	at, err := sources.Time(lookup(v, m.Time))
	sig.OccurredAt = at
	return sig, err
}

//go:embed testdata/webhook.json
var example []byte

func path(name, label, help, usual string) integration.Field {
	return integration.Field{Name: name, Label: label, Help: help, Type: "text", Default: usual}
}

var fields = []integration.Field{
	path("key", "Which check", "Stays the same for the same thing.", "key"),
	path("state", "Its state", "Holds one of the words below.", "status"),
	path("name", "Name", "What to call it.", "name"),
	path("summary", "What happened", "One line of text.", "summary"),
	path("url", "Link", "Where to read more.", "url"),
	path("time", "Time", "When it happened.", "time"),
	path("labels", "Labels", "Names and values for rules.", "labels"),
	path("arrayPath", "List", "Only if one message holds several.", ""),
	{Name: "firing", Label: "Words that mean trouble", Help: "Upper or lower case doesn't matter. Press Enter after each.", Type: "strings", Default: "firing,down,critical,alert,failed,error"},
	{Name: "ok", Label: "Words that mean it's fine", Type: "strings", Default: "ok,up,resolved,clear,healthy"},
}

// usual is the mapping that the fields describe.
func usual() mapping {
	values := map[string]any{}
	for _, f := range fields {
		values[f.Name] = f.Default
		if f.Type == "strings" {
			values[f.Name] = strings.Split(f.Default, ",")
		}
	}
	var m mapping
	raw, _ := json.Marshal(values) // strings always encode
	_ = json.Unmarshal(raw, &m)
	return m
}

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "webhook", Name: "Something else", Description: "Anything that can send JSON to an address, such as Home Assistant or a script.", Docs: "internal/ingest/README.md#anything-else", Order: 2,
			Fields:       fields,
			Capabilities: []integration.Capability{{Name: "mapping"}},
			Display: integration.Display{Label: "Webhook", Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "Have your tool send a POST request to this address whenever something changes.", Code: &integration.Code{Label: "Address", Text: "{{address}}"}},
					{
						Say:  "The message is JSON like this one. `{{config.state}}` says whether it's broken ({{config.firing}}) or fine ({{config.ok}}).",
						Code: &integration.Code{Label: "An example to run", Text: "curl {{address|shell}} \\\n  -H 'Content-Type: application/json' \\\n  -d {{example|shell}}"},
					},
				},
				Test:  integration.Step{Say: "Run the example. A check called “Garage freezer” turns up and fires. Send it again with a word for fine, or forget the check, when you have seen it."},
				Notes: []integration.Step{{Say: "`{{config.key}}` has to stay the same for the same thing, because that's how Firstline knows it again. It's the only required field besides `{{config.state}}`."}},
			}},
		},
		Parse:    parse,
		Validate: func(raw json.RawMessage) error { _, err := read(raw); return err },
		Example:  example,
	}
}
