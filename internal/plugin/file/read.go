package file

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

const versionPart = `(0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)`

var (
	// What comes after the dash is as in semver.org, so that two versions always have an order.
	versionForm = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})(-` + versionPart + `(\.` + versionPart + `)*)?$`)
	needsForm   = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})(\.(0|[1-9][0-9]{0,5}))?$`)
	ownVersion  = regexp.MustCompile(`^v?([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})`)
	fieldForm   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,29}$`)
	itemForm    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// How much of each thing a file can hold. All of it is shown to a person or read by the responder,
// and only a limit that's there from the start can be one at all.
const (
	maxVersion   = 40
	maxLabel     = 80
	maxArgument  = 64 // what the responder's tools take as the name of an argument
	maxText      = 500
	maxFields    = 20
	maxItems     = 50
	maxBody      = 100_000 // the same as a runbook that's written by hand
	maxItemName  = 56
	maxGraceSecs = 86400
	maxAddress   = 2000 // of an address, or the value of a header
	maxHeaders   = 20
	maxArgs      = 10
	maxValues    = 100
	maxPath      = 200
	maxAnswer    = 50 // fields of an answer
	maxGlobs     = 50 // checks of a runbook, or tools of a server
	maxGlob      = 200
	maxLabels    = 10 // of a check that a rule goes by
	maxSteps     = 5000
	fewestWord   = 3
)

// Read reads and checks a file for the Firstline of the given version. What's wrong with it comes
// back as Problems.
func Read(raw []byte, firstline string) (*File, error) {
	one := func(format string, args ...any) (*File, error) {
		return nil, Problems{fmt.Sprintf(format, args...)}
	}
	if len(raw) > MaxSize {
		return one("The file has %s. A plugin can have up to 2 MB, and one without code up to 256 KB.", size(len(raw)))
	}
	if !utf8.Valid(raw) {
		return one("The file isn't text in UTF-8, so it isn't a plugin.")
	}
	switch start := bytes.TrimSpace(raw); {
	case len(start) == 0:
		return one("The file is empty. Maybe a download broke off, so get it again.")
	case start[0] == '<':
		return one("This is a web page and not a plugin's file. An address has to lead to the file itself. On GitHub, that's behind the button Raw.")
	case bytes.HasPrefix(raw, []byte(mark)):
		return one("The file starts with a byte order mark, which some editors add. Save it without one.")
	}
	root, err := tree(raw)
	if err != nil {
		return one("%s", err)
	}
	if _, ok := root.value.([]member); !ok {
		return one("The file isn't a plugin. A plugin is one JSON object.")
	}
	// These come first, because a file for a newer Firstline has keys that this one doesn't know.
	name := Quote(root.text("name"))
	if format, ok := root.get("format"); !ok {
		return one("The file isn't a plugin, because it doesn't say which format it has.")
	} else if format.value != json.Number(strconv.Itoa(Format)) {
		return one("%s has a format that this Firstline doesn't know. It may need a newer one.", name)
	}
	if needs := root.text("needs"); needsForm.MatchString(needs) && Older(firstline, needs) {
		return one("%s needs Firstline %s. This is %s.", name, needs, strings.TrimPrefix(firstline, "v"))
	}
	if _, ok := root.get("module"); ok {
		return one("%s brings a WebAssembly module, and this Firstline can't run those. It needs a newer one.", name)
	}
	if _, ok := root.get("source"); ok {
		return one("source: this says what a WebAssembly module was made from, and this Firstline can't run those. Take it out, or use a newer one.")
	}
	provided, _ := root.get("provides")
	items, _ := provided.value.([]node)
	for _, item := range items {
		if family := item.text("family"); family != "" && !slices.Contains(Families, family) {
			return one("%s adds something that this Firstline doesn't know: %s. It may need a newer one.", name, Quote(family))
		}
	}
	if root.text("code") == "" && len(raw) > MaxContent {
		return one("The file has %s. A plugin without code can have up to 256 KB.", size(len(raw)))
	}
	var p Problems
	p.fits("", root, reflect.TypeFor[File](), false)
	if len(p) > 0 {
		return nil, p
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		return one("The file can't be read as a plugin.")
	}
	f.check(&p)
	if len(p) > 0 {
		return nil, p
	}
	return &f, nil
}

// mark is what some editors put before a text.
const mark = "\ufeff"

func size(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (n+1023)/1024)
}

// Older reports whether a version of Firstline comes before the one that's needed. A build without
// a version is somebody's own, and they know what's in it.
func Older(firstline, needs string) bool {
	have := ownVersion.FindStringSubmatch(firstline)
	if have == nil {
		return false
	}
	for i, part := range strings.Split(needs, ".") {
		h, _ := strconv.Atoi(have[i+1])
		n, _ := strconv.Atoi(part)
		if h != n {
			return h < n
		}
	}
	return false
}

// Before reports whether a version of a plugin comes before another one, in the order of semver.org.
// Both have the form that Read takes.
func Before(a, b string) bool {
	a, beta, _ := strings.Cut(a, "-")
	b, betaB, _ := strings.Cut(b, "-")
	if c := inOrder(a, b); c != 0 {
		return c < 0
	}
	if beta == "" || betaB == "" {
		return beta != "" && betaB == ""
	}
	return inOrder(beta, betaB) < 0
}

// inOrder compares part by part. Numbers go by their size and come before words.
func inOrder(a, b string) int {
	return slices.CompareFunc(strings.Split(a, "."), strings.Split(b, "."), func(x, y string) int {
		x, wordX := sortable(x)
		y, wordY := sortable(y)
		if wordX != wordY {
			return cmp.Compare(wordX, wordY)
		}
		return strings.Compare(x, y)
	})
}

// sortable puts spaces before a number, so that it can be compared as text, and gives 1 for a word.
func sortable(part string) (text string, word int) {
	if strings.Trim(part, "0123456789") != "" {
		return part, 1
	}
	return fmt.Sprintf("%*s", maxVersion, part), 0
}

func (p *Problems) filled(place, s string, most int) {
	if strings.TrimSpace(s) == "" {
		p.add(place, "this is required")
	}
	p.short(place, s, most)
}

func (p *Problems) short(place, s string, most int) {
	if utf8.RuneCountInString(s) > most {
		p.add(place, "this can have up to %d characters", most)
	}
}

func (p *Problems) many(place string, n, most int) {
	if n > most {
		p.add(place, "there can be up to %d of these", most)
	}
}

const reserved = "choose a name of your own, because this one looks like a part of Firstline"

// Reserved reports whether an ID would pass for Firstline's own, or is a page of the console.
func Reserved(id string) bool {
	return id == "firstline" || strings.HasPrefix(id, "firstline-") || id == "add" || id == "look"
}

func (f *File) check(p *Problems) {
	if !domain.PluginID.MatchString(f.ID) {
		p.add("id", "use 2 to 32 lowercase letters, digits and dashes, with a letter first")
	} else if Reserved(f.ID) {
		p.add("id", "%s", reserved)
	}
	p.filled("name", f.Name, maxLabel)
	if !versionForm.MatchString(f.Version) {
		p.add("version", "use three numbers, such as 1.0.0")
	}
	p.short("version", f.Version, maxVersion)
	p.short("by", f.By, maxLabel)
	if f.Home != "" {
		if u, err := url.Parse(f.Home); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(f.Home) > maxText {
			p.add("home", "use an address that starts with https://")
		}
	}
	if f.Needs != "" && !needsForm.MatchString(f.Needs) {
		p.add("needs", "write the oldest version of Firstline that it works with, such as 1.2")
	}
	if f.Code != "" || len(f.Provides) > 0 {
		f.provides(p)
	} else if f.Content.Empty() {
		p.add("content", "there's nothing in it that somebody could add")
	}
	if since := f.Content.MonitorsNeed(); since != "" && (f.Needs == "" || Older(f.Needs+".0", since)) {
		p.add("needs", "a plugin with a monitor like this needs Firstline %s", since)
	}
	f.Content.check(p)
}

func (c Content) check(p *Problems) {
	p.many("content.fields", len(c.Fields), maxFields)
	p.many("content.requests", len(c.Requests), maxItems)
	p.many("content.runbooks", len(c.Runbooks), maxItems)
	p.many("content.checkRules", len(c.CheckRules), maxItems)
	p.many("content.toolServers", len(c.ToolServers), maxItems)
	p.many("content.monitors", len(c.Monitors), maxItems)
	used := map[string]bool{}
	seen := map[string]bool{}
	for i, field := range c.Fields {
		at := inList("content.fields", i)
		if !fieldForm.MatchString(field.Name) {
			p.add(at+".name", "use up to 30 letters and digits, with a lowercase letter first")
		}
		// The name of a stored secret has no capital letters.
		if key := strings.ToLower(field.Name); seen[key] {
			p.add(at+".name", "there's another field with this name")
		} else {
			seen[key] = true
		}
		p.filled(at+".label", field.Label, maxLabel)
		p.short(at+".help", field.Help, maxText)
		switch field.Type {
		case FieldURL, FieldSecret:
			if !field.Required {
				p.add(at, "add required: true, because nothing works without it")
			}
		case FieldText:
			// It ends up in what's added, where everybody can read it.
			if slices.Contains([]string{"password", "token", "key"}, strings.ToLower(field.Name)) {
				p.add(at+".type", "a field called %s has to be a secret. If it isn't one, call it something else", field.Name)
			}
		default:
			p.add(at+".type", "choose url, text or secret")
		}
	}
	name := func(at, key, value string, seen map[string]bool) {
		if !itemForm.MatchString(value) || len(value) > maxItemName {
			p.add(at+"."+key, "use up to %d lowercase letters and digits, with single dashes between them", maxItemName)
		}
		if seen[value] {
			p.add(at+"."+key, "there's another one with this name")
		}
		seen[value] = true
	}
	names := map[string]bool{}
	for i, r := range c.Requests {
		at := inList("content.requests", i)
		name(at, "name", r.Name, names)
		p.filled(at+".description", r.Description, maxText)
		p.fixed(at+".description", r.Description)
		if !slices.Contains([]domain.ToolClass{domain.ClassRead, domain.ClassOperate, domain.ClassWrite}, r.Class) {
			p.add(at+".class", "choose read, operate or write, by what the request does to the app")
		}
		p.short(at+".url", r.URL, maxAddress)
		p.fillable(at+".url", inURL, r.URL, c, used)
		p.many(at+".headers", len(r.Headers), maxHeaders)
		for _, header := range slices.Sorted(maps.Keys(r.Headers)) {
			place := inside(at+".headers", header)
			p.short(place, header, maxLabel)
			p.short(place, r.Headers[header], maxAddress)
			p.fillable(place, inHeader, r.Headers[header], c, used)
		}
		if len(r.Body) > 0 {
			body, _ := tree(r.Body)
			if _, ok := body.value.(string); ok {
				p.add(at+".body", "write the value itself, not JSON inside a text")
			}
			p.body(at+".body", body, c, used)
		}
		p.many(at+".args", len(r.Args), maxArgs)
		sent := filler.ReplaceAllString(strings.Join(r.texts(), "\n"), "")
		for _, arg := range slices.Sorted(maps.Keys(r.Args)) {
			p.argument(inside(at+".args", arg), arg, r.Args[arg])
			if !strings.Contains(sent, "{"+arg+"}") {
				// Whoever approves the request would see a value that goes nowhere.
				p.add(inside(at+".args", arg), "nothing in the request uses this argument. Take it out")
			}
		}
		p.answer(at+".answer", r.Answer)
	}
	names = map[string]bool{}
	for i, r := range c.Runbooks {
		at := inList("content.runbooks", i)
		name(at, "slug", r.Slug, names)
		p.filled(at+".title", r.Title, maxLabel)
		p.filled(at+".body", r.Body, maxBody)
		p.fixed(at+".title", r.Title)
		p.fillable(at+".body", inText, r.Body, c, used)
		p.many(at+".checks", len(r.Checks), maxGlobs)
		for j, glob := range r.Checks {
			p.glob(inList(at+".checks", j), glob)
		}
	}
	names = map[string]bool{}
	for i, r := range c.CheckRules {
		at := inList("content.checkRules", i)
		name(at, "name", r.Name, names)
		if !hasWord(r.MatchName) && !slices.ContainsFunc(slices.Collect(maps.Values(r.MatchLabels)), hasWord) {
			p.add(at, "say which checks it's for with matchName or matchLabels, and with at least %d letters or digits in a row in one of them. A rule for every check has to be written by hand", fewestWord)
		}
		if r.MatchName != "" {
			p.glob(at+".matchName", r.MatchName)
		}
		p.many(at+".matchLabels", len(r.MatchLabels), maxLabels)
		for _, label := range slices.Sorted(maps.Keys(r.MatchLabels)) {
			place := inside(at+".matchLabels", label)
			p.short(place, label, maxLabel)
			p.glob(place, r.MatchLabels[label])
		}
		if r.Impact == nil && r.GraceSeconds == nil {
			p.add(at, "give it an impact or graceSeconds, or it does nothing")
		}
		if r.Impact != nil && !slices.Contains([]string{"none", "degraded", "outage"}, string(*r.Impact)) {
			p.add(at+".impact", "choose none, degraded or outage")
		}
		if g := r.GraceSeconds; g != nil && (*g < 0 || *g > maxGraceSecs) {
			p.add(at+".graceSeconds", "use up to %d seconds", maxGraceSecs)
		}
	}
	names = map[string]bool{}
	for i, s := range c.ToolServers {
		at := inList("content.toolServers", i)
		if names[s.Slug] {
			p.add(at+".slug", "there's another one with this name")
		}
		names[s.Slug] = true
		p.filled(at+".name", s.Name, maxLabel)
		p.short(at+".url", s.URL, maxAddress)
		p.fillable(at+".url", inURL, s.URL, c, used)
		p.many(at+".readTools", len(s.ReadTools), maxGlobs)
		for j, tool := range s.ReadTools {
			p.glob(inList(at+".readTools", j), tool)
		}
	}
	names = map[string]bool{}
	for i, m := range c.Monitors {
		at := inList("content.monitors", i)
		p.filled(at+".name", m.Name, 100)
		if names[m.Name] {
			p.add(at+".name", "there's another monitor with this name")
		}
		names[m.Name] = true
		if m.Kind != domain.MonitorApp {
			p.add(at+".kind", "use app")
		}
		j := slices.IndexFunc(c.Requests, func(r Request) bool { return r.Name == m.Request })
		if j < 0 {
			p.add(at+".request", "name a request in this file")
		} else if r := c.Requests[j]; len(r.Args) > 0 || r.Class != domain.ClassRead && r.Class != domain.ClassOperate {
			p.add(at+".request", "choose a read or operate request without arguments")
		}
		p.fillable(at+".name", inText, m.Name, c, used)
		p.fillable(at+".help", inText, m.Help, c, used)
		p.many(at+".expectStatus", len(m.ExpectStatus), maxItems)
		for _, path := range slices.Concat([]string{m.Read.List, m.Read.Link}, m.Read.ID, m.Read.Text) {
			p.fixed(at+".read", path)
		}
		for _, rules := range []struct {
			name   string
			fields map[string][]string
		}{{"only", m.Read.Only}, {"except", m.Read.Except}} {
			for _, key := range slices.Sorted(maps.Keys(rules.fields)) {
				p.fixed(at+".read."+rules.name, key)
				for _, value := range rules.fields[key] {
					p.fixed(at+".read."+rules.name, value)
				}
			}
		}
	}
	for i, field := range c.Fields {
		if !used[field.Name] && field.Name != "" {
			p.add(inList("content.fields", i), "nothing uses this field. Take it out")
		}
	}
}

func (p *Problems) glob(place, glob string) {
	if _, err := path.Match(glob, ""); err != nil || glob == "" {
		p.add(place, "this isn't a pattern Firstline can read")
	}
	p.short(place, glob, maxGlob)
	p.fixed(place, glob)
}

// hasWord reports whether a pattern asks for a few letters or digits in a row. One such as * or
// [^x]* fits nearly everything.
func hasWord(glob string) bool {
	row, class, escaped := 0, false, false
	for _, r := range glob {
		literal := escaped
		escaped = !literal && r == '\\'
		switch {
		case escaped:
			continue
		case !literal && r == '[':
			class = true
		case !literal && r == ']':
			class = false
		case !class && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			if row++; row == fewestWord {
				return true
			}
			continue
		}
		row = 0
	}
	return false
}

// argument checks what the responder may fill in.
func (p *Problems) argument(place, name string, a Argument) {
	p.short(place, name, maxArgument)
	p.filled(place+".description", a.Description, maxText)
	p.many(place+".values", len(a.Values), maxValues)
	for i, value := range a.Values {
		p.filled(inList(place+".values", i), value, maxPath)
	}
	p.pattern(place+".pattern", a.Pattern)
}

// pattern checks a regular expression. It's compiled whenever somebody uses what it's for, so it can't be one
// that takes a lot.
func (p *Problems) pattern(place, pattern string) {
	if utf8.RuneCountInString(pattern) > maxText {
		p.short(place, pattern, maxText)
		return
	}
	if re, err := syntax.Parse(pattern, syntax.Perl); err != nil {
		p.add(place, "this isn't a regular expression Firstline can read")
	} else if steps(re) > maxSteps {
		p.add(place, "this is too much to check. Let it repeat fewer characters")
	}
}

// steps is how long a regular expression gets once it's compiled. Ten letters such as x{1000}y{9}
// can stand for a thousand.
func steps(re *syntax.Regexp) int {
	n := 1
	if re.Op == syntax.OpLiteral {
		n = len(re.Rune)
	}
	for _, sub := range re.Sub {
		n += steps(sub)
	}
	if re.Op == syntax.OpRepeat {
		n *= max(re.Min, re.Max, 1)
	}
	return n
}

func (p *Problems) answer(place string, a Answer) {
	p.many(place+".fields", len(a.Fields), maxAnswer)
	for i, f := range a.Fields {
		at := inList(place+".fields", i)
		p.filled(at+".name", f.Name, maxLabel)
		p.filled(at+".path", f.Path, maxPath)
	}
	if a.Limit != 0 && len(a.Fields) == 0 {
		p.add(place+".limit", "this is for the items of fields, so take it out")
	}
}
