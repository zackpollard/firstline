package slack

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

const (
	// longest is how many characters a message gets. Slack only says that there's a limit, and people
	// were refused from about 13,000 on.
	longest = 12_000
	// roomy is what an action can have and still be shown as a whole, with what's said around it.
	roomy = 10_000
	// simplest is for a message that was refused, and shortest for what phones show of any.
	simplest, shortest = 3000, 700
	// folds is how many characters Slack surely shows at once, and foldsLines how many line breaks. It
	// can hide the rest behind a link.
	folds, foldsLines = 700, 5

	longestTitle, longestLabel, longestValue = 150, 75, 2000
	// A message can have 50 blocks, and a block 25 buttons.
	mostBlocks, mostRows, rowful = 36, 10, 25
)

// sheet collects the blocks of a message. Everything that comes from outside goes into rich text and
// plain text, which Slack shows as it is.
type sheet struct {
	blocks []object
	left   int  // characters
	whole  bool // nothing was left out
}

func styled(text string, style ...string) object {
	o := object{"type": "text", "text": text}
	if len(style) > 0 {
		o["style"] = object{style[0]: true}
	}
	return o
}

func plainText(text string) object {
	return object{"type": "plain_text", "text": text, "emoji": false}
}

const (
	full  = "{date_short_pretty} at {time}"
	clock = "{time}"
)

// stamp is a time in the reader's own zone.
func stamp(at time.Time, format string) object {
	return object{"type": "date", "timestamp": at.Unix(), "format": format, "fallback": at.UTC().Format("2 Jan 15:04 UTC")}
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

func clip(text string, most int) string {
	if channels.Characters(text) <= most {
		return text
	}
	for i, r := range text {
		if most--; r > 0xffff {
			most--
		}
		if most < 1 {
			return text[:i] + "…"
		}
	}
	return text
}

// take cuts a text that's too long for what's left, and leaves room for the others.
func (s *sheet) take(text string) string {
	if channels.Characters(text) > s.left {
		s.whole = false
		text = clip(text, s.left/2)
	}
	s.left -= channels.Characters(text)
	return text
}

// say adds a text, after a gap if there's one before it.
func (s *sheet) say(gap string, parts ...object) {
	parts = present(parts)
	if len(parts) == 0 {
		return
	}
	if n := len(s.blocks); n > 0 && s.blocks[n-1]["type"] == "rich_text" {
		inside := s.blocks[n-1]["elements"].([]object)
		if last := inside[len(inside)-1]; last["type"] == "rich_text_section" {
			last["elements"] = append(append(last["elements"].([]object), styled(gap)), parts...)
			return
		}
	}
	s.put(object{"type": "rich_text_section", "elements": parts})
}

// present leaves out empty texts, which Slack refuses.
func present(parts []object) []object {
	var out []object
	for _, p := range parts {
		if p["text"] != "" {
			out = append(out, p)
		}
	}
	return out
}

// put adds to the rich text that's there, because the number of blocks is limited.
func (s *sheet) put(part object) {
	if n := len(s.blocks); n > 0 && s.blocks[n-1]["type"] == "rich_text" {
		s.blocks[n-1]["elements"] = append(s.blocks[n-1]["elements"].([]object), part)
		return
	}
	s.blocks = append(s.blocks, object{"type": "rich_text", "elements": []object{part}})
}

func (s *sheet) code(text string) {
	if text = s.take(text); text != "" {
		s.put(object{"type": "rich_text_preformatted", "elements": []object{styled(text)}})
	}
}

// spans is what a block says in one piece.
func (s *sheet) spans(b channels.Block) []object {
	parts := []object{styled(s.take(b.Text))}
	for _, v := range b.Spans {
		if !v.At.IsZero() {
			parts = append(parts, stamp(v.At, clock))
		}
		switch text := s.take(v.Text); {
		case v.Bold:
			parts = append(parts, styled(text, "bold"))
		case v.Code:
			parts = append(parts, styled(text, "code"))
		default:
			parts = append(parts, styled(text))
		}
	}
	return present(parts)
}

func (s *sheet) summary(b channels.Block) []object {
	text := oneLine(b.Summary)
	s.whole = s.whole && channels.Characters(text) <= longestTitle
	parts := []object{styled(s.take(clip(text, longestTitle)))}
	if !b.At.IsZero() {
		if text != "" {
			parts = append(parts, styled(" "))
		}
		parts = append(parts, stamp(b.At, full))
	}
	return present(parts)
}

func (s *sheet) block(b channels.Block) {
	switch b.Kind {
	case "heading":
		parts := s.spans(b)
		for _, p := range parts {
			if p["type"] == "text" {
				p["style"] = object{"bold": true}
			}
		}
		s.say("\n\n", parts...)
	case "code":
		s.code(b.Text)
	case "quote":
		// Whose words they are comes first, so that nothing in them can say it's somebody else's.
		if b.Credit != "" {
			s.say("\n\n", styled(s.take(oneLine(b.Credit))+":", "bold"))
		}
		if parts := s.spans(b); len(parts) > 0 {
			s.put(object{"type": "rich_text_quote", "elements": parts})
		}
	case "list":
		var items []object
		for _, c := range b.Children {
			if parts := s.spans(c); len(parts) > 0 {
				items = append(items, object{"type": "rich_text_section", "elements": parts})
			}
		}
		if len(items) > 0 {
			s.put(object{"type": "rich_text_list", "style": "bullet", "elements": items})
		}
	case "fold", "diff":
		s.fold(b)
	default:
		s.say("\n\n", s.spans(b)...)
	}
}

// fold is a container that opens. It can't hold another one, so what's folded in it is shown openly.
func (s *sheet) fold(b channels.Block) {
	title := s.summary(b)
	inner := &sheet{left: s.left, whole: true}
	if b.Kind == "diff" {
		inner.code(b.Text)
	}
	for _, c := range b.Children {
		if c.Kind == "fold" || c.Kind == "diff" {
			inner.say("\n\n", inner.summary(c)...)
			if c.Kind == "diff" {
				inner.code(c.Text)
			}
			for _, d := range c.Children {
				inner.say("\n", inner.spans(d)...)
			}
			continue
		}
		inner.block(c)
	}
	s.left, s.whole = inner.left, s.whole && inner.whole
	if len(inner.blocks) == 0 {
		s.say("\n\n", title...)
		return
	}
	if len(title) == 0 {
		title = []object{styled("Details")}
	}
	s.blocks = append(s.blocks, object{
		"type": "container", "is_collapsible": true, "default_collapsed": !b.Open, "child_blocks": inner.blocks,
		"rich_text_title": paragraph(title...),
	})
}

// decides reports whether a post has buttons for something that can't be taken back.
func decides(p channels.ChatPost) bool {
	return (p.Kind == "approval" || p.Kind == "confirmation") && slices.ContainsFunc(p.Buttons, func(b channels.Button) bool { return b.Value != "" && !b.Done })
}

const inConsole = "Review the full action in the console. It’s too long for this chat."

// render is a post as blocks. It mentions one person at most.
func render(p channels.ChatPost, mention string) []object {
	s := &sheet{left: longest, whole: true}
	if p.Title != "" {
		s.title(p)
	}
	var first []object
	if mention != "" {
		first = append(first, object{"type": "user", "user_id": mention}, styled(" "))
	}
	if p.Kind == "page" || p.Kind == "ack" {
		first = append(first, styled(s.take(strings.TrimSpace(p.Text))))
		p.Text = ""
	}
	s.say("\n\n", first...)
	if p.State.Description != "" || !p.Since.IsZero() {
		state := []object{styled(p.State.Description)}
		if !p.Since.IsZero() {
			if p.State.Description != "" {
				state = append(state, styled(" · "))
			}
			state = append(state, styled("Opened "), stamp(p.Since, full))
		}
		s.say("\n\n", state...)
	}
	// Other lines than those of the action can be hidden without harm.
	breaks := strings.Count(p.Code, "\n")
	if len(s.blocks) > 0 && s.blocks[len(s.blocks)-1]["type"] == "rich_text" {
		breaks += 2
	}
	s.code(p.Code)
	gap := "\n\n"
	for _, f := range p.Facts {
		parts := []object{styled(s.take(oneLine(f.Label))+":", "bold"), styled(" " + s.take(oneLine(f.Value)))}
		if !f.At.IsZero() {
			parts = append(parts, styled(" "), stamp(f.At, full), styled(f.After))
		}
		s.say(gap, parts...)
		gap = "\n"
	}
	s.say("\n\n", styled(s.take(strings.TrimSpace(p.Text))))
	for _, b := range p.Body {
		if len(s.blocks) >= mostBlocks {
			s.whole = false
			break
		}
		s.block(b)
	}
	switch {
	case !s.whole && decides(p):
		s.say("\n\n", styled(inConsole))
	case !s.whole:
		s.say("\n\n", styled("The rest is in the console."))
	case decides(p) && (longest-s.left > folds || breaks >= foldsLines):
		// It comes first and stands alone, because what's folded is the end.
		after := 0
		if len(s.blocks) > 0 && s.blocks[0]["type"] == "header" {
			after = 1
		}
		s.blocks = slices.Insert(s.blocks, after, paragraph(styled("Slack may fold a long message. Open all of this one before you decide.")))
	}
	return append(s.rich(), buttons(p, s.whole)...)
}

func (s *sheet) title(p channels.ChatPost) {
	mark := map[string]string{"critical": "🔴 ", "major": "🟠 ", "minor": "🟡 "}[p.State.Severity]
	if p.State.Status == "resolved" {
		mark = "✅ "
	}
	title := s.take(mark + oneLine(p.Title))
	if channels.Characters(title) > longestTitle {
		s.say("", styled(title, "bold"))
		return
	}
	s.blocks = append(s.blocks, object{"type": "header", "text": plainText(title)})
}

// rich makes sure that there's rich text in the message. Slack doesn't let an edit take that away, so
// a title that has nothing below it isn't a header.
func (s *sheet) rich() []object {
	if slices.ContainsFunc(s.blocks, func(b object) bool { return b["type"] == "rich_text" }) {
		return s.blocks
	}
	top, below := "…", s.blocks
	if len(below) > 0 && below[0]["type"] == "header" {
		top, below = below[0]["text"].(object)["text"].(string), below[1:]
	}
	return append([]object{paragraph(styled(top, "bold"))}, below...)
}

// paragraph is rich text with one section.
func paragraph(parts ...object) object {
	return object{"type": "rich_text", "elements": []object{{"type": "rich_text_section", "elements": parts}}}
}

// simple is a post without anything that Slack could object to.
func simple(p channels.ChatPost, mention string) []object {
	text := clip(p.Plain(), simplest)
	if decides(p) {
		text = inConsole + "\n" + text
	}
	parts := []object{styled(text + links(p))}
	if mention != "" {
		parts = append([]object{{"type": "user", "user_id": mention}, styled(" ")}, parts...)
	}
	p.Buttons = slices.DeleteFunc(slices.Clone(p.Buttons), func(b channels.Button) bool { return b.URL != "" })
	return append([]object{paragraph(parts...)}, buttons(p, false)...)
}

// links are the addresses of a post's buttons, spelled out.
func links(p channels.ChatPost) (text string) {
	for _, b := range p.Buttons {
		if b.URL != "" {
			text += "\n" + oneLine(b.Label) + ": " + b.URL
		}
	}
	return text
}

// What a button does is in its ID, because only that and its value come back.
const press, ask, open, done = "press", "ask", "open", "done"

// buttons leaves out those that decide about something that isn't shown as a whole.
func buttons(p channels.ChatPost, whole bool) []object {
	var rows []object
	var row []object
	last, list := 0, p.Buttons
	flat := manyRows(list)
	flush := func() {
		if len(row) > 0 && len(rows) < mostRows {
			rows = append(rows, object{"type": "actions", "elements": row})
		}
		row = nil
	}
	for n, b := range list {
		o := object{"type": "button", "text": plainText(cmp.Or(clip(oneLine(b.Label), longestLabel), "…"))}
		does := press
		switch {
		case b.Done:
			does = done
			o["disabled"] = true
		case b.URL != "":
			does = open
			o["url"] = b.URL
		case b.Value == "" || len(b.Value) > longestValue || decides(p) && !whole: // Copy, too
			continue
		default:
			if b.Asks {
				does = ask
			}
			o["value"] = b.Value
		}
		o["action_id"] = fmt.Sprintf("%s-%d", does, n)
		switch b.Style {
		case "primary", "success":
			o["style"] = "primary"
		case "danger":
			o["style"] = "danger"
		}
		if len(row) == rowful || !flat && b.Row != last {
			flush()
		}
		last = b.Row
		row = append(row, o)
	}
	flush()
	return rows
}

// manyRows reports whether the buttons need more rows than there's room for. They then follow each
// other.
func manyRows(list []channels.Button) bool {
	rows := map[int]bool{}
	for _, b := range list {
		rows[b.Row] = true
	}
	return len(rows) > mostRows
}

// escape makes a text safe where Slack reads its own markup. What counts is how long it is after
// that.
func escape(text string, most int) string {
	var out strings.Builder
	for _, r := range text {
		c := escaped.Replace(string(r))
		if most -= channels.Characters(c); most < 1 {
			out.WriteString("…")
			break
		}
		out.WriteString(c)
	}
	return out.String()
}
