// Package sourcestest is the contract that every kind of alert source has to keep.
package sourcestest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
)

// Problems says how a source breaks the contract. It's empty for a good one.
func Problems(d sources.Definition) []string {
	var out integrationtest.Findings
	if d.Display.Guide == nil {
		out.Add("it has no guide, so nobody knows how to set it up")
	}
	config := json.RawMessage("{}")
	if d.Validate != nil {
		if err := d.Validate(config); err != nil {
			out.Add("it refuses empty settings: %v", err)
		}
		if err := d.Validate(json.RawMessage(fmt.Sprintf("{%q:%q}", integrationtest.Secret, integrationtest.Secret))); err == nil {
			out.Add("it takes a setting that nobody knows")
		} else if integrationtest.Holds(err.Error()) {
			out.Add("it repeats the settings that it refuses")
		}
	}
	parse := func(body []byte) (signals []sources.Signal, err error) {
		said := integrationtest.Logged(func(*slog.Logger) {
			defer func() {
				if r := recover(); r != nil {
					err = fmt.Errorf("panic")
					out.Add("it panics about a bad message: %v", r)
				}
			}()
			signals, err = d.Parse(context.Background(), sources.Request{Body: bytes.Clone(body), Header: http.Header{}, Config: config})
		})
		if integrationtest.Holds(said) {
			out.Add("it logs what's in a message")
		}
		return signals, err
	}
	example := bytes.TrimSpace(d.Example)
	first, err := parse(example)
	if err != nil {
		out.Add("it can't read its own example: %v", err)
		return out
	}
	if len(first) == 0 {
		out.Add("its example says nothing")
	}
	usable(first, &out)
	again, err := parse(example)
	if err != nil || len(again) != len(first) {
		out.Add("it reads the same message in two ways")
	} else {
		for i := range first {
			if first[i].ExternalKey != again[i].ExternalKey {
				out.Add("the same thing gets another key each time")
			}
		}
	}

	bad := [][]byte{
		nil, []byte("null"), []byte("[]"), []byte("{}"), []byte("{"), []byte("%"), []byte(integrationtest.Secret), []byte("1"),
		[]byte(fmt.Sprintf("{%q:[{%q:%q}]}", "alerts", integrationtest.Secret, integrationtest.Secret)),
		[]byte("status=" + integrationtest.Secret + "&state=" + integrationtest.Secret),
	}
	for _, part := range []int{4, 2} {
		bad = append(bad, example[:len(example)/part])
	}
	// The same message with something else in every value.
	var value any
	if json.Unmarshal(example, &value) == nil {
		for _, with := range []any{integrationtest.Secret, nil, []any{}, map[string]any{}, 7} {
			raw, _ := json.Marshal(replace(value, with))
			bad = append(bad, raw)
		}
	}
	taken := 0
	for _, body := range bad {
		signals, err := parse(body)
		if err == nil {
			usable(signals, &out)
			if len(signals) > 0 {
				taken++
			}
			continue
		}
		if integrationtest.Holds(err.Error()) {
			out.Add("it repeats what's in a message that it refuses")
		}
	}
	if taken == len(bad) {
		out.Add("it takes anything for an alert")
	}
	return out
}

func usable(signals []sources.Signal, out *integrationtest.Findings) {
	for _, s := range signals {
		if s.Heartbeat {
			continue
		}
		if strings.TrimSpace(s.ExternalKey) == "" {
			out.Add("it returns a signal without a key")
		}
		if !slices.Contains([]any{sources.Firing, sources.OK, sources.Unknown}, any(s.State)) {
			out.Add("it returns a signal in the state %q", s.State)
		}
	}
}

func replace(v, with any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, inner := range v {
			out[k] = replace(inner, with)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, inner := range v {
			out[i] = replace(inner, with)
		}
		return out
	}
	return with
}
