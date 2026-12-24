package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// What comes back is read here, by the server. The process that sent it may be anybody's by then,
// so nothing is read further than its limit, and every error is a Crash that names the place.

func crash(format string, a ...any) error { return &Crash{Text: fmt.Sprintf(format, a...)} }

// ReadNothing is for a function that returns nothing.
func ReadNothing(raw Raw) error {
	if len(raw) > 0 {
		return crash("it returned something, and nothing is expected. An arrow function without braces returns what it calculates")
	}
	return nil
}

// ReadText is for a function that returns a text.
func ReadText(raw Raw) (string, error) {
	var out string
	if err := scalar(raw, reflect.ValueOf(&out).Elem()); err != nil {
		return "", crash("what it returned %s", err)
	}
	return out, nil
}

// ReadAny is for a tool. A text stays as it is, and the rest is JSON. Nothing at all is a forgotten
// return, and whoever asked would take it for an answer.
func ReadAny(raw Raw) (string, error) {
	switch {
	case len(raw) == 0:
		return "", crash("it returned nothing. If there's nothing to say, return a text that says so")
	case !json.Valid(raw):
		return "", crash("what it returned isn't JSON")
	case kindOf(raw) == "text":
		return ReadText(raw)
	}
	return string(raw), nil
}

// ReadStoreKeys reads what a secret store has to choose from.
func ReadStoreKeys(raw Raw) ([]StoreKey, error) {
	out := []StoreKey{}
	err := entries(raw, func(n int, entry Raw) error {
		var k StoreKey
		if err := object(entry, &k); err != nil {
			return crash("entry %d %s", n, err)
		}
		out = append(out, k)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReadSent reads what became of a page.
func ReadSent(raw Raw) (Sent, error) {
	var out Sent
	if err := object(raw, &out); err != nil {
		return Sent{}, crash("what it returned %s", err)
	}
	return out, nil
}

// ReadSignals reads what a message says. An entry that's wrong doesn't spoil the others: wrong says
// what's the matter with the first few of them, and how many there are.
func ReadSignals(raw Raw) (out []Signal, wrong *Wrong, err error) {
	out = []Signal{}
	err = entries(raw, func(n int, entry Raw) error {
		var s Signal
		err := object(entry, &s)
		switch {
		case err != nil:
		case s.Key == "" && !s.Heartbeat:
			err = errors.New("has no key")
		case s.State == "" && !s.Heartbeat:
			err = errors.New("has no state")
		case len(s.Key) > KeySize:
			err = fmt.Errorf("has a key with more than %d bytes", KeySize)
		default:
			out = append(out, s)
			return nil
		}
		if wrong == nil {
			wrong = &Wrong{}
		}
		wrong.add(fmt.Sprintf("entry %d %s", n, err))
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return out, wrong, nil
}

// Wrong is what's the matter with some entries of a list. Like a Crash it's for the plugin's page.
type Wrong struct {
	Count int
	Text  string
}

const firstWrong = 5

func (w *Wrong) add(text string) {
	if w.Count++; w.Count <= firstWrong {
		w.Text = strings.TrimPrefix(w.Text+"\n"+text, "\n")
	}
}

// entries goes through a list without ever having all of it in memory a second time.
func entries(raw Raw, each func(int, Raw) error) error {
	if kindOf(raw) != "a list" {
		return crash("it has to return a list, not %s. An empty one is fine", kindOf(raw))
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if _, err := d.Token(); err != nil {
		return crash("what it returned isn't JSON")
	}
	for n := 0; d.More(); n++ {
		if n == ReturnEntries {
			return crash("it returned more than %d entries", ReturnEntries)
		}
		var entry Raw
		if d.Decode(&entry) != nil {
			return crash("what it returned isn't JSON")
		}
		if err := each(n, entry); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return crash("what it returned isn't JSON")
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return crash("what it returned isn't JSON")
	}
	return nil
}

// object reads one object into a struct, more strictly than encoding/json does: a key has to be
// spelled right, come once and have its type, and what's required has to be there.
func object(raw Raw, to any) error {
	into := reflect.ValueOf(to).Elem()
	known := keysOf(into.Type())
	if kindOf(raw) != "an object" {
		return fmt.Errorf("has to be an object, not %s", kindOf(raw))
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if _, err := d.Token(); err != nil {
		return errJSON
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return errJSON
		}
		at := slices.IndexFunc(known, func(k Key) bool { return k.Name == name })
		if at < 0 {
			return fmt.Errorf("has %s, which nothing knows. There's %s", quote(name), list(known))
		}
		if seen[name] {
			return fmt.Errorf("has %s twice", name)
		}
		seen[name] = true
		var v Raw
		if d.Decode(&v) != nil {
			return errJSON
		}
		field := into.Field(at)
		if err := scalar(v, field); err != nil {
			return fmt.Errorf("is wrong: %s %w", name, err)
		}
		if known[at].Required && field.IsZero() {
			return fmt.Errorf("is wrong: %s is empty", name)
		}
		if values := known[at].Values; len(values) > 0 && !slices.Contains(values, field.String()) {
			return fmt.Errorf("is wrong: %s is %s. It can be %s", name, quote(field.String()), strings.Join(values, ", "))
		}
	}
	if _, err := d.Token(); err != nil {
		return errJSON
	}
	for _, k := range known {
		if k.Required && !seen[k.Name] {
			return fmt.Errorf("has no %s", k.Name)
		}
	}
	return nil
}

var errJSON = errors.New("isn't JSON")

func list(keys []Key) string {
	var names []string
	for _, k := range keys {
		names = append(names, k.Name)
	}
	return strings.Join(names, ", ")
}

// quote shows a bit of somebody's text.
func quote(s string) string {
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "…"
	}
	return strconv.Quote(s)
}

// kindOf names what a JSON value is, by how it begins.
func kindOf(raw Raw) string {
	raw = bytes.TrimLeft(raw, " \t\r\n")
	if len(raw) == 0 {
		return "nothing"
	}
	switch raw[0] {
	case '{':
		return "an object"
	case '[':
		return "a list"
	case '"':
		return "text"
	case 't', 'f':
		return "true or false"
	case 'n':
		return "null"
	}
	return "a number"
}

// scalar reads one value of a type that an answer can have.
func scalar(raw Raw, into reflect.Value) error {
	var want string
	switch into.Interface().(type) {
	case string:
		want = "text"
	case bool:
		want = "true or false"
	case time.Time:
		want = "text"
	case Labels:
		want = "an object"
	default:
		panic("api: nothing reads a " + into.Type().String())
	}
	if got := kindOf(raw); got != want {
		return fmt.Errorf("has to be %s, not %s", want, got)
	}
	if want == "true or false" {
		if json.Unmarshal(raw, into.Addr().Interface()) != nil {
			return errJSON
		}
		return nil
	}
	if want == "an object" {
		labels, err := readLabels(raw)
		into.Set(reflect.ValueOf(labels))
		return err
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return errJSON
	}
	if strings.IndexByte(s, 0) >= 0 {
		return errors.New("has a null character in it")
	}
	if into.Type() != reflect.TypeFor[time.Time]() {
		into.SetString(s)
		return nil
	}
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return fmt.Errorf("is %s, and it has to be a time such as 2026-12-24T10:00:00Z", quote(s))
	}
	into.Set(reflect.ValueOf(at.UTC()))
	return nil
}

func readLabels(raw Raw) (Labels, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if _, err := d.Token(); err != nil {
		return nil, errJSON
	}
	out := Labels{}
	for d.More() {
		t, err := d.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return nil, errJSON
		}
		var v Raw
		if d.Decode(&v) != nil {
			return nil, errJSON
		}
		if _, twice := out[name]; twice {
			return nil, fmt.Errorf("have %s twice", quote(name))
		}
		var text string
		switch kind := kindOf(v); kind {
		case "text":
			if json.Unmarshal(v, &text) != nil {
				return nil, errJSON
			}
		case "true or false", "a number":
			text = string(v)
		default:
			return nil, fmt.Errorf("have %s with %s. A label is text, a number, true or false", quote(name), kind)
		}
		if strings.IndexByte(name+text, 0) >= 0 {
			return nil, fmt.Errorf("have a null character in %s", quote(name))
		}
		out[name] = text
	}
	if _, err := d.Token(); err != nil {
		return nil, errJSON
	}
	return out, nil
}
