package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	maxArgsBytes = 32 << 10
	maxArgsDepth = 20
	maxNumberLen = 64
)

var errTooLong = domain.Invalid("arguments", "are longer than %d KiB", maxArgsBytes>>10)

// parseArgs reads a tool call's arguments strictly. Two parsers must never be able to
// read the same arguments differently, because one shows them to the person approving
// and another runs them: so duplicate keys, broken text and numbers out of range are
// refused, and numbers are rewritten to one spelling.
func parseArgs(raw json.RawMessage) (map[string]any, error) {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || string(trimmed) == "null" {
		return map[string]any{}, nil
	}
	if len(raw) > maxArgsBytes {
		return nil, errTooLong
	}
	if !utf8.Valid(raw) {
		return nil, domain.Invalid("arguments", "aren't valid UTF-8")
	}
	if !json.Valid(raw) {
		return nil, domain.Invalid("arguments", "aren't valid JSON")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	v, err := readValue(dec, "arguments", 0)
	if err != nil {
		return nil, err
	}
	args, ok := v.(map[string]any)
	if !ok {
		return nil, domain.Invalid("arguments", "must be a JSON object")
	}
	return args, nil
}

// readValue reads the next value. The whole text was already checked to be valid JSON.
func readValue(dec *json.Decoder, at string, depth int) (any, error) {
	if depth > maxArgsDepth {
		return nil, domain.Invalid("arguments", "are nested too deeply")
	}
	token, err := dec.Token()
	if err != nil {
		return nil, domain.Invalid("arguments", "aren't valid JSON")
	}
	switch t := token.(type) {
	case json.Number:
		return plainNumber(t, at)
	case json.Delim:
		if t == '[' {
			return readArray(dec, at, depth)
		}
		return readObject(dec, at, depth)
	default:
		return token, nil
	}
}

func readArray(dec *json.Decoder, at string, depth int) (any, error) {
	list := []any{}
	for dec.More() {
		v, err := readValue(dec, at, depth+1)
		if err != nil {
			return nil, err
		}
		list = append(list, v)
	}
	_, err := dec.Token()
	return list, err
}

func readObject(dec *json.Decoder, at string, depth int) (any, error) {
	object := map[string]any{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		if _, twice := object[key]; twice {
			return nil, domain.Invalid(at, "has %s twice", quoted(key))
		}
		v, err := readValue(dec, visible(key), depth+1)
		if err != nil {
			return nil, err
		}
		object[key] = v
	}
	_, err := dec.Token()
	return object, err
}

// plainNumber gives every number one spelling without changing its value: whole numbers
// as digits, others as the shortest decimal. One that would have to change is refused.
func plainNumber(n json.Number, at string) (json.Number, error) {
	s := n.String()
	f, err := strconv.ParseFloat(s, 64)
	digits, _, _ := strings.Cut(strings.ToLower(s), "e")
	vanished := f == 0 && strings.ContainsAny(digits, "123456789")
	if err != nil || vanished || len(s) > maxNumberLen {
		return "", domain.Invalid(at, "has a number that's out of range")
	}
	if f == 0 {
		return "0", nil // also keeps a huge exponent on zero away from the exact arithmetic below
	}
	exact, ok := new(big.Rat).SetString(s)
	if !ok {
		return "", domain.Invalid(at, "has a number that can't be read")
	}
	if exact.IsInt() && len(exact.Num().String()) <= maxNumberLen {
		return json.Number(exact.Num().String()), nil
	}
	short := strconv.FormatFloat(f, 'g', -1, 64)
	if kept, ok := new(big.Rat).SetString(short); !ok || kept.Cmp(exact) != 0 {
		return "", domain.Invalid(at, "has a number with more digits than can be kept")
	}
	return json.Number(short), nil
}

// canonical writes a value as compact JSON with sorted keys.
func canonical(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("encode arguments: %w", err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// argTexts is what policy patterns, grants and limits compare: a string as it is, and
// anything else as canonical JSON.
func argTexts(args map[string]any) (map[string]any, error) {
	texts := make(map[string]any, len(args))
	for name, v := range args {
		if s, ok := v.(string); ok {
			texts[name] = s
			continue
		}
		raw, err := canonical(v)
		if err != nil {
			return nil, err
		}
		texts[name] = string(raw)
	}
	return texts, nil
}
