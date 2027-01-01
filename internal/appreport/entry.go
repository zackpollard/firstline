package appreport

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/redact"
)

// entry is one item of the list: an object, or a plain string that stands in every field the
// text names and in no other field. NameOf gives either its name in the list.
type entry struct {
	name   string
	fields map[string]any
	str    string
	plain  bool
}

func entryOf(raw item) (entry, error) {
	switch v := raw.value.(type) {
	case map[string]any:
		return entry{name: raw.name, fields: v}, nil
	case string:
		return entry{name: raw.name, str: v, plain: true}, nil
	}
	return entry{}, errors.New("an entry in the list isn't an object or a string")
}

// values returns the text a path leads to in the entry. A plain string entry has its string in
// every field the text names, and nothing in any other field.
func (e entry) values(path []string, forText bool) []string {
	if e.name != "" && len(path) == 1 && path[0] == NameOf {
		// A field that's really called that wins, because the app wrote it.
		if _, own := e.fields[NameOf]; !own {
			return []string{e.name}
		}
	}
	if e.plain {
		if forText && e.str != "" {
			return []string{e.str}
		}
		return nil
	}
	var out []string
	collect(e.fields, path, &out)
	return out
}

// collect adds what a path leads to. The path goes through objects by name and into every
// element of an array it meets, so one field can give several values.
func collect(value any, path []string, out *[]string) {
	if list, ok := value.([]any); ok {
		for _, item := range list {
			collect(item, path, out)
		}
		return
	}
	if len(path) == 0 {
		if text, ok := textOf(value); ok {
			*out = append(*out, text)
		}
		return
	}
	if obj, ok := value.(map[string]any); ok {
		if next, ok := obj[path[0]]; ok {
			collect(next, path[1:], out)
		}
	}
	// A missing field, null, or a scalar met before the path ends gives nothing.
}

// textOf is the text of a value when it has one. A number keeps the digits it was written with,
// because rounding them would change what the app said.
func textOf(value any) (string, bool) {
	switch v := value.(type) {
	case string:
		return v, v != "" // an empty string gives nothing
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false // null, an object, an array
}

// counts says whether the entry is one of the problems: every field Only names must have at
// least one of its values, and no field Except names may have one of its own.
func (e entry) counts(only, except map[string][]string) bool {
	for path, want := range only {
		if !e.matches(path, want) {
			return false
		}
	}
	for path, want := range except {
		if e.matches(path, want) {
			return false
		}
	}
	return true
}

// matches says whether a field has one of the values, compared exactly as the text the answer
// wrote. Any is every value.
func (e entry) matches(path string, want []string) bool {
	if slices.Contains(want, Any) && e.has(path) {
		return true
	}
	return slices.ContainsFunc(e.values(strings.Split(path, "."), false), func(v string) bool { return slices.Contains(want, v) })
}

// has says whether a path leads to anything but null and what's empty.
func (e entry) has(path string) bool {
	if e.plain || path == NameOf {
		return len(e.values([]string{path}, false)) > 0
	}
	return holds(e.fields, strings.Split(path, "."))
}

func holds(value any, path []string) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return len(path) == 0 && v != ""
	case []any:
		return slices.ContainsFunc(v, func(item any) bool { return holds(item, path) })
	case map[string]any:
		if len(path) == 0 {
			return len(v) > 0
		}
		return holds(v[path[0]], path[1:])
	}
	return len(path) == 0
}

// text joins what the Text fields say: the values of one field with "; " between them, the
// fields with ": " between them. Each value is masked first, when a mask is given.
func (e entry) text(fields []string, mask func(string) string) string {
	var parts []string
	for _, path := range fields {
		// A blank value gives nothing for Text, so that it leaves no separator behind. ID,
		// Only, Except and Link keep their values as they are.
		values := slices.DeleteFunc(e.values(strings.Split(path, "."), true), blank)
		if mask != nil {
			for i, v := range values {
				values[i] = mask(v)
			}
		}
		if len(values) > 0 {
			parts = append(parts, strings.Join(values, "; "))
		}
	}
	return collapse(strings.Join(parts, ": "))
}

// blank says whether a value is nothing but white space and control characters. The empty
// string is left to textOf, which already gives nothing for it.
func blank(v string) bool { return v != "" && collapse(v) == "" }

// collapse turns every run of white space and control characters into one space and trims the
// ends, so that what a person reads is one line.
func collapse(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		inSpace = false
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// cut shortens a text to MaxText characters with an ellipsis as the last, so that a long
// problem still fits a list.
func cut(s string) string {
	if utf8.RuneCountInString(s) <= MaxText {
		return s
	}
	return string([]rune(s)[:MaxText-1]) + "…"
}

// key identifies the problem in the next answer too: a SHA-256 over the values of the ID
// fields, or over the text before it is cut when ID is empty or finds nothing. Every value
// is written with its length and every field behind a mark of its own, so that different
// field boundaries never give the same key. The values are masked first, when a mask is
// given, so that a secret isn't in the hash either.
func (e entry) key(id []string, text string, mask func(string) string) string {
	var fields [][]string
	found := 0
	for _, path := range id {
		values := e.values(strings.Split(path, "."), false)
		if mask != nil {
			for i, v := range values {
				values[i] = mask(v)
			}
		}
		fields = append(fields, values)
		found += len(values)
	}
	var b []byte
	if found == 0 {
		// The text itself is the identity, before it is cut.
		b = []byte(text)
	} else {
		for _, values := range fields {
			b = append(b, 0) // the field's boundary, even when the field has no values
			for _, v := range values {
				b = binary.BigEndian.AppendUint64(b, uint64(len(v)))
				b = append(b, v...)
			}
		}
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:16]
}

// link keeps the address a field gives when ValidLink allows it. Anything else means no
// link, not an error. The value is masked first, when a mask is given.
func (e entry) link(path string, mask func(string) string) string {
	if path == "" {
		return ""
	}
	values := e.values(strings.Split(path, "."), false)
	if len(values) == 0 {
		return ""
	}
	raw := values[0]
	if mask != nil {
		raw = mask(raw)
	}
	if !ValidLink(raw) {
		return ""
	}
	return raw
}

// MaxLink is the longest a link may be, in characters: long enough for any address a
// person would open, short enough that storing and showing one stays cheap.
const MaxLink = 2000

// ValidLink says whether an address may be kept as a problem's link: an absolute http or
// https address with a host and no login in it — a login would be shown to everyone who
// reads the report — at most MaxLink characters, and one that redact.StoredText leaves as
// it is, so that what is stored is what the app sent. The rule lives here, where the
// report is read, so that it is the same from the server and from a runner.
func ValidLink(raw string) bool {
	if utf8.RuneCountInString(raw) > MaxLink {
		return false
	}
	if redact.StoredText(raw) != raw {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && u.Hostname() != "" && (u.Scheme == "http" || u.Scheme == "https")
}
