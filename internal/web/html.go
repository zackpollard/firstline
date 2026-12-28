package web

import (
	"io"
	"iter"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	// fewLetters is so little text that a page looks empty, such as "Loading".
	fewLetters = 200
	// mostWritten stops a page that grows while it's written out, such as one with a long address
	// for every letter.
	mostWritten = 32 << 20
)

// document is what a page of HTML says.
type document struct {
	title, text string
	drawn       bool // scripts draw the page, and there's almost nothing without them
	cut         bool // it got too long to write out
}

// parseTime is for a page of any size. The parser looks through all open elements for each new one,
// and a page can be made to have hundreds of them open all the time.
const parseTime = 10 * time.Second

// hurried is a page that ends when its time is up.
type hurried struct {
	io.Reader
	until time.Time
	late  bool
}

func (h *hurried) Read(p []byte) (int, error) {
	if h.late = time.Now().After(h.until); h.late {
		return 0, io.EOF
	}
	return h.Reader.Read(p)
}

// readable turns HTML into text with the marks of Markdown, and takes about as long as it's given.
func readable(source string, address *url.URL, limit time.Duration) (document, error) {
	page := &hurried{Reader: strings.NewReader(source), until: time.Now().Add(limit)}
	root, err := html.Parse(page)
	if err != nil {
		return document{}, err
	}
	w := writer{base: address, here: address.String()}
	w.node(root)
	w.demand(0)
	d := document{title: w.title, text: w.out.String(), cut: w.full() || page.late}
	d.drawn = w.scripts && len(d.text) < fewLetters
	return d, nil
}

// writer writes out a page, from its first element to its last.
type writer struct {
	title      string // the title or first visible heading
	scripts    bool
	base       *url.URL
	here       string // the page's own address, for links to a place on it
	out        strings.Builder
	line       []byte // the paragraph so far
	gap        int    // line breaks before the next paragraph
	marks      []mark
	lists      []int // the last number in each list around this, or -1 without numbers
	flat, part int   // above 0 in what stays on one line, and in an article or another part of the page
	written    int
}

// mark goes before the lines of a list's item or a quotation.
type mark struct {
	first, rest string
	used        bool
}

func (w *writer) full() bool { return w.written > mostWritten }

func (w *writer) children(n *html.Node) {
	for c := range n.ChildNodes() {
		w.node(c)
	}
}

func (w *writer) node(n *html.Node) {
	switch {
	case w.full():
		return
	case n.Type == html.TextNode:
		w.words(n.Data)
		return
	case n.Type == html.DocumentNode:
		w.children(n)
		return
	case n.Type != html.ElementNode:
		return
	}
	role := strings.ToLower(strings.TrimSpace(attr(n, "role")))
	if hidden(n) {
		if role == "tabpanel" {
			w.paragraph("[A closed tab is left out here.]", 1)
		}
		return
	}
	switch role {
	case "navigation", "banner", "contentinfo", "search", "menu", "menubar", "dialog", "alertdialog":
		return
	}
	switch n.DataAtom {
	case atom.Head:
		for c := range n.ChildNodes() {
			if hidden(c) {
				continue
			}
			switch c.DataAtom {
			case atom.Title:
				if w.title == "" {
					w.title = oneLine(textOf(c))
				}
			case atom.Base:
				if to, err := w.base.Parse(strings.TrimSpace(attr(c, "href"))); w.base.String() == w.here && err == nil && isWeb(to) && len(to.String()) <= MaxAddress {
					w.base = to
				}
			case atom.Script:
				w.scripts = true
			}
		}
	case atom.Script:
		w.scripts = true
	case atom.Title, atom.Nav, atom.Style, atom.Noscript, atom.Template, atom.Svg, atom.Canvas, atom.Object,
		atom.Audio, atom.Video, atom.Select, atom.Datalist, atom.Textarea:
	case atom.Header, atom.Footer:
		// Those of an article belong to it. Those of the site are the same on every page.
		if w.part > 0 {
			w.block(n, 2)
		}
	case atom.Button:
		// A heading that folds has its words in one.
		if w.flat > 0 {
			w.children(n)
		}
	case atom.Article, atom.Main, atom.Section, atom.Aside:
		w.part++
		w.block(n, 2)
		w.part--
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		if text := strings.TrimSpace(w.inline(n)); text != "" {
			if w.title == "" {
				w.title = text
			}
			w.paragraph(strings.Repeat("#", int(n.Data[1]-'0'))+" "+text, 2)
		}
	case atom.P, atom.Figure, atom.Details, atom.Fieldset, atom.Form, atom.Address:
		w.block(n, 2)
	case atom.Div, atom.Dt, atom.Summary, atom.Figcaption, atom.Legend, atom.Caption, atom.Center, atom.Tr, atom.Th:
		w.block(n, 1)
	case atom.Td:
		if !lineNumbers(n) {
			w.block(n, 1)
		}
	case atom.Ul, atom.Ol, atom.Menu, atom.Dl:
		w.list(n)
	case atom.Li:
		w.item(n)
	case atom.Dd:
		w.marked(n, "  ", "  ")
	case atom.Blockquote:
		w.demand(2)
		w.marked(n, "> ", "> ")
		w.demand(2)
	case atom.Hr:
		w.paragraph("---", 2)
	case atom.Br:
		if w.flat > 0 {
			w.space()
		} else {
			w.add("\n")
		}
	case atom.Pre:
		w.pre(n)
	case atom.Table:
		w.table(n)
	case atom.A:
		w.link(n)
	case atom.Iframe, atom.Frame:
		if to := w.absolute(attr(n, "src")); to != "" {
			w.paragraph("[frame]("+to+")", 1)
		}
	case atom.Img:
		if alt := oneLine(attr(n, "alt")); alt != "" {
			w.add("[image: " + short(alt, 200) + "]")
		}
	case atom.Code, atom.Tt, atom.Samp:
		if has(n, atom.A, atom.Pre) {
			w.children(n) // the links and lines are worth more than the marks
		} else if code := w.inline(n); strings.Contains(code, "`") {
			w.wrapped("", code, "")
		} else {
			w.wrapped("`", code, "`")
		}
	case atom.Del, atom.S, atom.Strike:
		w.wrapped("~~", w.inline(n), "~~")
	case atom.Sup:
		w.wrapped("^", w.inline(n), "") // or 10 to the power of 6 is 106
	case atom.Q:
		w.wrapped(`"`, w.inline(n), `"`)
	default:
		w.children(n)
	}
}

// add puts text at the end of the paragraph.
func (w *writer) add(s string) {
	w.line = append(w.line, s...)
	w.written += len(s)
}

// space adds one unless there is one, as a browser does.
func (w *writer) space() {
	if n := len(w.line); n > 0 && w.line[n-1] != ' ' && w.line[n-1] != '\n' {
		w.add(" ")
	}
}

func (w *writer) words(s string) {
	for _, r := range s {
		if unicode.IsSpace(r) {
			w.space()
		} else if !unseen(r) {
			w.add(string(r))
		}
	}
}

// inline returns what an element says on one line, without adding it to the paragraph.
func (w *writer) inline(n *html.Node) string {
	from := len(w.line)
	w.flat++
	w.children(n)
	w.flat--
	text := string(w.line[from:])
	w.line = w.line[:from]
	return text
}

// wrapped adds text with a mark on both sides, and leaves the space around it outside.
func (w *writer) wrapped(before, text, after string) {
	inner := strings.TrimSpace(text)
	if text != "" && text[0] == ' ' {
		w.space()
	}
	if inner != "" {
		w.add(before + inner + after)
	}
	if strings.HasSuffix(text, " ") {
		w.space()
	}
}

// demand ends the paragraph, and wants that many line breaks before the next.
func (w *writer) demand(gap int) {
	if w.flat > 0 {
		w.space()
		return
	}
	w.write(strings.TrimSpace(string(w.line)), true)
	w.line = w.line[:0]
	if n := len(w.marks); n == 0 || w.marks[n-1].used { // an item starts right after its mark
		w.gap = max(w.gap, gap)
	}
}

func (w *writer) block(n *html.Node, gap int) {
	w.demand(gap)
	w.children(n)
	w.demand(gap)
}

func (w *writer) paragraph(text string, gap int) {
	w.demand(gap)
	w.add(text)
	w.demand(gap)
}

// write puts a paragraph on the page. Code goes to the start of the line in a list too, so that
// it's exactly as it was.
func (w *writer) write(text string, marked bool) {
	if text == "" {
		return
	}
	if w.out.Len() > 0 {
		w.out.WriteString(strings.Repeat("\n", max(1, w.gap)))
	}
	w.gap = 0
	first := slices.ContainsFunc(w.marks, func(m mark) bool { return !m.used })
	prefix := w.prefix()
	if !marked {
		if prefix = strings.TrimRight(prefix, " "); first && prefix != "" {
			w.out.WriteString(prefix + "\n")
		}
		w.out.WriteString(text)
		w.written += len(prefix) + len(text)
		return
	}
	for i, line := range strings.Split(text, "\n") {
		if i > 0 {
			prefix = w.prefix()
			w.out.WriteByte('\n')
		}
		w.out.WriteString(prefix + line)
		if w.written += len(prefix) + len(line) + 1; w.full() {
			return
		}
	}
}

func (w *writer) prefix() string {
	var b strings.Builder
	for i, m := range w.marks {
		if m.used {
			b.WriteString(m.rest)
		} else {
			b.WriteString(m.first)
			w.marks[i].used = true
		}
	}
	return b.String()
}

func (w *writer) marked(n *html.Node, first, rest string) {
	w.demand(1)
	if w.flat > 0 {
		w.add(strings.TrimLeft(first, "> "))
		w.children(n)
		w.space()
		return
	}
	w.marks = append(w.marks, mark{first: first, rest: rest})
	w.children(n)
	w.demand(1)
	w.marks = w.marks[:len(w.marks)-1]
	w.gap = max(w.gap, 1)
}

func (w *writer) list(n *html.Node) {
	number := -1
	if n.DataAtom == atom.Ol {
		number = 0
		if start, err := strconv.Atoi(attr(n, "start")); err == nil && start > 0 {
			number = start - 1
		}
	}
	gap := 2
	if len(w.lists) > 0 {
		gap = 1
	}
	w.lists = append(w.lists, number)
	w.block(n, gap)
	w.lists = w.lists[:len(w.lists)-1]
}

func (w *writer) item(n *html.Node) {
	first := "- "
	if i := len(w.lists) - 1; i >= 0 && w.lists[i] >= 0 {
		w.lists[i]++
		if value, err := strconv.Atoi(attr(n, "value")); err == nil && value > 0 {
			w.lists[i] = value
		}
		first = strconv.Itoa(w.lists[i]) + ". "
	}
	w.marked(n, first, strings.Repeat(" ", len(first)))
}

func (w *writer) link(n *html.Node) {
	to := w.absolute(attr(n, "href"))
	if w.flat == 0 && has(n, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.P, atom.Div, atom.Ul, atom.Ol, atom.Table, atom.Pre) {
		w.block(n, 1)
		if to != "" {
			w.paragraph("("+to+")", 1)
		}
		return
	}
	text := w.inline(n)
	switch name := strings.TrimSpace(text); {
	case to == "" && (name == "#" || name == "¶" || name == "§"): // it copies the address of a heading
	case to == "" || name == to:
		w.wrapped("", text, "")
	case name == "":
		if name = oneLine(attr(n, "aria-label")); name != "" {
			w.wrapped("[", name, "]("+to+")")
		}
	default:
		w.wrapped("[", text, "]("+to+")")
	}
}

// absolute returns where a link leads, or nothing when that isn't another page that can be read.
func (w *writer) absolute(link string) string {
	to, err := w.base.Parse(strings.TrimSpace(link))
	if err != nil || link == "" || !isWeb(to) {
		return ""
	}
	address := to.String()
	if page, place, _ := strings.Cut(address, "#"); len(address) > MaxAddress || place != "" && page == w.here {
		return ""
	}
	return address
}

func isWeb(u *url.URL) bool { return (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" }

// pre writes code exactly as it is, between lines that can't be part of it.
func (w *writer) pre(n *html.Node) {
	var b strings.Builder
	verbatim(&b, n)
	code := strings.TrimSuffix(b.String(), "\n")
	if strings.TrimSpace(code) == "" {
		return
	}
	longest, run := 0, 0
	for i := range len(code) {
		if run++; code[i] != '`' {
			run = 0
		}
		longest = max(longest, run)
	}
	if w.flat > 0 {
		if strings.Contains(code, "\n") {
			w.words(" " + code + " ")
			return
		}
		mark, pad := strings.Repeat("`", longest+1), ""
		if longest > 0 {
			pad = " "
		}
		w.space()
		w.add(mark + pad + code + pad + mark)
		w.space()
		return
	}
	fence := strings.Repeat("`", max(3, longest+1))
	w.demand(2)
	w.write(fence+language(n)+"\n"+code+"\n"+fence, false)
	w.demand(2)
}

func verbatim(b *strings.Builder, n *html.Node) {
	newLine := func() {
		if s := b.String(); s != "" && s[len(s)-1] != '\n' {
			b.WriteByte('\n')
		}
	}
	for c := range n.ChildNodes() {
		if c.Type == html.TextNode {
			b.WriteString(Clean(c.Data))
		}
		if c.Type != html.ElementNode || hidden(c) || lineNumbers(c) {
			continue
		}
		switch c.DataAtom {
		case atom.Script, atom.Noscript, atom.Style, atom.Button, atom.Svg, atom.Template:
		case atom.Br:
			b.WriteByte('\n')
		case atom.Div, atom.P, atom.Li, atom.Tr: // each line is one
			newLine()
			verbatim(b, c)
			newLine()
		default:
			verbatim(b, c)
		}
	}
}

var languageName = regexp.MustCompile(`^[A-Za-z0-9#+.-]{1,20}$`)

// language is what highlighters say about code, on the block or right around it.
func language(n *html.Node) string {
	for _, n := range []*html.Node{n, n.FirstChild, n.Parent} {
		if n == nil {
			continue
		}
		for class := range strings.FieldsSeq(attr(n, "class")) {
			name, ok := strings.CutPrefix(class, "language-")
			if !ok {
				name, ok = strings.CutPrefix(class, "lang-")
			}
			if ok && languageName.MatchString(name) {
				return name
			}
		}
	}
	return ""
}

func (w *writer) table(n *html.Node) {
	var rows []*html.Node
	for c := range n.ChildNodes() {
		switch c.DataAtom {
		case atom.Tr:
			rows = append(rows, c)
		case atom.Thead, atom.Tbody, atom.Tfoot:
			for r := range c.ChildNodes() {
				if r.DataAtom == atom.Tr && !hidden(c) {
					rows = append(rows, r)
				}
			}
		}
	}
	if w.flat > 0 || holdsMore(n, rows) {
		w.block(n, 2)
		return
	}
	w.demand(2)
	for c := range n.ChildNodes() {
		if c.DataAtom == atom.Caption {
			w.node(c)
		}
	}
	var reach []int // how many more rows a cell from further up goes on for, by column
	for i, row := range rows {
		if hidden(row) {
			continue
		}
		var cells []string
		heads, column := 0, 0
		covered := func() {
			for ; column < len(reach) && reach[column] > 0; column++ {
				reach[column]--
				cells = append(cells, "")
			}
		}
		for cell := range row.ChildNodes() {
			if cell.DataAtom != atom.Td && cell.DataAtom != atom.Th || hidden(cell) {
				continue
			}
			if cell.DataAtom == atom.Th {
				heads++
			}
			covered()
			text := strings.TrimSpace(w.inline(cell))
			for range span(cell, "colspan") {
				cells = append(cells, text)
				text = ""
				if column == len(reach) {
					reach = append(reach, 0)
				}
				reach[column] = span(cell, "rowspan") - 1
				column++
			}
		}
		covered()
		if strings.Join(cells, "") == "" {
			continue
		}
		w.paragraph("| "+strings.Join(cells, " | ")+" |", 1)
		if i == 0 && (row.Parent.DataAtom == atom.Thead || heads > 1) {
			w.paragraph("|"+strings.Repeat(" --- |", len(cells)), 1)
		}
		if w.full() {
			return
		}
	}
	w.demand(2)
}

// holdsMore reports whether a table is there for the layout, or has more in a cell than a line.
func holdsMore(table *html.Node, rows []*html.Node) bool {
	if role := attr(table, "role"); role == "presentation" || role == "none" {
		return true
	}
	for n := range elements(table) {
		switch n.DataAtom {
		case atom.Table, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			if n != table {
				return true
			}
		case atom.Pre:
			if strings.Contains(strings.TrimSpace(textOf(n)), "\n") || has(n, atom.Br, atom.Div) {
				return true
			}
		}
	}
	return !slices.ContainsFunc(rows, func(row *html.Node) bool {
		cells := 0
		for c := range row.ChildNodes() {
			if c.DataAtom == atom.Td || c.DataAtom == atom.Th {
				cells++
			}
		}
		return cells > 1
	})
}

func span(cell *html.Node, name string) int {
	n, err := strconv.Atoi(attr(cell, name))
	if err != nil {
		return 1
	}
	return min(max(n, 1), 100)
}

// hidden is about what a page itself marks as such. A style sheet can hide more.
func hidden(n *html.Node) bool {
	for _, a := range n.Attr {
		switch a.Key {
		case "hidden":
			return true
		case "aria-hidden":
			if strings.EqualFold(strings.TrimSpace(a.Val), "true") {
				return true
			}
		case "style":
			for rule := range strings.SplitSeq(strings.ToLower(a.Val), ";") {
				name, value, _ := strings.Cut(rule, ":")
				value, _, _ = strings.Cut(value, "!")
				switch strings.TrimSpace(name) + ":" + strings.TrimSpace(value) {
				case "display:none", "visibility:hidden", "opacity:0", "font-size:0", "font-size:0px":
					return true
				}
			}
		case "class":
			for class := range strings.FieldsSeq(a.Val) {
				if class == "sr-only" || class == "visually-hidden" {
					return true
				}
			}
		}
	}
	return n.DataAtom == atom.Dialog && !slices.ContainsFunc(n.Attr, func(a html.Attribute) bool { return a.Key == "open" })
}

// lineNumbers is what highlighters put beside code. Copied with it, a command is another one.
func lineNumbers(n *html.Node) bool {
	for class := range strings.FieldsSeq(attr(n, "class")) {
		switch class {
		case "linenos", "lineno", "linenumber", "gutter", "rouge-gutter", "ln", "lnt", "hljs-ln-numbers", "react-syntax-highlighter-line-number":
			return true
		}
	}
	return false
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name && a.Namespace == "" {
			return a.Val
		}
	}
	return ""
}

// elements goes through those of HTML itself. A drawing has a title of its own, too.
func elements(n *html.Node) iter.Seq[*html.Node] {
	return func(yield func(*html.Node) bool) {
		for d := range n.Descendants() {
			if d.Type == html.ElementNode && d.Namespace == "" && !yield(d) {
				return
			}
		}
	}
}

func has(n *html.Node, any ...atom.Atom) bool {
	for d := range elements(n) {
		if slices.Contains(any, d.DataAtom) {
			return true
		}
	}
	return false
}

func textOf(n *html.Node) string {
	var b strings.Builder
	for d := range n.Descendants() {
		if d.Type == html.TextNode {
			b.WriteString(d.Data)
		}
	}
	return b.String()
}
