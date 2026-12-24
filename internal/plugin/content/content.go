// Package content turns what a plugin's file offers into requests, runbooks, check rules and tool
// servers, and says what somebody agrees to when they add them.
package content

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/mcp"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/version"
)

// The kinds of items. The database and the API use the same words.
const (
	Request    = "request"
	Runbook    = "runbook"
	CheckRule  = "checkRule"
	ToolServer = "toolServer"
)

// Key names an item of a file.
type Key struct {
	Kind string `json:"kind" enum:"request,runbook,checkRule,toolServer"`
	Name string `json:"name"`
}

// Item is something that somebody can pick, written out for them.
type Item struct {
	Key
	Title   string   `json:"title"`
	Preview string   `json:"preview" doc:"What's in it, as plain text"`
	Notes   []string `json:"notes" doc:"What to look at before adding it"`
	Fields  []string `json:"fields" doc:"The fields it needs"`
	// Sum changes when the item does.
	Sum string `json:"-"`
}

// Read reads a file, and tries each of its items the way it would be saved.
func Read(raw []byte) (*file.File, error) {
	f, err := file.Read(raw, version.Version)
	if err != nil {
		return nil, err
	}
	if p := check(f.Content); len(p) > 0 {
		return nil, p
	}
	return f, nil
}

func check(c file.Content) file.Problems {
	var p file.Problems
	add := func(list string, i int, err error) {
		if err != nil {
			p = append(p, fmt.Sprintf("content.%s[%d]: %v", list, i, err))
		}
	}
	try := file.Filling{Values: map[string]string{}, Secrets: map[string]string{}}
	for _, f := range c.Fields {
		switch f.Type {
		case file.FieldURL:
			try.Values[f.Name] = "https://example.invalid"
		case file.FieldText:
			try.Values[f.Name] = "text"
		case file.FieldSecret:
			try.Secrets[f.Name] = f.Name
		}
	}
	for i, r := range c.Requests {
		filled, err := try.Request(r)
		if err == nil {
			_, err = Alone(ToRequest(filled)).Spec(ToRequest(filled))
		}
		add("requests", i, err)
	}
	for i, s := range c.ToolServers {
		filled, err := try.ToolServer(s)
		if err == nil {
			err = mcp.Valid(ToServer(filled, true))
		}
		add("toolServers", i, err)
	}
	return p
}

// Alone is a catalog in which a request may have every secret that it names.
func Alone(r requests.Request) requests.Settings {
	var v requests.Settings
	u, err := url.Parse(r.URL)
	if err != nil {
		return v
	}
	for _, value := range append([]string{string(r.Body)}, mapValues(r.Headers)...) {
		for rest := value; ; {
			_, after, found := strings.Cut(rest, "{{secret.")
			name, tail, closed := strings.Cut(after, "}}")
			if !found || !closed {
				break
			}
			v.Secrets = append(v.Secrets, requests.RequestSecret{Name: name, Hosts: []string{u.Host}})
			rest = tail
		}
	}
	return v
}

func mapValues(m map[string]string) []string {
	var values []string
	for _, v := range m {
		values = append(values, v)
	}
	return values
}

// ToRequest always asks.
func ToRequest(r file.Request) requests.Request {
	out := requests.Request{
		Name: r.Name, Description: r.Description, Method: r.Method, URL: r.URL, Headers: r.Headers,
		Body: requests.Body(r.Body), Class: r.Class, Ask: "always",
		Answer: requests.Answer{Text: r.Answer.Text, Limit: r.Answer.Limit},
	}
	for _, f := range r.Answer.Fields {
		out.Answer.Fields = append(out.Answer.Fields, requests.AnswerField{Name: f.Name, Path: f.Path})
	}
	for name, a := range r.Args {
		if out.Args == nil {
			out.Args = map[string]requests.Argument{}
		}
		out.Args[name] = requests.Argument{Description: a.Description, Values: a.Values, Pattern: a.Pattern}
	}
	return out
}

// ToRunbook is a draft, because a runbook is an instruction to the responder.
func ToRunbook(r file.Runbook) domain.Runbook {
	return domain.Runbook{Slug: r.Slug, Title: r.Title, Body: r.Body, Checks: append([]string{}, r.Checks...), Components: []string{}, Draft: true}
}

func ToRule(r file.CheckRule) domain.CheckRule {
	return domain.CheckRule{MatchName: r.MatchName, MatchLabels: r.MatchLabels, Impact: r.Impact, GraceSeconds: r.GraceSeconds}
}

// ToServer is switched off. What its tools may do is only taken from the file if the installer
// says so. Otherwise each of them asks.
func ToServer(s file.ToolServer, suggested bool) domain.MCPServer {
	out := domain.MCPServer{Slug: s.Slug, Name: s.Name, URL: s.URL, Class: domain.ClassDangerous, ReadTools: []string{}}
	if suggested && s.Class != "" {
		out.Class = s.Class
	}
	if suggested {
		out.ReadTools = append([]string{}, s.ReadTools...)
	}
	return out
}

// Sum covers the parts of a saved item that come from the file. Where a request is sent from, which
// component a rule is for and what a server's tools may do are the installer's, so changing those
// doesn't make an item theirs.
func Sum(item any) string {
	switch v := item.(type) {
	case requests.Request:
		v.Ask, v.Runner = "", ""
		item = v
	case domain.Runbook:
		item = []any{v.Slug, v.Title, v.Body, append([]string{}, v.Checks...)}
	case domain.CheckRule:
		labels := v.MatchLabels
		if len(labels) == 0 {
			labels = nil
		}
		item = []any{v.MatchName, labels, v.Impact, v.GraceSeconds, v.Muted}
	case domain.MCPServer:
		item = []any{v.Slug, v.Name, v.URL}
	}
	raw, _ := json.Marshal(item) // none of these has anything that JSON can't hold
	return id.Hash(string(raw))
}

// Items lists everything in a file.
func Items(f *file.File) []Item {
	c := f.Content
	items := []Item{}
	for _, r := range c.Requests {
		items = append(items, Item{Key: Key{Request, r.Name}, Title: r.Description, Preview: previewRequest(r), Notes: notesRequest(r), Fields: c.RequestFields(r), Sum: Sum(r)})
	}
	for _, r := range c.Runbooks {
		preview := r.Body
		if len(r.Checks) > 0 {
			preview = "For checks named " + strings.Join(r.Checks, ", ") + "\n\n" + preview
		}
		items = append(items, Item{Key: Key{Runbook, r.Slug}, Title: r.Title, Preview: preview, Notes: []string{}, Fields: c.RunbookFields(r), Sum: Sum(r)})
	}
	for _, r := range c.CheckRules {
		items = append(items, Item{Key: Key{CheckRule, r.Name}, Title: matching(r), Preview: matching(r) + "\n" + deciding(r), Notes: notesRule(r), Fields: []string{}, Sum: Sum(r)})
	}
	for _, s := range c.ToolServers {
		items = append(items, Item{Key: Key{ToolServer, s.Slug}, Title: s.Name, Preview: previewServer(s), Notes: []string{}, Fields: c.ToolServerFields(s), Sum: Sum(s)})
	}
	return items
}

func previewRequest(r file.Request) string {
	lines := []string{r.Method + " " + r.URL}
	for _, name := range sorted(r.Headers) {
		lines = append(lines, "Header "+name+": "+r.Headers[name])
	}
	if len(r.Body) > 0 {
		lines = append(lines, "Body: "+string(r.Body))
	}
	for _, name := range sorted(r.Args) {
		a := r.Args[name]
		allowed := "matches " + a.Pattern
		if a.Pattern == "" {
			allowed = "one of " + strings.Join(a.Values, ", ")
		}
		lines = append(lines, "The responder fills in "+name+": "+a.Description+" ("+allowed+")")
	}
	switch {
	case r.Answer.Text:
		lines = append(lines, "Returns up to 4 KiB of the answer's text")
	case len(r.Answer.Fields) > 0:
		var fields []string
		for _, f := range r.Answer.Fields {
			fields = append(fields, f.Name+" ("+f.Path+")")
		}
		lines = append(lines, "Returns "+strings.Join(fields, ", ")+" of the answer")
	default:
		lines = append(lines, "Returns the status only")
	}
	return strings.Join(lines, "\n")
}

func notesRequest(r file.Request) []string {
	notes := []string{}
	if r.Class == domain.ClassRead && !slices.Contains([]string{"GET", "HEAD"}, r.Method) {
		notes = append(notes, "The plugin says that this only reads, but it's sent with "+r.Method+". Check that before you let it run without asking.")
	}
	return notes
}

func matching(r file.CheckRule) string {
	var says []string
	if r.MatchName != "" {
		says = append(says, "named "+r.MatchName)
	}
	for _, label := range sorted(r.MatchLabels) {
		says = append(says, "with "+label+"="+r.MatchLabels[label])
	}
	return "Checks " + strings.Join(says, " and ")
}

func deciding(r file.CheckRule) string {
	var says []string
	if r.Impact != nil {
		says = append(says, map[domain.Impact]string{
			domain.ImpactNone: "The component stays up when one fails", domain.ImpactDegraded: "The component is degraded when one fails", domain.ImpactOutage: "The component is down when one fails",
		}[*r.Impact])
	}
	if r.GraceSeconds != nil {
		says = append(says, fmt.Sprintf("A failure counts after %d seconds", *r.GraceSeconds))
	}
	return strings.Join(says, "\n")
}

func notesRule(r file.CheckRule) []string {
	notes := []string{}
	if r.Impact != nil && *r.Impact == domain.ImpactNone {
		notes = append(notes, "Checks that follow this rule can't take a component down any more.")
	}
	if r.GraceSeconds != nil && *r.GraceSeconds > 900 {
		notes = append(notes, fmt.Sprintf("You'd hear of a failure %d minutes later.", *r.GraceSeconds/60))
	}
	return notes
}

func previewServer(s file.ToolServer) string {
	lines := []string{s.URL}
	if s.Class != "" {
		lines = append(lines, "The plugin suggests for its tools: "+string(s.Class))
	}
	if len(s.ReadTools) > 0 {
		lines = append(lines, "It says that these only read: "+strings.Join(s.ReadTools, ", "))
	}
	return strings.Join(lines, "\n")
}
