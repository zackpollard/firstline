package ingest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

type webhookMapping struct {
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

func mapping(config json.RawMessage) (webhookMapping, error) {
	m := webhookMapping{Key: "key", Name: "name", State: "status", Summary: "summary", URL: "url", Time: "time", Labels: "labels",
		Firing: []string{"firing", "down", "critical", "alert", "failed", "error"}, OK: []string{"ok", "up", "resolved", "clear", "healthy"}}
	if len(config) > 0 {
		dec := json.NewDecoder(bytes.NewReader(config))
		dec.DisallowUnknownFields()
		if dec.Decode(&m) != nil {
			return m, domain.Invalid("config", "expected webhook field paths and lists of firing and ok values")
		}
	}
	if m.Key == "" || m.State == "" || len(m.Firing) == 0 || len(m.OK) == 0 {
		return m, domain.Invalid("config", "key, state, firing and ok must not be empty")
	}
	for _, list := range [][]string{m.Firing, m.OK} {
		for i, v := range list {
			list[i] = strings.ToLower(v)
			if list[i] == "" {
				return m, domain.Invalid("config", "state values must not be empty")
			}
		}
	}
	for _, v := range m.Firing {
		if slices.Contains(m.OK, v) {
			return m, domain.Invalid("config", "a state cannot mean both firing and ok")
		}
	}
	return m, nil
}

func lookup(v any, path string) any {
	for key := range strings.SplitSeq(path, ".") {
		obj, ok := v.(object)
		if !ok {
			return nil
		}
		v = obj[key]
	}
	return v
}

func webhook(body []byte, _ http.Header, config json.RawMessage) ([]domain.Signal, error) {
	m, err := mapping(config)
	if err != nil {
		return nil, err
	}
	if !json.Valid(body) {
		return nil, domain.Invalid("body", "expected a valid JSON payload")
	}
	entries := []json.RawMessage{body}
	if m.ArrayPath != "" {
		raw := json.RawMessage(body)
		for key := range strings.SplitSeq(m.ArrayPath, ".") {
			var obj map[string]json.RawMessage
			_ = json.Unmarshal(raw, &obj) // what isn't an object has nothing at the path
			raw = obj[key]
		}
		if entries = nil; json.Unmarshal(raw, &entries) != nil || entries == nil {
			return nil, domain.Invalid("arrayPath", "expected an array at the configured path")
		}
	}
	out := make([]domain.Signal, 0, len(entries))
	for _, raw := range entries {
		var v any
		if err := jsonBody(raw, &v); err != nil {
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

func (m webhookMapping) signal(v any) (domain.Signal, error) {
	field := func(path string) string { return scalar(lookup(v, path)) }
	sig := domain.Signal{ExternalKey: field(m.Key), Name: field(m.Name), Summary: field(m.Summary), URL: field(m.URL)}
	if sig.ExternalKey == "" {
		return sig, domain.Invalid("key", "found no text or number at %q", m.Key)
	}
	state := strings.ToLower(field(m.State))
	switch {
	case slices.Contains(m.Firing, state):
		sig.State = domain.CheckFiring
	case slices.Contains(m.OK, state):
		sig.State = domain.CheckOK
	default:
		return sig, domain.Invalid("status", "what's at %q is neither a configured firing value nor an ok value", m.State)
	}
	if raw := lookup(v, m.Labels); raw != nil {
		labels, ok := raw.(object)
		if !ok {
			return sig, domain.Invalid("labels", "expected an object")
		}
		sig.Labels = map[string]string{}
		for k, v := range labels {
			if scalar(v) == "" && v != "" {
				return sig, domain.Invalid("labels", "expected text, numbers or booleans")
			}
			sig.Labels[k] = scalar(v)
		}
	}
	at, err := eventTime(lookup(v, m.Time))
	sig.OccurredAt = at
	return sig, err
}
