package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/redact"
)

const maxBody = 1 << 20

// bare is a context with the deadline of another and none of its values, one of which is the
// open transaction.
type bare struct{ context.Context }

func (bare) Value(any) any { return nil }

// parse gives an adapter the message, the headers it asked for and its settings, and makes
// what it says about a bad message fit for the log and the sender.
func parse(ctx context.Context, d sources.Definition, body []byte, h http.Header, config json.RawMessage) ([]domain.Signal, error) {
	r := sources.Request{Body: bytes.Clone(bytes.TrimSpace(body)), Header: http.Header{}, Config: config}
	for _, name := range d.Headers {
		for _, v := range h.Values(name) {
			r.Header.Add(name, v)
		}
	}
	signals, err := d.Parse(bare{ctx}, r)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err == nil {
		return signals, nil
	}
	if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
		return nil, domain.Invalid(invalid.Field, "%s", redact.Secrets(invalid.Message))
	}
	return nil, domain.Invalid("body", "this kind of source couldn't read the message")
}

func unknownKind(src domain.Source) error {
	return &domain.UnknownKindError{Field: "kind", What: "alert source", Kind: string(src.Kind)}
}

func decodeRequest(ctx context.Context, body []byte, h http.Header, src domain.Source) ([]domain.Signal, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, domain.Invalid("body", "exceeds 1 MiB")
	}
	e, ok := sources.Providers.Lookup(string(src.Kind))
	if !ok {
		return nil, unknownKind(src)
	}
	if !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return nil, domain.Invalid("body", "must be UTF-8 text without null bytes")
	}
	signals, err := parse(ctx, e.Provider, body, h, src.Config)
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
