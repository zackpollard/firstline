// Package content turns what a plugin's file offers into requests, runbooks, check rules,
// tool servers and monitors, and says what somebody agrees to when they add them.
package content

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/monitor"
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
	Monitor    = "monitor"
)

// Key names an item of a file.
type Key struct {
	Kind string `json:"kind" enum:"request,runbook,checkRule,toolServer,monitor"`
	Name string `json:"name"`
}

// Item is something that somebody can pick, written out for them.
type Item struct {
	Key
	Request string   `json:"request,omitempty" doc:"The request in this file that the monitor needs"`
	Title   string   `json:"title"`
	Preview string   `json:"preview" doc:"What's in it, as plain text"`
	Notes   []string `json:"notes" doc:"What to look at before adding it"`
	Fields  []string `json:"fields" doc:"The fields it needs"`
	Goes    string   `json:"goes" doc:"Where a request or a tool server is: a host, or the name of a url field as ${name}. Otherwise empty"`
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

// Check tries each item of a file the way it would be saved.
func Check(f *file.File) error {
	if p := check(f.Content); len(p) > 0 {
		return p
	}
	return nil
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
	for i, m := range c.Monitors {
		v := ToMonitor(try.Monitor(m))
		add("monitors", i, monitor.Validate(&v))
	}
	for i, s := range c.ToolServers {
		filled, err := try.ToolServer(s)
		if err == nil {
			err = ToServer(filled, true).Validate()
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
// says so. Otherwise each of them counts as dangerous, and the policy decides about those.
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
	case file.Request:
		v.Answer.Limit = most(v.Answer.Limit)
		item = v
	case requests.Request:
		v.Ask, v.Runner, v.Answer.Limit = "", "", most(v.Answer.Limit)
		item = v
	case domain.Runbook:
		item = []any{v.Slug, v.Title, v.Body, append([]string{}, v.Checks...)}
	case domain.CheckRule:
		labels := v.MatchLabels
		if len(labels) == 0 {
			labels = nil
		}
		item = []any{v.MatchName, labels, v.Impact, v.GraceSeconds, v.Muted}
	case domain.Monitor:
		item = fromMonitor(v)
	case domain.MCPServer:
		item = []any{v.Slug, v.Name, v.URL}
	}
	raw, _ := json.Marshal(item) // none of these has anything that JSON can't hold
	return id.Hash(string(raw))
}

// most is how many items come back for a field. Writing the usual number down changes nothing.
func most(limit int) int { return requests.Answer{Limit: limit}.Most() }

// Items lists everything in a file.
func Items(f *file.File) []Item {
	c := f.Content
	items := []Item{}
	for _, r := range c.Requests {
		items = append(items, Item{Key: Key{Request, r.Name}, Title: r.Description, Preview: previewRequest(r), Notes: notesRequest(r), Fields: c.RequestFields(r), Goes: goes(r.URL), Sum: Sum(r)})
	}
	for _, r := range c.Runbooks {
		items = append(items, Item{Key: Key{Runbook, r.Slug}, Title: r.Title, Preview: previewRunbook(r.Checks, r.Body), Notes: []string{}, Fields: c.RunbookFields(r), Sum: Sum(r)})
	}
	for _, r := range c.CheckRules {
		items = append(items, Item{Key: Key{CheckRule, r.Name}, Title: Matching(r.MatchName, r.MatchLabels), Preview: deciding(r), Notes: notesRule(r), Fields: []string{}, Sum: Sum(r)})
	}
	for _, s := range c.ToolServers {
		items = append(items, Item{Key: Key{ToolServer, s.Slug}, Title: s.Name, Preview: previewServer(s), Notes: []string{}, Fields: c.ToolServerFields(s), Goes: goes(s.URL), Sum: Sum(s)})
	}
	for _, m := range c.Monitors {
		items = append(items, Item{Key: Key{Monitor, m.Name}, Title: m.Name, Request: m.Request, Preview: previewMonitor(m), Notes: []string{}, Fields: c.MonitorFields(m), Sum: Sum(m)})
	}
	return items
}

func goes(address string) string {
	host, field := file.Host(address)
	if field != "" {
		return "${" + field + "}"
	}
	return host
}

// says is the class of a request, which policy goes by once it may run without asking.
var says = map[domain.ToolClass]string{
	domain.ClassRead:    "The plugin says that it only reads",
	domain.ClassOperate: "The plugin says that it operates something",
	domain.ClassWrite:   "The plugin says that it changes something",
}

func previewRequest(r file.Request) string { return sends(r) + "\n" + says[r.Class] }

// Now writes out a copy that somebody changed, the way Items does it for the file.
func Now(item any) string {
	switch v := item.(type) {
	case requests.Request:
		r := file.Request{Method: v.Method, URL: v.URL, Headers: v.Headers, Body: json.RawMessage(v.Body), Args: map[string]file.Argument{}, Answer: file.Answer{Text: v.Answer.Text, Limit: v.Answer.Limit}}
		for name, a := range v.Args {
			r.Args[name] = file.Argument(a)
		}
		for _, f := range v.Answer.Fields {
			r.Answer.Fields = append(r.Answer.Fields, file.AnswerField(f))
		}
		return v.Description + "\n" + sends(r) + "\nIts class is " + string(v.Class)
	case domain.Runbook:
		return v.Title + "\n" + previewRunbook(v.Checks, v.Body)
	case domain.CheckRule:
		what := deciding(file.CheckRule{Impact: v.Impact, GraceSeconds: v.GraceSeconds})
		if v.Muted {
			what = strings.TrimSpace(what + "\nIt's muted, so nobody hears of a failure")
		}
		return Matching(v.MatchName, v.MatchLabels) + "\n" + what
	case domain.Monitor:
		return v.Name + "\n" + previewMonitor(fromMonitor(v))
	case domain.MCPServer:
		return v.Name + "\n" + v.URL
	}
	return ""
}

func previewRunbook(checks []string, body string) string {
	if len(checks) > 0 {
		return "For checks named " + strings.Join(checks, ", ") + "\n\n" + body
	}
	return body
}

func sends(r file.Request) string {
	lines := []string{r.Method + " " + r.URL}
	for _, name := range sorted(r.Headers) {
		lines = append(lines, "Header "+name+": "+r.Headers[name])
	}
	if len(r.Body) > 0 {
		lines = append(lines, "Body: "+file.Plain(r.Body))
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
		lines = append(lines, fmt.Sprintf("Returns %s of the answer, up to %d items", strings.Join(fields, ", "), most(r.Answer.Limit)))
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

// Matching says which checks a rule is for.
func Matching(name string, labels map[string]string) string {
	var says []string
	if name != "" {
		says = append(says, "named "+name)
	}
	for _, label := range sorted(labels) {
		says = append(says, "with "+label+"="+labels[label])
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
		says = append(says, "A failure counts after "+duration(int(*r.GraceSeconds)))
	}
	return strings.Join(says, "\n")
}

// duration says seconds as minutes when that's just as exact.
func duration(seconds int) string {
	if seconds > 0 && seconds%60 == 0 {
		return count(seconds/60, "a minute", "minutes")
	}
	return count(seconds, "a second", "seconds")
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
