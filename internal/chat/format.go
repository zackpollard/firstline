package chat

import (
	"regexp"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/redact"
)

type block = channels.Block
type span = channels.Span
type fact = channels.Fact

var inline = regexp.MustCompile("\x60[^\x60]+\x60|" + `\*\*[^*]+\*\*|\[[^\]]+\]\([^)]+\)`)
var language = regexp.MustCompile(`^[a-zA-Z0-9_+-]{0,24}$`)

func paragraph(line string) block {
	var b block
	start := 0
	for _, loc := range inline.FindAllStringIndex(line, -1) {
		v := line[loc[0]:loc[1]]
		b.Spans = append(b.Spans, span{Text: line[start:loc[0]]})
		switch v[0] {
		case '*':
			b.Spans = append(b.Spans, span{Text: v[2 : len(v)-2], Bold: true})
		case '[':
			b.Spans = append(b.Spans, span{Text: strings.Replace(v[1:], "](", " (", 1)})
		default:
			b.Spans = append(b.Spans, span{Text: v[1 : len(v)-1], Code: true})
		}
		start = loc[1]
	}
	if start == 0 {
		b.Text = line
	} else if start < len(line) {
		b.Spans = append(b.Spans, span{Text: line[start:]})
	}
	return b
}
func formatted(text string) post {
	p := post{Kind: "text"}
	lines := strings.Split(redact.StoredText(text), "\n")
	for i := 0; i < len(lines); i++ {
		l := lines[i]
		if l == "" {
			continue
		}
		if lang, ok := strings.CutPrefix(l, "```"); ok && language.MatchString(lang) {
			j := i + 1
			for j < len(lines) && lines[j] != "```" {
				j++
			}
			if j < len(lines) && j > i+1 {
				code := strings.Join(lines[i+1:j], "\n")
				p.Body = append(p.Body, block{Kind: "code", Text: code, Language: lang})
				if (lang == "sh" || lang == "bash" || lang == "shell") && code != "" && channels.Characters(code) <= 256 {
					p.Buttons = append(p.Buttons, button{Label: "Copy", Copy: code, Row: len(p.Buttons)})
				}
				i = j
				continue
			}
		}
		if strings.HasPrefix(l, "- ") || strings.HasPrefix(l, "* ") {
			n := len(p.Body)
			if n == 0 || p.Body[n-1].Kind != "list" {
				p.Body = append(p.Body, block{Kind: "list"})
				n++
			}
			b := &p.Body[n-1]
			b.Children = append(b.Children, paragraph(l[2:]))
			continue
		}
		title := strings.TrimLeft(l, "#")
		if n := len(l) - len(title); n > 0 && n <= 6 && strings.HasPrefix(title, " ") {
			b := paragraph(title[1:])
			b.Kind = "heading"
			p.Body = append(p.Body, b)
			continue
		}
		p.Body = append(p.Body, paragraph(l))
	}
	return p
}

// lead is a text without all but its first paragraph, which is folded under a name.
func lead(text, rest string) []block {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	n, said, code := 0, false, false
	for ; n < len(lines) && (code || !said || strings.TrimSpace(lines[n]) != ""); n++ {
		code = code != strings.HasPrefix(lines[n], "```")
		said = said || strings.TrimSpace(lines[n]) != "" && !strings.HasPrefix(lines[n], "#")
	}
	first := formatted(strings.Join(lines[:n], "\n")).Body
	if more := formatted(strings.Join(lines[n:], "\n")).Body; len(more) > 0 {
		first = append(first, block{Kind: "fold", Summary: rest, Children: more})
	}
	return first
}

func step(at time.Time, title string) block {
	return block{Spans: []span{{At: at, Text: " " + redact.StoredText(title)}}}
}
