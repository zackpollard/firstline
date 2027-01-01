package file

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

	"github.com/zackpollard/firstline/internal/domain"
)

// Problems is what's wrong with a file, each with its place. What's quoted in it is written so
// that nothing in it can hide.
type Problems []string

func (p Problems) Error() string { return strings.Join(p, "\n") }

// enough is where listing problems ends. The first few say what to do.
const enough = 20

func (p *Problems) add(place, format string, args ...any) {
	if len(*p) < enough {
		text := fmt.Sprintf(format, args...)
		if place != "" {
			text = place + ": " + text
		}
		*p = append(*p, text)
	}
}

// Quote shows a piece of a file in a message, short and on one line.
func Quote(s string) string {
	s = domain.Visible(s)
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "…"
	}
	return `"` + s + `"`
}

// node is one JSON value that remembers the order of its keys.
type node struct {
	value any // string, json.Number, bool, nil, []node or []member
}

type member struct {
	key string
	node
}

func (n node) get(key string) (node, bool) {
	members, _ := n.value.([]member)
	for _, m := range members {
		if m.key == key {
			return m.node, true
		}
	}
	return node{}, false
}

func (n node) text(key string) string {
	v, _ := n.get(key)
	s, _ := v.value.(string)
	return s
}

// tree reads JSON without the leniency of encoding/json: a key can't be there twice.
func tree(raw []byte) (node, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	n, err := value(d, "", 0)
	if err != nil {
		return n, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return n, errors.New("there's something after the end of the JSON")
	}
	return n, nil
}

func value(d *json.Decoder, place string, depth int) (node, error) {
	token, err := d.Token()
	if err != nil {
		return node{}, notJSON(d, err)
	}
	delim, nested := token.(json.Delim)
	if !nested {
		return node{token}, nil
	}
	if depth++; depth > maxDepth {
		return node{}, fmt.Errorf("%s: this is more than %d levels deep", place, maxDepth)
	}
	if delim == '[' {
		items := []node{}
		for d.More() {
			item, err := value(d, inList(place, len(items)), depth)
			if err != nil {
				return node{}, err
			}
			items = append(items, item)
		}
		_, err = d.Token()
		return node{items}, notJSON(d, err)
	}
	members, seen := []member{}, map[string]bool{}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return node{}, notJSON(d, err)
		}
		key, _ := token.(string)
		at := inside(place, key)
		if seen[key] {
			return node{}, fmt.Errorf("%s: this is there twice", at)
		}
		seen[key] = true
		v, err := value(d, at, depth)
		if err != nil {
			return node{}, err
		}
		members = append(members, member{key, v})
	}
	_, err = d.Token()
	return node{members}, notJSON(d, err)
}

func notJSON(d *json.Decoder, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return Problems{"The file stops in the middle. Maybe a download broke off, so get it again."}
	}
	return Problems{fmt.Sprintf("The file isn't valid JSON, from character %d on.", d.InputOffset()+1)}
}

func inside(place, key string) string {
	if !plainKey(key) {
		key = Quote(key)
	}
	if place == "" {
		return key
	}
	return place + "." + key
}

func inList(place string, i int) string { return place + "[" + strconv.Itoa(i) + "]" }

func plainKey(key string) bool {
	return key != "" && len(key) <= 60 && !strings.ContainsFunc(key, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-'
	})
}

var anyJSON = reflect.TypeFor[json.RawMessage]()

// fits compares a value with the type it's for: unknown keys, wrong kinds of values, nulls, and
// characters that somebody who reads the file wouldn't see.
func (p *Problems) fits(place string, n node, t reflect.Type, manyLines bool) {
	if t == anyJSON {
		p.readable(place, n)
		return
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if n.value == nil {
		p.add(place, "leave this out instead of writing null")
		return
	}
	wrong := func(want string) { p.add(place, "this has to be %s", want) }
	switch t.Kind() {
	case reflect.Struct:
		members, ok := n.value.([]member)
		if !ok {
			wrong("an object")
			return
		}
		for _, m := range members {
			field, ok := fieldOf(t, m.key)
			if !ok {
				p.add(inside(place, m.key), "Firstline doesn't know this key. It takes %s", strings.Join(keysOf(t), ", "))
				continue
			}
			p.fits(inside(place, m.key), m.node, field.Type, field.Tag.Get("lines") == "many")
		}
	case reflect.Map:
		members, ok := n.value.([]member)
		if !ok {
			wrong("an object")
			return
		}
		for _, m := range members {
			p.visible(inside(place, m.key), m.key, false)
			p.fits(inside(place, m.key), m.node, t.Elem(), false)
		}
	case reflect.Slice:
		items, ok := n.value.([]node)
		if !ok {
			wrong("a list")
			return
		}
		for i, item := range items {
			p.fits(inList(place, i), item, t.Elem(), false)
		}
	case reflect.String:
		s, ok := n.value.(string)
		if !ok {
			switch n.value.(type) {
			case json.Number, bool:
				wrong("text, so put it in quotes") // YAML takes 1.2 for a number
			default:
				wrong("text")
			}
			return
		}
		p.visible(place, s, manyLines)
	case reflect.Bool:
		if _, ok := n.value.(bool); !ok {
			wrong("true or false")
		}
	case reflect.Int, reflect.Int64:
		number, _ := n.value.(json.Number)
		if _, err := strconv.ParseInt(string(number), 10, 32); err != nil {
			wrong("a whole number")
		}
	}
}

// readable is for the JSON that a request sends, where every kind of value is right.
func (p *Problems) readable(place string, n node) {
	switch v := n.value.(type) {
	case string:
		p.visible(place, v, true)
	case []node:
		for i, item := range v {
			p.readable(inList(place, i), item)
		}
	case []member:
		for _, m := range v {
			p.visible(inside(place, m.key), m.key, false)
			p.readable(inside(place, m.key), m.node)
		}
	}
}

func (p *Problems) visible(place, s string, manyLines bool) {
	lines := []string{s}
	if manyLines {
		lines = strings.Split(strings.ReplaceAll(s, "\t", ""), "\n")
	}
	for i, line := range lines {
		if domain.Visible(line) == line {
			continue
		}
		where := ""
		if len(lines) > 1 {
			where = fmt.Sprintf(" in line %d", i+1)
		}
		// Code can be one line of a megabyte.
		at := strings.IndexFunc(line, func(r rune) bool { return domain.Visible(string(r)) != string(r) })
		before := []rune(line[:at])
		p.add(place, "there's a character%s that nobody can see, in %s", where, Quote(string(before[max(0, len(before)-20):])+line[at:]))
		return
	}
}

func fieldOf(t reflect.Type, key string) (reflect.StructField, bool) {
	for field := range t.Fields() {
		if name, _, _ := strings.Cut(field.Tag.Get("json"), ","); name == key {
			return field, true
		}
	}
	return reflect.StructField{}, false
}

func keysOf(t reflect.Type) []string {
	var keys []string
	for field := range t.Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		keys = append(keys, name)
	}
	return slices.Clip(keys)
}
