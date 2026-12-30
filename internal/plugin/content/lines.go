package content

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// Line is one thing that somebody agrees to. Firstline writes it. The most that a file adds to it is
// the name of a server and of a field.
type Line struct {
	About string `json:"about"`
	Text  string `json:"text"`
	Warn  bool   `json:"warn,omitempty" doc:"Most plugins don't need this, so think about it"`
}

func sorted[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }

func count(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func and(parts []string) string {
	if len(parts) < 2 {
		return strings.Join(parts, "")
	}
	return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
}

// fields names some of them the way the form does, so that a name isn't read as a word of the sentence.
func fields(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = domain.Quote(name)
	}
	return and(quoted)
}

// Lines works out what a file brings from what's in it, and never from what it says about itself.
func Lines(f *file.File) []Line {
	if f.Code == "" {
		cannot := "Run anything, read your settings, secrets or files, or act by itself."
		if len(f.Content.Monitors) > 0 { // one that's on asks by itself
			cannot = "Run anything, or read your settings, secrets or files."
		}
		return append(offers(f.Content), Line{About: "It can't", Text: cannot + " There's no code in it."})
	}
	lines := codeLines(f)
	last := lines[len(lines)-1]
	lines = lines[:len(lines)-1]
	if !f.Content.Empty() {
		for _, l := range offers(f.Content) {
			// These are about what somebody picks, and not about the code.
			if about, ok := beside[l.About]; ok {
				l.About = about
			}
			lines = append(lines, l)
		}
	}
	return append(lines, last)
}

var beside = map[string]string{"It offers": "It also offers", "It connects to": "Those connect to", "It uses": "Those use", "Your login": "Their login"}

// offers is about the items.
func offers(c file.Content) []Line {
	var adds []string
	for _, x := range []struct {
		n         int
		one, many string
	}{
		{len(c.Requests), "a named request", "named requests"},
		{len(c.Runbooks), "a runbook", "runbooks"},
		{len(c.CheckRules), "a check rule", "check rules"},
		{len(c.Monitors), "an app report", "app reports"},
		{len(c.ToolServers), "a connection to a tool server", "connections to tool servers"},
	} {
		if x.n > 0 {
			adds = append(adds, count(x.n, x.one, x.many))
		}
	}
	lines := []Line{{About: "It offers", Text: capital(and(adds)) + ". You pick what you want."}}

	hosts, entered := map[string]bool{}, map[string]bool{}
	reach := func(address string) {
		if host, field := file.Host(address); field != "" {
			entered[field] = true
		} else {
			hosts[host] = true
		}
	}
	classes := map[domain.ToolClass]int{}
	for _, r := range c.Requests {
		reach(r.URL)
		classes[r.Class]++
	}
	for _, s := range c.ToolServers {
		reach(s.URL)
	}
	var places []string
	switch len(entered) {
	case 0:
	case 1:
		places = append(places, "the address you enter")
	default:
		places = append(places, "the addresses you enter for "+fields(sorted(entered)))
	}
	places = append(places, sorted(hosts)...)
	if len(places) == 0 {
		lines = append(lines, Line{About: "It connects to", Text: "Nothing."})
	} else {
		lines = append(lines, Line{About: "It connects to", Text: capital(and(places)) + ", and nothing else."})
	}

	texts, secrets := []string{}, []string{}
	for _, field := range c.Fields {
		switch field.Type {
		case file.FieldText:
			texts = append(texts, field.Name)
		case file.FieldSecret:
			secrets = append(secrets, field.Name)
		}
	}
	if len(texts) > 0 {
		lines = append(lines, Line{About: "It uses", Text: "What you enter for " + fields(texts) + ". It becomes a part of what you add, so it's no place for a password."})
	}
	if len(secrets) > 0 {
		text := "What you enter or choose for " + fields(secrets) + " is kept as a secret. The requests send it only to their own address, and one that you choose keeps what it's allowed elsewhere. " +
			"A request can use that login for whatever the login allows"
		if classes[domain.ClassOperate]+classes[domain.ClassWrite] == 0 {
			text += ", so use one that can only read"
		}
		lines = append(lines, Line{About: "Your login", Text: text + "."})
	}
	if n := len(c.Requests); n > 0 {
		var says []string
		for _, x := range []struct {
			class     domain.ToolClass
			one, many string
		}{{domain.ClassRead, "1 only reads", "only read"}, {domain.ClassOperate, "1 operates something", "operate something"}, {domain.ClassWrite, "1 changes something", "change something"}} {
			if n := classes[x.class]; n > 0 {
				says = append(says, count(n, x.one, x.many))
			}
		}
		lines = append(lines, Line{About: "Requests", Text: "Each asks for approval every time, until you change that. According to the plugin, " + and(says) + "."})
	}
	if len(c.Monitors) > 0 {
		lines = append(lines, Line{About: "App reports", Text: "They start turned off. Once you turn one on, it sends its request on a schedule without asking."})
	}
	if len(c.Runbooks) > 0 {
		lines = append(lines, Line{About: "Runbooks", Text: "A runbook tells the responder what to do. These are drafts that it can't see, until somebody has read them and takes them over."})
	}
	if len(c.CheckRules) > 0 {
		lines = append(lines, Line{About: "Check rules", Text: "They count at once, after the rules you have. You see which checks each one is for."})
	}
	if len(c.ToolServers) > 0 {
		lines = append(lines, Line{About: "Tool servers", Text: "They're switched off and have no login. You decide what their tools may do."})
	}
	return lines
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Digest is how the lines that somebody saw are told from any others.
func Digest(lines []Line) string {
	raw, _ := json.Marshal(lines)
	return id.Hash(string(raw))
}

// Compare orders items like a file does.
func Compare(a, b Key) int {
	kinds := []string{Request, Runbook, CheckRule, ToolServer, Monitor}
	return cmp.Or(cmp.Compare(slices.Index(kinds, a.Kind), slices.Index(kinds, b.Kind)), cmp.Compare(a.Name, b.Name))
}
