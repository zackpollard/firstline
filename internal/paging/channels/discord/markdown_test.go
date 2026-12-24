package discord_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

// view is what people see of a text.
type view struct {
	text            string
	code            []string
	links, previews []channelstest.Link
	mentions        []string
}

// These are what Discord looks for in a text, in this order. The first one that matches where it is
// wins.
var (
	fence      = regexp.MustCompile("(?i)^```(?:([a-z0-9_+\\-.#]+?)\\n)?\\n*([^\\n](?s:.*?))\\n*```")
	inCode     = regexp.MustCompile("^`+")
	plain      = regexp.MustCompile(`^\\([^0-9A-Za-z\s])`)
	bracketed  = regexp.MustCompile(`^<(https?://[^ >\n]+)>`)
	bare       = regexp.MustCompile(`^https?://[^\s<]+[^<.,:;"')\]\s]`)
	masked     = regexp.MustCompile(`^\[([^\]\n]+)\]\(<?(https?://[^)\s>]+)>?\)`)
	person     = regexp.MustCompile(`^<@!?([0-9]+)>`)
	many       = regexp.MustCompile(`^(?:<@&[0-9]+>|@everyone|@here)`)
	at         = regexp.MustCompile(`^<t:(-?[0-9]+)(?::[tTdDfFsSR])?>`)
	special    = regexp.MustCompile(`^<(?:#[0-9]+|a?:\w+:[0-9]+|/[^>]+:[0-9]+|id:\w+)>`)
	emoji      = regexp.MustCompile(`^:[\w+~-]+:`)
	styled     = regexp.MustCompile(`^(?s:\*\*(.+?)\*\*|__(.+?)__|~~(.+?)~~|\*([^\s*].*?)\*|_([^\s_].*?)_)`)
	hidden     = regexp.MustCompile(`^(?s:\|\|(.+?)\|\|)`)
	lineStarts = regexp.MustCompile(`^(?:[ \t]*(?:#{1,3}|-#|[-*+]|[0-9]+[.)]|>>>|>)[ \t]+)+`)
)

func show(text string) (v view) {
	v.read(text)
	for i, c := range v.code {
		v.code[i] = strings.ReplaceAll(c, "\u200b", "") // nobody sees that
	}
	return v
}

func (v *view) say(s string) { v.text += s }

func (v *view) read(text string) {
	start := true
	for len(text) > 0 {
		if start {
			if s := lineStarts.FindString(text); s != "" { // it looks different, and isn't there as it was
				text = text[len(s):]
				start = false
				continue
			}
		}
		n := v.one(text)
		if n == 0 {
			n = 1
			v.say(text[:1])
		}
		start = text[n-1] == '\n'
		text = text[n:]
	}
}

// one reads whatever starts here, and is 0 for an ordinary letter.
func (v *view) one(text string) int {
	switch {
	case plain.MatchString(text):
		s := []rune(text[1:])[0]
		v.say(string(s))
		return 1 + len(string(s))
	case fence.MatchString(text):
		m := fence.FindStringSubmatch(text)
		v.code = append(v.code, m[2])
		return len(m[0])
	case inCode.MatchString(text):
		ticks := inCode.FindString(text)
		if i := strings.Index(text[len(ticks):], ticks); i > 0 {
			v.say(text[len(ticks) : len(ticks)+i])
			return 2*len(ticks) + i
		}
		v.say(ticks)
		return len(ticks)
	case bracketed.MatchString(text):
		m := bracketed.FindStringSubmatch(text)
		v.say(m[1])
		return len(m[0])
	case masked.MatchString(text):
		m := masked.FindStringSubmatch(text)
		v.say(m[1])
		v.links = append(v.links, channelstest.Link{Text: m[1], URL: m[2]})
		return len(m[0])
	case bare.MatchString(text):
		s := bare.FindString(text)
		v.say(s)
		v.previews = append(v.previews, channelstest.Link{Text: "a preview", URL: s})
		return len(s)
	case person.MatchString(text):
		m := person.FindStringSubmatch(text)
		v.mentions = append(v.mentions, "@"+m[1])
		return len(m[0])
	case many.MatchString(text):
		v.mentions = append(v.mentions, "everybody")
		return len(many.FindString(text))
	case at.MatchString(text):
		m := at.FindStringSubmatch(text)
		unix, _ := strconv.ParseInt(m[1], 10, 64)
		v.say(time.Unix(unix, 0).UTC().Format("2 Jan 15:04"))
		return len(m[0])
	case special.MatchString(text), emoji.MatchString(text):
		v.say("\u25a1") // a picture, or the name of something else
		return len(special.FindString(text)) + len(emoji.FindString(text))
	case hidden.MatchString(text):
		v.say("\u2588\u2588")
		return len(hidden.FindString(text))
	case styled.MatchString(text):
		m := styled.FindStringSubmatch(text)
		for _, s := range m[1:] {
			if s != "" {
				inner := view{}
				inner.read(s)
				v.say(inner.text)
				v.code, v.links = append(v.code, inner.code...), append(v.links, inner.links...)
				v.previews, v.mentions = append(v.previews, inner.previews...), append(v.mentions, inner.mentions...)
			}
		}
		return len(m[0])
	}
	return 0
}

// The reader above is what most other tests rely on.
func TestReader(t *testing.T) {
	for text, want := range map[string]view{
		`a \*b\* **c \*d** _e_`:        {text: "a *b* c *d e"},
		"# Title\n- one\n> two":        {text: "Title\none\ntwo"},
		"||no|| :warning: \\:warning:": {text: "\u2588\u2588 \u25a1 :warning:"},
		"[a](https://b.example)":       {text: "a", links: []channelstest.Link{{Text: "a", URL: "https://b.example"}}},
		"<https://b.example/_c_>|":     {text: "https://b.example/_c_|"},
		"<@12> @here \\<@12> \\@here":  {text: "  <@12> @here", mentions: []string{"@12", "everybody"}},
		"```sh\na `b`\n```\nc `d*e*`":  {text: "\nc d*e*", code: []string{"a `b`"}},
		"```\na`\u200b``\n```":         {code: []string{"a```"}},
	} {
		got := show(text)
		if got.text != want.text || strings.Join(got.code, "|") != strings.Join(want.code, "|") || strings.Join(got.mentions, "|") != strings.Join(want.mentions, "|") || len(got.links) != len(want.links) || len(got.previews) > 0 {
			t.Errorf("%q is read as %+v", text, got)
		}
	}
}
