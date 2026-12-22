package sources

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strconv"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
)

// Object is JSON whose fields aren't known beforehand. Its numbers are json.Number, so a
// long ID keeps every digit.
type Object = map[string]any

// JSON reads a message that has to be JSON.
func JSON(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if !json.Valid(body) || dec.Decode(v) != nil {
		return integration.Invalid("body", "expected a valid JSON payload")
	}
	return nil
}

// Fields reads a JSON object or a form.
func Fields(body []byte) (Object, error) {
	if bytes.HasPrefix(body, []byte("{")) {
		var obj Object
		err := JSON(body, &obj)
		return obj, err
	}
	params, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, integration.Invalid("body", "expected form fields or a JSON object")
	}
	obj := Object{}
	for k := range params {
		obj[k] = params.Get(k)
	}
	return obj, nil
}

// Scalar is a text, number or boolean as text, and empty for anything else.
func Scalar(v any) string {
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

// Time reads the usual ways to write one. It's zero when there is none.
func Time(v any) (time.Time, error) {
	if v == nil || v == "" {
		return time.Time{}, nil
	}
	raw := Scalar(v)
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
	return time.Time{}, integration.Invalid("time", "expected an RFC 3339 timestamp or Unix time")
}
