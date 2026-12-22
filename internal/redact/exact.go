package redact

import (
	"encoding/base64"
	"encoding/hex"
	"html"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Exact finds known values in text, however they're written there. It holds what to look for
// once escapes are undone, by first character.
type Exact map[byte][]string

func Spellings(values ...string) Exact {
	forms := Exact{}
	for _, v := range values {
		// HTTP drops the space around a header's value, so an app may only know the rest.
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		forms.add(v)
		if user, password, ok := strings.Cut(v, ":"); ok {
			for _, part := range []string{user, password} {
				if utf8.RuneCountInString(part) >= 8 {
					forms.add(part)
				}
			}
		}
	}
	return forms
}

func (e Exact) add(v string) {
	b := []byte(v)
	h := hex.EncodeToString(b)
	forms := []string{v, h, strings.ToUpper(h)}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding} {
		forms = append(forms, enc.EncodeToString(b))
		for n := 0; n < 3; n++ {
			// Only the sextets wholly inside the value are independent of its neighbours.
			s := enc.WithPadding(base64.NoPadding).EncodeToString(append(make([]byte, n), b...))
			start, end := (8*n+5)/6, 8*(n+len(b))/6
			forms = append(forms, s[start:max(start, end)], s[start:])
		}
	}
	for _, s := range forms {
		if s != "" && !slices.Contains(e[s[0]], s) {
			e[s[0]] = append(e[s[0]], s)
		}
	}
}

// kind is a kind of escape: the characters that start one, and how long one can be.
type kind struct {
	marks string
	sizes []int
}

var kinds = []kind{
	{`\`, []int{2, 6, 12}},         // JSON
	{"%", []int{3}},                // a URL
	{"+%", []int{1, 3}},            // a query, where a plus stands for a space
	{"&", []int{4, 5, 6, 7, 8, 9}}, // a web page
}

// way is how a text may be escaped: with one kind, and that inside another. A nil way takes the
// text as it is.
type way struct {
	kind
	inside *way
}

// ways lists the ways worth trying on a text. A kind whose first mark isn't there does nothing
// that another way doesn't.
func (e Exact) ways(text string) []*way {
	if len(e) == 0 {
		return nil
	}
	ways := []*way{nil}
	for _, k := range kinds {
		if strings.IndexByte(text, k.marks[0]) < 0 {
			continue
		}
		once := &way{k, nil}
		ways = append(ways, once)
		for _, k := range kinds {
			ways = append(ways, &way{k, once})
		}
	}
	return ways
}

// next reads the character that text starts with, and says how much of the text it takes up.
func (w *way) next(text string) (plain string, size int) {
	if w == nil {
		return text[:1], 1
	}
	plain, size = w.inside.next(text)
	if strings.IndexByte(w.marks, plain[0]) < 0 {
		return plain, size
	}
	var ahead [12]byte
	n, end := copy(ahead[:], plain), size
	for _, want := range w.sizes {
		for n < want {
			if end == len(text) {
				return plain, size
			}
			more, took := w.inside.next(text[end:])
			n += copy(ahead[n:], more)
			end += took
		}
		if c := unescape(ahead[:n]); c != "" {
			return c, end
		}
	}
	return plain, size
}

// unescape returns the character that an escape stands for, or "" when it isn't one.
func unescape(b []byte) string {
	var code [2]byte
	unit := func(b []byte) rune {
		if _, err := hex.Decode(code[:], b[2:]); err != nil || b[0] != '\\' || b[1] != 'u' {
			return utf8.RuneError
		}
		return rune(code[0])<<8 | rune(code[1])
	}
	if b[0] == '&' {
		if b[len(b)-1] == ';' {
			if s := html.UnescapeString(string(b)); utf8.RuneCountInString(s) == 1 {
				return s
			}
		}
		return ""
	}
	r := utf8.RuneError
	switch len(b) {
	case 1:
		if b[0] == '+' {
			return " "
		}
	case 2:
		if i := strings.IndexByte(`"\/bfnrt`, b[1]); i >= 0 {
			return "\"\\/\b\f\n\r\t"[i : i+1]
		}
	case 3:
		if _, err := hex.Decode(code[:1], b[1:]); err == nil {
			return string(code[:1])
		}
	case 6:
		r = unit(b)
	case 12:
		r = utf16.DecodeRune(unit(b[:6]), unit(b[6:]))
	}
	if r == utf8.RuneError || utf16.IsSurrogate(r) {
		return ""
	}
	return string(r)
}

// size is how much of the text a form takes up at the start of it, or 0 when it isn't there.
func (w *way) size(text, form string) (size int) {
	for form != "" {
		if size == len(text) {
			return 0
		}
		plain, took := w.next(text[size:])
		if !strings.HasPrefix(form, plain) {
			return 0
		}
		form = form[len(plain):]
		size += took
	}
	return size
}

// longest is how much of the text a known value takes up at the start of it. Reading starts afresh
// at every place, so an escape before a value can't take its first characters away.
func (e Exact) longest(text string, ways []*way) (size int) {
	if isMark(text[0]) {
		for _, w := range ways {
			plain, _ := w.next(text)
			for _, form := range e[plain[0]] {
				size = max(size, w.size(text, form))
			}
		}
		return size
	}
	for _, form := range e[text[0]] {
		// Every way reads the same up to the first mark.
		n := 1
		for n < len(form) && n < len(text) && form[n] == text[n] && !isMark(text[n]) {
			n++
		}
		if n == len(form) {
			size = max(size, n)
		} else if n < len(text) && isMark(text[n]) {
			for _, w := range ways {
				if rest := w.size(text[n:], form[n:]); rest > 0 {
					size = max(size, n+rest)
				}
			}
		}
	}
	return size
}

func isMark(c byte) bool { return c == '\\' || c == '%' || c == '+' || c == '&' }

// Mask merges all overlapping matches before replacing any of them.
func (e Exact) Mask(s string) string {
	ways := e.ways(s)
	var out strings.Builder
	last := 0
	for i := range len(s) {
		size := e.longest(s[i:], ways)
		if size == 0 {
			continue
		}
		if i >= last {
			out.WriteString(s[last:i])
			out.WriteString(mask)
		}
		last = max(last, i+size)
	}
	return out.String() + s[last:]
}

func (e Exact) Contains(s string) bool {
	ways := e.ways(s)
	for i := range len(s) {
		if e.longest(s[i:], ways) > 0 {
			return true
		}
	}
	return false
}
