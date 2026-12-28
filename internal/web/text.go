package web

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// unseen reports whether a reader can't see a character. It could hide an order to a model.
func unseen(r rune) bool {
	return !unicode.IsPrint(r) || unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector)
}

// Clean removes invisible characters but keeps line breaks, tabs and the width of a space.
func Clean(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case unicode.IsSpace(r):
			return ' '
		case unseen(r):
			return -1
		}
		return r
	}, s)
}

func oneLine(s string) string { return strings.Join(strings.Fields(Clean(s)), " ") }

func short(s string, most int) string {
	if utf8.RuneCountInString(s) <= most {
		return s
	}
	return string([]rune(s)[:most]) + "…"
}

type block struct{ from, to int }

type heading struct {
	at, level int
	text      string
}

var (
	codeFence = regexp.MustCompile("^[ \t]*(```+|~~~+)([^`]*)$")
	headLine  = regexp.MustCompile(`^(?:[ >]|- |[0-9]+\. )*(#{1,6}) +(.*)`)
)

// outline finds the headings and the blocks of code in a text with the marks of Markdown.
func outline(text string) (heads []heading, code []block) {
	at, open := 0, ""
	for line := range strings.Lines(text) {
		plain := strings.TrimRight(line, "\r\n")
		if f := codeFence.FindStringSubmatch(plain); f != nil && open == "" {
			open = f[1]
			code = append(code, block{at, len(text)})
		} else if f != nil && strings.HasPrefix(f[1], open) && strings.TrimSpace(f[2]) == "" {
			open = ""
			code[len(code)-1].to = at + len(line)
		} else if open == "" {
			if h := headLine.FindStringSubmatch(plain); h != nil {
				heads = append(heads, heading{at, len(h[1]), h[2]})
			}
		}
		at += len(line)
	}
	return heads, code
}

// cut returns where a piece of the text that starts at from ends, at the end of a line if one is
// near. A block of code that would break goes to the next piece as a whole when it's not too long.
func cut(text string, from int, code []block) int {
	if len(text)-from <= MaxText {
		return len(text)
	}
	to := from + MaxText
	for _, b := range code {
		if b.from < to && to < b.to && b.from > from+MaxText/2 {
			return b.from
		}
	}
	return from + breakAt(text[from:to])
}

// breakAt finds a good place to end a text: a line, or else a word, in its last quarter.
func breakAt(s string) int {
	last := len(s) * 3 / 4
	for _, mark := range []string{"\n", " "} {
		if i := strings.LastIndex(s, mark); i >= last {
			return i + 1
		}
	}
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return len(s)
}

// start moves back to the start of the character that at is in.
func start(s string, at int) int {
	for at = min(at, len(s)); at > 0 && at < len(s) && !utf8.RuneStart(s[at]); {
		at--
	}
	return at
}

const (
	around      = 600  // characters shown on each side of a match
	wholeCode   = 4000 // a block of code up to this long is shown as a whole
	mostMatches = 1000
	mostPassage = MaxText - 4<<10 // leaves room for its headings
)

// passages returns what's around the matches from an offset on, each under its headings, how many
// matches there are, and where to go on, which is 0 after the last.
func passages(text string, find *regexp.Regexp, from int, heads []heading, code []block) (shown string, matches, next int) {
	var found []block
	all := find.FindAllStringIndex(text[from:], mostMatches)
	for _, m := range all {
		p := window(text, from, block{from + m[0], from + m[1]}, code)
		if n := len(found); n > 0 && p.from <= found[n-1].to && p.to-found[n-1].from <= mostPassage {
			found[n-1].to = max(found[n-1].to, p.to)
		} else {
			found = append(found, p)
		}
	}
	var b strings.Builder
	for i, p := range found {
		title := "[At " + strconv.Itoa(p.from)
		if under := headings(heads, p.from); under != "" {
			title += ", under " + under
		}
		title += "]\n"
		room := MaxText - b.Len() - len(title) - 1
		if b.Len() > 0 && p.to-p.from > room {
			return b.String(), len(all), p.from
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(title + strings.TrimRight(text[p.from:p.to], "\n") + "\n")
		if i == len(found)-1 && len(all) == mostMatches && p.to < len(text) {
			next = p.to
		}
	}
	return b.String(), len(all), next
}

// window is what's shown around a match: whole lines if they're short enough, and whole code.
func window(text string, first int, match block, code []block) block {
	w := block{start(text, max(first, match.from-around)), start(text, min(len(text), match.to+around))}
	if w.from > first {
		before := text[w.from:match.from]
		if i := strings.IndexByte(before, '\n'); i >= 0 {
			w.from += i + 1
		} else {
			w.from += strings.IndexByte(before, ' ') + 1
		}
	}
	if w.to < len(text) {
		after := text[match.to:w.to]
		if i := strings.LastIndexByte(after, '\n'); i >= 0 {
			w.to = match.to + i + 1
		} else if i := strings.LastIndexByte(after, ' '); i >= 0 {
			w.to = match.to + i
		}
	}
	i := sort.Search(len(code), func(i int) bool { return code[i].to > w.from })
	for _, c := range code[i:] {
		if c.from >= w.to {
			break
		}
		if c.to-c.from > wholeCode {
			continue
		}
		if c.from < w.from && w.from < c.to {
			w.from = max(first, c.from)
		}
		if c.from < w.to && w.to < c.to {
			w.to = c.to
		}
	}
	return w
}

// headings is where a place in the text is, such as "Restarting > The web interface".
func headings(heads []heading, at int) string {
	var over []heading
	for _, h := range heads {
		if h.at >= at {
			break
		}
		over = slices.DeleteFunc(over, func(o heading) bool { return o.level >= h.level })
		over = append(over, h)
	}
	names := make([]string, len(over))
	for i, h := range over {
		names[i] = short(h.text, 100)
	}
	return strings.Join(names, " > ")
}
