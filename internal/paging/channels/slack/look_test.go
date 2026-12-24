package slack_test

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/paging/channels/channelstest"
)

// element is any block or part of one.
type element struct {
	Type     string
	Text     words
	Elements []element
	Children []element `json:"child_blocks"`
	Title    *words
	Rich     *element `json:"rich_text_title"`
	Fold     bool     `json:"is_collapsible"`
	User     string   `json:"user_id"`
	URL      string
	Value    string
	Action   string `json:"action_id"`
	Style    any
	Disabled bool
	Fallback string
	Format   string
	At       int64 `json:"timestamp"`
}

// words is a text on its own in rich text, and an object elsewhere.
type words struct {
	Type, Text string
	Emoji      *bool
	bare       bool
}

func (w *words) UnmarshalJSON(raw []byte) error {
	if raw[0] == '"' {
		w.bare = true
		return json.Unmarshal(raw, &w.Text)
	}
	type object words
	return json.Unmarshal(raw, (*object)(w))
}

func parsed(blocks []object) (out []element) {
	raw, _ := json.Marshal(blocks)
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

func rich(blocks []object) bool {
	return slices.ContainsFunc(blocks, func(b object) bool { return b["type"] == "rich_text" })
}

func pressable(blocks []object) (out []element) {
	for _, b := range parsed(blocks) {
		for _, e := range b.Elements {
			if e.Type == "button" && !e.Disabled {
				out = append(out, e)
			}
		}
	}
	return out
}

// wrong is the error that Slack has for blocks that break its rules.
func wrong(blocks []object) string {
	if len(blocks) > 50 {
		return "invalid_blocks"
	}
	total := 0
	good := func(w words, most int) bool {
		n := utf8.RuneCountInString(w.Text)
		return w.Type == "plain_text" && !w.bare && n > 0 && n <= most
	}
	inline := func(list []element, allowed ...string) bool {
		for _, e := range list {
			total += utf8.RuneCountInString(e.Text.Text)
			switch {
			case !slices.Contains(allowed, e.Type):
				return false
			case e.Type == "text" && (!e.Text.bare || e.Text.Text == ""):
				return false
			case e.Type == "user" && e.User == "", e.Type == "date" && (e.Format == "" || e.At == 0):
				return false
			}
		}
		return len(list) > 0
	}
	var check func(b element, inside bool) bool
	check = func(b element, inside bool) bool {
		switch b.Type {
		case "header":
			total += utf8.RuneCountInString(b.Text.Text)
			return good(b.Text, 150)
		case "rich_text":
			for _, e := range b.Elements {
				switch e.Type {
				case "rich_text_section", "rich_text_quote":
					if !inline(e.Elements, "text", "user", "date", "link") {
						return false
					}
				case "rich_text_preformatted":
					if !inline(e.Elements, "text", "link") {
						return false
					}
				case "rich_text_list":
					if len(e.Elements) == 0 {
						return false
					}
					for _, item := range e.Elements {
						if item.Type != "rich_text_section" || !inline(item.Elements, "text", "user", "date", "link") {
							return false
						}
					}
				default:
					return false
				}
			}
			return len(b.Elements) > 0
		case "container":
			if inside || len(b.Children) == 0 || len(b.Children) > 10 || b.Rich == nil && (b.Title == nil || !good(*b.Title, 150)) || b.Rich != nil && !check(*b.Rich, true) {
				return false
			}
			return !slices.ContainsFunc(b.Children, func(c element) bool { return !check(c, true) })
		case "actions":
			ids := map[string]bool{}
			for _, e := range b.Elements {
				if e.Type != "button" || !good(e.Text, 75) || ids[e.Action] || e.Action == "" || len(e.Action) > 255 || len(e.Value) > 2000 || len(e.URL) > 3000 || e.Style != nil && e.Style != "primary" && e.Style != "danger" {
					return false
				}
				ids[e.Action] = true
			}
			return len(b.Elements) > 0 && len(b.Elements) <= 25
		}
		return false
	}
	for _, b := range parsed(blocks) {
		if !check(b, false) {
			return "invalid_blocks"
		}
	}
	if total > 13_000 {
		return "msg_blocks_too_long"
	}
	return ""
}

// marked is what Slack acts on in a text, whatever else the message says.
var marked = regexp.MustCompile(`<([^<>|]*)(?:\|([^<>]*))?>`)

// look is a message the way people see it. With blocks, the text is only for notifications, but a
// mention in it could still ring.
func (s *workspace) look(m *message) (p channelstest.Post) {
	mentions := func(who string) {
		if !slices.Contains(p.Mentions, who) {
			p.Mentions = append(p.Mentions, who)
		}
	}
	shown := marked.ReplaceAllStringFunc(m.Text, func(all string) string {
		parts := marked.FindStringSubmatch(all)
		switch what := parts[1]; {
		case strings.HasPrefix(what, "!"):
			mentions("everybody")
		case strings.HasPrefix(what, "@"):
			mentions(what[1:])
		case parts[2] != "" && parts[2] != what:
			p.Links = append(p.Links, channelstest.Link{Text: parts[2], URL: what})
		}
		return parts[2]
	})
	if m.Names && regexp.MustCompile(`@(here|channel|everyone)`).MatchString(m.Text) {
		mentions("everybody")
	}
	var text strings.Builder
	if len(m.Blocks) == 0 {
		text.WriteString(strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(shown))
	}
	inline := func(list []element) string {
		var out strings.Builder
		for _, e := range list {
			switch e.Type {
			case "text":
				out.WriteString(e.Text.Text)
			case "date":
				out.WriteString(e.Fallback)
			case "user":
				mentions(e.User)
				out.WriteString("@" + e.User)
			case "link":
				if e.Text.Text != "" && e.Text.Text != e.URL {
					p.Links = append(p.Links, channelstest.Link{Text: e.Text.Text, URL: e.URL})
				}
				out.WriteString(e.URL)
			}
		}
		return out.String()
	}
	var show func(b element)
	show = func(b element) {
		switch b.Type {
		case "header":
			text.WriteString(b.Text.Text)
			if b.Text.Emoji == nil || *b.Text.Emoji { // it would turn :warning: into a picture
				text.WriteString(" with emoji")
			}
		case "rich_text":
			for _, e := range b.Elements {
				switch e.Type {
				case "rich_text_preformatted":
					p.Code = append(p.Code, inline(e.Elements))
				case "rich_text_list":
					for _, item := range e.Elements {
						text.WriteString("\n• " + inline(item.Elements))
					}
				default:
					text.WriteString(inline(e.Elements))
				}
				text.WriteString("\n")
			}
		case "container":
			if b.Rich != nil {
				show(*b.Rich)
			} else {
				text.WriteString(b.Title.Text)
			}
			for _, c := range b.Children {
				show(c)
			}
		case "actions":
			for _, e := range b.Elements {
				p.Buttons = append(p.Buttons, channelstest.Button{Label: e.Text.Text, URL: e.URL, Dead: e.Disabled})
			}
		}
		text.WriteString("\n")
	}
	for _, b := range parsed(m.Blocks) {
		show(b)
	}
	p.Text = text.String()
	if m.Preview && strings.Contains(p.Text, "://") {
		p.Links = append(p.Links, channelstest.Link{Text: "a preview"})
	}
	return p
}
