package discord

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/paging/channels"
)

// What a message can hold.
const (
	longestText    = 2000 // of a message that isn't made of components
	longestDisplay = 4000 // all the text in components together
	mostComponents = 40   // nested ones too
	mostButtons    = 25
	mostInRow      = 5
	mostFolds      = 10 // in one component
	longestButton  = 80
	longestFold    = 100
	longestLink    = 512
)

// These are flags of a message.
const (
	noPreviews   = 1 << 2
	forOnePerson = 1 << 6
	silent       = 1 << 12
	ofComponents = 1 << 15 // it can't be taken back
)

// These are types of components.
const (
	row         = 1
	aButton     = 2
	textInput   = 4
	textDisplay = 10
	attachment  = 13
	container   = 17
	aLabel      = 18
	collapsible = 24
)

const outputName = "output.txt"

// component is any of them. Discord also sends back what's in a message and in a form that way.
type component struct {
	Type       int         `json:"type"`
	Content    string      `json:"content,omitempty"`
	Components []component `json:"components,omitempty"`
	Items      []fold      `json:"items,omitempty"`
	Accent     int         `json:"accent_color,omitempty"`
	Style      int         `json:"style,omitempty"`
	Label      string      `json:"label,omitempty"`
	ID         string      `json:"custom_id,omitempty"`
	URL        string      `json:"url,omitempty"`
	Disabled   bool        `json:"disabled,omitempty"`
	File       *file       `json:"file,omitempty"`
	Component  *component  `json:"component,omitempty"`
	MaxLength  int         `json:"max_length,omitempty"`
	Value      string      `json:"value,omitempty"`
}

type fold struct {
	Label      string      `json:"label"`
	Expanded   bool        `json:"expanded,omitempty"`
	Components []component `json:"components"`
}

type file struct {
	URL string `json:"url"`
}

type message struct {
	Content    string      `json:"content,omitempty"`
	Components []component `json:"components"`
	Flags      int         `json:"flags,omitempty"`
	Mentions   mentions    `json:"allowed_mentions"`
	Reference  *reference  `json:"message_reference,omitempty"`
	file       string
}

// mentions are the accounts that a message may call. Parse stays empty, so nothing in a text can, and
// Discord doesn't call whoever is answered unless that's asked for too.
type mentions struct {
	Parse [0]string `json:"parse"`
	Users []string  `json:"users,omitempty"`
}

type reference struct {
	Message string `json:"message_id"`
	// Must is false, so an answer to a message that's gone still arrives.
	Must bool `json:"fail_if_not_exists"`
}

// markup is all that could mean something to Discord in a text. The first part finds addresses,
// which stay links, the second last one names of emoji, and the last one what starts a line of a list.
var markup = regexp.MustCompile("https?://[^\\s<>\\\\|`*]+|[\\\\*_~`|<>\\[\\]#@]|:[0-9A-Za-z+-]|(?m:^[ \\t]*(?:[-+]|[0-9]+[.)]))")

// escape makes Discord show a text the way it is. An address gets brackets, which end it where it
// ends and keep Discord from showing a preview.
func escape(text string) string {
	return markup.ReplaceAllStringFunc(text, func(s string) string {
		switch {
		case strings.HasPrefix(s, "http"):
			address := strings.TrimRight(s, ".,:;!?)\"'")
			if strings.HasSuffix(address, "/") && strings.Count(address, "/") == 2 { // there's nothing in it
				return strings.Replace(s, ":", `\:`, 1)
			}
			return "<" + address + ">" + s[len(address):]
		case s[0] == ':':
			return `\` + s
		}
		return s[:len(s)-1] + `\` + s[len(s)-1:]
	})
}

func oneLine(text string) string { return strings.Join(strings.Fields(text), " ") }

// fenced is a block of code. Three backticks would end it, so there's something invisible between them.
func fenced(language, code string) string {
	if strings.TrimSpace(code) == "" {
		return ""
	}
	if strings.Contains(code, "```") {
		code = strings.ReplaceAll(code, "``", "`\u200b`")
	}
	return "```" + language + "\n" + code + "\n```"
}

// stamp is a time that everybody sees in their own zone.
func stamp(at time.Time, style string) string {
	return "<t:" + strconv.FormatInt(at.Unix(), 10) + ":" + style + ">"
}

func bold(text string) string {
	if text = escape(oneLine(text)); text == "" {
		return ""
	}
	return "**" + text + "**"
}

func inline(b channels.Block) string {
	var s strings.Builder
	s.WriteString(escape(b.Text))
	for _, v := range b.Spans {
		if !v.At.IsZero() {
			s.WriteString(stamp(v.At, "t"))
		}
		text := strings.TrimSpace(v.Text)
		before, after, _ := strings.Cut(v.Text, text) // spaces inside would show the marks instead
		switch {
		case text == "":
			s.WriteString(v.Text)
		case v.Bold:
			s.WriteString(before + bold(text) + after)
		case v.Code && !strings.Contains(text, "`"):
			s.WriteString(before + "`" + oneLine(text) + "`" + after)
		default:
			s.WriteString(escape(v.Text))
		}
	}
	return s.String()
}

// markdown is a part of a text. Something that folds is only its content under a title here, because
// that can't be in something else that folds.
func markdown(b channels.Block) string {
	var children []string
	for _, c := range b.Children {
		children = append(children, markdown(c))
	}
	switch b.Kind {
	case "heading":
		if text := oneLine(inline(b)); text != "" {
			return "### " + text
		}
		return ""
	case "list":
		for i, c := range children {
			if c != "" {
				children[i] = "- " + strings.ReplaceAll(c, "\n", "\n  ")
			}
		}
		return lines(children...)
	case "quote":
		text := "> " + strings.ReplaceAll(escape(b.Text), "\n", "\n> ")
		if b.Credit != "" {
			text = bold(b.Credit+":") + "\n" + text
		}
		return text
	case "code":
		return fenced(b.Language, b.Text)
	case "diff":
		return lines(bold(summary(b)), fenced(b.Language, b.Text))
	case "fold":
		return lines(append([]string{bold(summary(b))}, children...)...)
	}
	return inline(b)
}

// summary is what stands on something that folds, where Discord shows no time by itself.
func summary(b channels.Block) string {
	if b.At.IsZero() {
		return b.Summary
	}
	return strings.TrimSpace(b.Summary + " " + b.At.UTC().Format("2 Jan 15:04 UTC"))
}

func lines(list ...string) string {
	return strings.Join(slices.DeleteFunc(list, func(s string) bool { return strings.TrimSpace(s) == "" }), "\n")
}

// Severity has a color and a mark, because not everybody can tell the colors apart.
var severities = map[string]struct {
	mark  string
	color int
}{"critical": {"🔴 ", 0xdc2626}, "major": {"🟠 ", 0xea580c}, "minor": {"🟡 ", 0xca8a04}, "resolved": {"✅ ", 0x16a34a}}

func severity(s channels.State) string {
	if s.Status == "resolved" {
		return s.Status
	}
	return s.Severity
}

func title(p channels.ChatPost) string {
	text := escape(oneLine(p.Title))
	if text == "" {
		return ""
	}
	return "### " + severities[severity(p.State)].mark + text
}

func since(p channels.ChatPost) string {
	text := escape(p.State.Description)
	if p.Since.IsZero() {
		return text
	}
	if text != "" {
		text += " · "
	}
	return text + "Opened " + stamp(p.Since, "R")
}

func facts(p channels.ChatPost) string {
	var list []string
	for _, f := range p.Facts {
		text := bold(f.Label+":") + " " + escape(oneLine(f.Value))
		if !f.At.IsZero() {
			text = strings.TrimSpace(text) + " " + stamp(f.At, "s") + escape(f.After)
		}
		list = append(list, text)
	}
	return lines(list...)
}

func compose(p channels.ChatPost) []component {
	var out []component
	say := func(list ...string) {
		if text := lines(list...); text != "" {
			out = append(out, component{Type: textDisplay, Content: text})
		}
	}
	say(title(p), since(p))
	say(fenced("", p.Code))
	say(facts(p))
	say(escape(p.Text))
	var text []string
	for _, b := range p.Body {
		if b.Kind != "fold" && b.Kind != "diff" {
			text = append(text, markdown(b))
			continue
		}
		say(text...)
		text = nil
		// A label is cut after a line, so a long one is there again as a whole.
		f, full := fold{Label: cut(oneLine(summary(b)), longestFold), Expanded: b.Open || b.Kind == "diff"}, b
		if f.Label == oneLine(summary(b)) {
			full.Summary, full.At = "", time.Time{}
		}
		content := markdown(full)
		if content == "" || f.Label == "" {
			say(lines(escape(f.Label), content))
			continue
		}
		f.Components = []component{{Type: textDisplay, Content: content}}
		if n := len(out) - 1; n < 0 || out[n].Type != collapsible || len(out[n].Items) == mostFolds {
			out = append(out, component{Type: collapsible})
		}
		last := &out[len(out)-1]
		last.Items = append(last.Items, f)
	}
	say(text...)
	return out
}

// size counts components and characters the way Discord does. It doesn't say whether the labels of
// what folds count too, so they do here.
func size(list []component) (parts, characters int) {
	for _, c := range list {
		inside := c.Components
		for _, f := range c.Items {
			characters += channels.Characters(f.Label)
			inside = append(slices.Clip(inside), f.Components...)
		}
		p, n := size(inside)
		parts, characters = parts+p+1, characters+n+channels.Characters(c.Content)
	}
	return parts, characters
}

func fits(list []component) bool {
	parts, characters := size(list)
	return parts <= mostComponents && characters <= longestDisplay
}

// linkable leaves out addresses that Discord may not take for a button, such as http://firstline:8080.
func linkable(address string) bool {
	u, err := url.Parse(address)
	return err == nil && strings.ContainsAny(u.Hostname(), ".:") && len(address) <= longestLink
}

// spell writes the addresses of some buttons in the text instead.
func spell(p channels.ChatPost, which func(string) bool) (channels.ChatPost, string) {
	var links []string
	buttons := p.Buttons
	p.Buttons = nil
	for _, b := range buttons {
		if b.URL != "" && which(b.URL) {
			links = append(links, escape(oneLine(b.Label)+": "+b.URL))
		} else {
			p.Buttons = append(p.Buttons, b)
		}
	}
	return p, lines(links...)
}

// The value of a button comes back when it's pressed, and only what's here says what it does. No two
// in a message can have the same.
const (
	presses = "p:"
	asks    = "a:"
	entered = "f:" // the form that asks opened
	dead    = "d:"
)

// rows are the buttons that there's room for.
func rows(buttons []channels.Button) []component {
	styles := map[string]int{"primary": 1, "success": 3, "danger": 4}
	var list []component
	var in []int // the row of each
	for i, b := range buttons {
		c := component{Type: aButton, Label: cmp.Or(cut(oneLine(b.Label), longestButton), "…")}
		switch {
		case b.Copy != "" || len(list) == mostButtons:
			continue // it can't copy, but the text has the same
		case b.Done:
			c.Style, c.ID, c.Disabled = 2, dead+strconv.Itoa(i), true
		case b.URL != "":
			c.Style, c.URL = 5, b.URL
		default:
			c.Style, c.ID = cmp.Or(styles[b.Style], 2), presses+b.Value
			if b.Asks {
				c.ID = asks + b.Value
			}
		}
		list, in = append(list, c), append(in, b.Row)
	}
	pack := func(together func(i int) bool) (out []component) {
		for i, c := range list {
			if n := len(out) - 1; n >= 0 && together(i) && len(out[n].Components) < mostInRow {
				out[n].Components = append(out[n].Components, c)
			} else {
				out = append(out, component{Type: row, Components: []component{c}})
			}
		}
		return out
	}
	out := pack(func(i int) bool { return in[i] == in[i-1] })
	if len(out) > mostInRow { // as many as an ordinary message can have
		out = pack(func(int) bool { return true })
	}
	return out
}

// render is a page as an ordinary message, whose text is sure to be on a locked phone too, and the
// rest out of components.
func render(p channels.ChatPost) message {
	if p.Kind == "page" || p.Kind == "ack" {
		return page(p, linkable)
	}
	return rich(p)
}

func page(p channels.ChatPost, button func(string) bool) message {
	p, links := spell(p, func(address string) bool { return !button(address) })
	m := message{Flags: noPreviews, Components: append([]component{}, rows(p.Buttons)...)}
	call := ""
	if account, ok := strings.CutPrefix(p.For, "@"); ok {
		m.Mentions.Users = []string{account}
		call = "<@" + account + ">"
	}
	p.Title = channels.Headline(p.Title)
	rest := lines(facts(p), markdown(channels.Block{Kind: "fold", Children: p.Body}))
	if channels.Characters(rest) > longestText/2 { // it says less than the text does
		rest = ""
	}
	m.Content = fit(p.Text, longestText, func(text string) string {
		return lines(title(p), escape(text), since(p), rest, links, call)
	})
	return m
}

func rich(p channels.ChatPost) message {
	short, links := spell(p, func(address string) bool { return !linkable(address) })
	if links != "" {
		return arrange(p, append(compose(short), component{Type: textDisplay, Content: links}), short.Buttons)
	}
	return arrange(p, compose(short), short.Buttons)
}

// arrange puts the buttons under what a message says. If there's no room for all of that, what folds
// goes first, because the console has it too.
func arrange(p channels.ChatPost, body []component, buttons []channels.Button) message {
	if p.File != "" {
		body = append(body, component{Type: attachment, File: &file{"attachment://" + outputName}})
	}
	under := rows(buttons)
	if m := framed(p, slices.Concat(body, under)); fits(m.Components) {
		return m
	}
	body = slices.DeleteFunc(body, func(c component) bool { return c.Type == collapsible })
	if m := framed(p, slices.Concat(body, under)); len(body) > 0 && !decides(p) && fits(m.Components) {
		return m
	}
	return simple(p, linkable)
}

// decides reports whether somebody says yes to what a post shows, so all of it has to be there.
func decides(p channels.ChatPost) bool { return p.Kind == "approval" || p.Kind == "confirmation" }

// framed gives a box to what changes or asks for something, so it stands out from what people write.
func framed(p channels.ChatPost, list []component) message {
	switch p.Kind {
	case "card", "question", "approval", "confirmation":
		list = []component{{Type: container, Accent: severities[severity(p.State)].color, Components: list}}
	}
	return message{Flags: ofComponents, Components: list, file: p.File}
}

// simple is a post as text alone, which is cut if it's too long. There's no yes to press then. The
// links that don't get a button are in the text.
func simple(p channels.ChatPost, button func(string) bool) message {
	p.File = ""
	if p.Kind == "page" || p.Kind == "ack" {
		p.Buttons = slices.DeleteFunc(slices.Clone(p.Buttons), func(b channels.Button) bool { return b.URL == "" })
		return page(p, button)
	}
	note := ""
	if decides(p) {
		p.Buttons = slices.DeleteFunc(slices.Clone(p.Buttons), func(b channels.Button) bool { return b.URL == "" })
		note = "This can’t be checked here as a whole. Review it in the console."
	}
	p, links := spell(p, func(address string) bool { return !button(address) })
	body := fit(p.Plain(), longestDisplay, func(text string) string { return lines(escape(text), note, links) })
	return framed(p, append([]component{{Type: textDisplay, Content: body}}, rows(p.Buttons)...))
}

// fit cuts a text until all of a message has room for it.
func fit(text string, most int, whole func(string) string) string {
	if all := whole(text); channels.Characters(all) <= most {
		return all
	}
	letters := []rune(text)
	tooLong := sort.Search(len(letters), func(n int) bool { return channels.Characters(whole(string(letters[:n])+"…")) > most })
	return whole(string(letters[:max(tooLong-1, 0)]) + "…")
}

// cut is for what Discord shows as it is.
func cut(text string, most int) string {
	return fit(text, most, func(text string) string { return text })
}
