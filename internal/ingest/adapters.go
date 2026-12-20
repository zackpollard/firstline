package ingest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

type adapter func([]byte, http.Header, json.RawMessage) ([]domain.Signal, error)

var adapters = map[domain.SourceKind]adapter{
	domain.SourceKuma: kuma, domain.SourceHealthchecks: healthchecks, domain.SourceAlertmanager: alertmanager,
	domain.SourceGrafana: grafana, domain.SourceNetdata: netdata, domain.SourceWebhook: webhook,
}

func decode(body []byte, h http.Header, src domain.Source) ([]domain.Signal, error) {
	parse := adapters[src.Kind]
	if parse == nil {
		return nil, domain.Invalid("kind", "is not a supported alert source")
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return nil, domain.Invalid("body", "must be UTF-8 text without null bytes")
	}
	signals, err := parse(bytes.TrimSpace(body), h, src.Config)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	lastState := map[string]domain.CheckState{}
	out := signals[:0]
	for _, sig := range signals {
		if sig.Heartbeat {
			out = append(out, sig)
			continue
		}
		if strings.TrimSpace(sig.ExternalKey) == "" || len(sig.ExternalKey) > 1024 {
			return nil, domain.Invalid("key", "must contain between 1 and 1024 bytes")
		}
		for _, field := range []string{sig.ExternalKey, sig.Name, sig.Summary, sig.URL} {
			if !utf8.ValidString(field) || strings.IndexByte(field, 0) >= 0 {
				return nil, domain.Invalid("body", "expected UTF-8 fields without null characters")
			}
		}
		if sig.Name == "" {
			sig.Name = sig.ExternalKey
		}
		sig.OccurredAt = sig.OccurredAt.UTC().Truncate(time.Millisecond)
		if sig.OccurredAt.IsZero() {
			// Without a timestamp, down/up/down is three separate transitions.
			if lastState[sig.ExternalKey] == sig.State {
				continue
			}
		} else {
			sig.IdempotencyKey = eventKey(sig)
			if seen[sig.IdempotencyKey] {
				continue
			}
			seen[sig.IdempotencyKey] = true
		}
		lastState[sig.ExternalKey] = sig.State
		out = append(out, sig)
	}
	return out, nil
}

type object = map[string]any

func jsonBody(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if !json.Valid(body) || dec.Decode(v) != nil {
		return domain.Invalid("body", "expected a valid JSON payload")
	}
	return nil
}

func fields(body []byte) (object, error) {
	if bytes.HasPrefix(body, []byte("{")) {
		var obj object
		err := jsonBody(body, &obj)
		return obj, err
	}
	params, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, domain.Invalid("body", "expected form fields or a JSON object")
	}
	obj := object{}
	for k := range params {
		obj[k] = params.Get(k)
	}
	return obj, nil
}

func scalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		return strconv.FormatBool(x)
	}
	return ""
}

func eventTime(v any) (time.Time, error) {
	if v == nil || v == "" {
		return time.Time{}, nil
	}
	raw := scalar(v)
	if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if n >= 1e12 && n < 253402300800000 {
			return time.UnixMilli(n).UTC(), nil
		}
		if n >= 0 && n < 253402300800 {
			return time.Unix(n, 0).UTC(), nil
		}
	}
	for _, layout := range []string{time.RFC3339Nano, time.DateTime, "2006-01-02 15:04:05Z07:00"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Truncate(time.Millisecond), nil
		}
	}
	return time.Time{}, domain.Invalid("time", "expected an RFC 3339 timestamp or Unix time")
}
