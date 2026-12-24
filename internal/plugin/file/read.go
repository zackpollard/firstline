package file

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
)

var (
	versionForm = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})(-[0-9A-Za-z.-]{1,30})?$`)
	needsForm   = regexp.MustCompile(`^(0|[1-9][0-9]{0,5})\.(0|[1-9][0-9]{0,5})(\.(0|[1-9][0-9]{0,5}))?$`)
	ownVersion  = regexp.MustCompile(`^v?([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})`)
	fieldForm   = regexp.MustCompile(`^[a-z][a-zA-Z0-9]{0,29}$`)
	itemForm    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// How much of each thing a file can hold.
const (
	maxLabel     = 80
	maxText      = 500
	maxFields    = 20
	maxItems     = 50
	maxBody      = 100_000 // the same as a runbook that's written by hand
	maxItemName  = 56
	maxGraceSecs = 86400
)

// Read reads and checks a file for the Firstline of the given version. What's wrong with it comes
// back as Problems.
func Read(raw []byte, firstline string) (*File, error) {
	one := func(format string, args ...any) (*File, error) {
		return nil, Problems{fmt.Sprintf(format, args...)}
	}
	if len(raw) > MaxSize {
		return one("The file has %s. This Firstline takes plugins of up to 2 MB.", size(len(raw)))
	}
	if !utf8.Valid(raw) {
		return one("The file isn't text in UTF-8, so it isn't a plugin.")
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
	for _, key := range []string{"code", "module", "provides", "network"} {
		if _, ok := root.get(key); ok {
			return one("%s brings code. This Firstline only takes plugins with requests, runbooks, check rules and tool servers, so it needs a newer one.", name)
		}
	}
	if len(raw) > MaxContent {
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

func (p *Problems) filled(place, s string, most int) {
	switch {
	case strings.TrimSpace(s) == "":
		p.add(place, "this is required")
	case utf8.RuneCountInString(s) > most:
		p.add(place, "this can have up to %d characters", most)
	}
}

func (p *Problems) many(place string, n, most int) {
	if n > most {
		p.add(place, "there can be up to %d of these", most)
	}
}

func (f *File) check(p *Problems) {
	if !domain.PluginID.MatchString(f.ID) {
		p.add("id", "use 2 to 32 lowercase letters, digits and dashes, with a letter first")
	} else if f.ID == "firstline" || strings.HasPrefix(f.ID, "firstline-") {
		p.add("id", "choose a name of your own, because this one looks like a part of Firstline")
	}
	p.filled("name", f.Name, maxLabel)
	if !versionForm.MatchString(f.Version) {
		p.add("version", "use three numbers, such as 1.0.0")
	}
	if utf8.RuneCountInString(f.By) > maxLabel {
		p.add("by", "this can have up to %d characters", maxLabel)
	}
	if f.Home != "" {
		if u, err := url.Parse(f.Home); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || len(f.Home) > maxText {
			p.add("home", "use an address that starts with https://")
		}
	}
	if f.Needs != "" && !needsForm.MatchString(f.Needs) {
		p.add("needs", "write the oldest version of Firstline that it works with, such as 1.2")
	}
	f.Content.check(p)
}

func (c Content) check(p *Problems) {
	if len(c.Requests)+len(c.Runbooks)+len(c.CheckRules)+len(c.ToolServers) == 0 {
		p.add("content", "there's nothing in it that somebody could add")
	}
	p.many("content.fields", len(c.Fields), maxFields)
	p.many("content.requests", len(c.Requests), maxItems)
	p.many("content.runbooks", len(c.Runbooks), maxItems)
	p.many("content.checkRules", len(c.CheckRules), maxItems)
	p.many("content.toolServers", len(c.ToolServers), maxItems)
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
		if utf8.RuneCountInString(field.Help) > maxText {
			p.add(at+".help", "this can have up to %d characters", maxText)
		}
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
		for _, arg := range slices.Sorted(maps.Keys(r.Args)) {
			p.filled(inside(at+".args", arg)+".description", r.Args[arg].Description, maxText)
		}
		p.fillable(at+".url", inURL, r.URL, c, used)
		for _, header := range slices.Sorted(maps.Keys(r.Headers)) {
			p.fillable(inside(at+".headers", header), inHeader, r.Headers[header], c, used)
		}
		if len(r.Body) > 0 {
			body, _ := tree(r.Body)
			if _, ok := body.value.(string); ok {
				p.add(at+".body", "write the value itself, not JSON inside a text")
			}
			p.body(at+".body", body, c, used)
		}
	}
	names = map[string]bool{}
	for i, r := range c.Runbooks {
		at := inList("content.runbooks", i)
		name(at, "slug", r.Slug, names)
		p.filled(at+".title", r.Title, maxLabel)
		p.filled(at+".body", r.Body, maxBody)
		p.fixed(at+".title", r.Title)
		p.fillable(at+".body", inText, r.Body, c, used)
		for j, glob := range r.Checks {
			p.glob(inList(at+".checks", j), glob)
		}
	}
	names = map[string]bool{}
	for i, r := range c.CheckRules {
		at := inList("content.checkRules", i)
		name(at, "name", r.Name, names)
		if len(r.MatchLabels) == 0 && strings.Trim(r.MatchName, "*? ") == "" {
			p.add(at, "say which checks it's for with matchName or matchLabels. A rule for every check has to be written by hand")
		}
		if r.MatchName != "" {
			p.glob(at+".matchName", r.MatchName)
		}
		for label, glob := range r.MatchLabels {
			p.glob(inside(at+".matchLabels", label), glob)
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
		p.fillable(at+".url", inURL, s.URL, c, used)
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
	p.fixed(place, glob)
}
