package file

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// where says what a text becomes a part of, which decides what a field may be there.
type where int

const (
	inURL where = iota
	inHeader
	inBody
	inText
)

var (
	filler     = regexp.MustCompile(`\$\{([^{}]*)\}|\{\{secret\.([^{}]*)\}\}`)
	fixedHost  = regexp.MustCompile(`^https://([a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z][a-z0-9-]*)(?::([0-9]{1,5}))?(?:[/?]|$)`)
	fieldFirst = regexp.MustCompile(`^\$\{([^{}]*)\}([/?]|$)`)
)

// inNetwork reports whether a name can only mean something in one's own network.
func inNetwork(host string) bool {
	return slices.ContainsFunc([]string{".local", ".localhost", ".internal", ".lan", ".home", ".home.arpa", ".intranet", ".corp", ".private", ".svc", ".docker"}, func(end string) bool {
		return strings.HasSuffix(host, end)
	})
}

func port(s string) bool {
	n, err := strconv.ParseUint(s, 10, 16)
	return s == "" || err == nil && n > 0
}

// fixed is for a text that's the same for everybody.
func (p *Problems) fixed(place, s string) {
	if strings.Contains(s, "${") || strings.Contains(s, "{{secret.") {
		p.add(place, "a field can't be filled in here")
	}
}

func (p *Problems) body(place string, n node, c Content, used map[string]bool) {
	switch v := n.value.(type) {
	case string:
		p.fillable(place, inBody, v, c, used)
	case []node:
		for i, item := range v {
			p.body(inList(place, i), item, c, used)
		}
	case []member:
		for _, m := range v {
			p.fixed(inside(place, m.key), m.key)
			p.body(inside(place, m.key), m.node, c, used)
		}
	}
}

// fillable checks the fields in a text, and notes which ones are used.
func (p *Problems) fillable(place string, in where, s string, c Content, used map[string]bool) {
	first, query := "", len(s)
	if in == inURL {
		if i := strings.IndexByte(s, '?'); i >= 0 {
			query = i
		}
		if m := fieldFirst.FindStringSubmatch(s); m != nil {
			first = m[1]
		} else if m := fixedHost.FindStringSubmatch(s); m == nil || inNetwork(m[1]) || !port(m[2]) {
			// A field can't change which server gets the rest, because the installer agrees to a server.
			// And nobody who writes a plugin knows what's in somebody else's network.
			p.add(place, "start with ${name} of a url field and a slash, or with a public address such as https://api.example.com/")
			return
		}
	}
	places := filler.FindAllStringIndex(s, -1)
	for i, m := range filler.FindAllStringSubmatch(s, -1) {
		name, secret := m[1], m[2] != "" || strings.HasPrefix(m[0], "{{")
		if secret {
			name = m[2]
		}
		field, ok := c.Field(name)
		switch {
		case !ok && in == inText && !secret:
			p.add(place, "there's no field called %s. A variable of the shell is written without braces here, as $NAME", Quote(name))
			continue
		case !ok:
			p.add(place, "there's no field called %s", Quote(name))
			continue
		}
		used[name] = true
		isFirst := i == 0 && first == name && in == inURL
		switch {
		case secret && field.Type != FieldSecret:
			p.add(place, "%s isn't a secret, so write ${%s}", name, name)
		case !secret && field.Type == FieldSecret:
			p.add(place, "%s is a secret, so write {{secret.%s}}", name, name)
		case secret && in == inURL:
			p.add(place, "a secret can't be part of an address. Put it in a header")
		case secret && in == inText:
			what := "runbook"
			if strings.HasPrefix(place, "content.monitors") {
				what = "monitor"
			}
			p.add(place, "a secret can't be part of a %s", what)
		case in == inURL && isFirst && field.Type != FieldURL:
			p.add(place, "%s isn't a url field, so an address can't start with it", name)
		case in == inURL && !isFirst && field.Type == FieldURL:
			p.add(place, "%s is an address, so it can only be at the start of one", name)
		case in == inURL && !isFirst && !field.Required && places[i][0] < query:
			// Without a value there'd be an address that nobody wrote.
			p.add(place, "%s is a part of the path, so add required: true to that field", name)
		}
	}
	open := "{{"
	if in == inText {
		open = "{{secret." // commands in a runbook can have other braces
	}
	switch rest := filler.ReplaceAllString(s, ""); {
	case strings.Contains(rest, "${"):
		p.add(place, "a ${ has no end")
	case strings.Contains(rest, open):
		// With a field inside the braces, a plugin could name a secret that it wasn't given.
		p.add(place, "%s is only for a secret of the plugin, as in {{secret.token}}, with nothing else inside the braces", open)
	}
}

// Value checks what somebody entered for a field, and returns it the way it's filled in.
func (f Field) Value(s string) (string, error) {
	s = strings.TrimSpace(s)
	invalid := func(format string, args ...any) (string, error) {
		return "", domain.Invalid(f.Name, format, args...)
	}
	if s == "" {
		if f.Required {
			return invalid("is required")
		}
		return "", nil
	}
	if len(s) > maxText {
		return invalid("can have up to %d characters", maxText)
	}
	// Braces are how a request marks its arguments and secrets.
	if domain.Visible(s) != s || strings.ContainsAny(s, "{}") {
		return invalid("can't have braces or characters that nobody can see")
	}
	if f.Type == FieldURL {
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
			return invalid("must be an address that starts with http:// or https://")
		}
		if u.User != nil || strings.ContainsAny(s, "?#") {
			return invalid("can't have a password, a question mark or a # in it")
		}
		s = strings.TrimRight(s, "/")
	}
	return s, nil
}

// Filling is what the installer gave: a value for each field that isn't a secret, and for each
// secret the name of the stored one.
type Filling struct {
	Values  map[string]string
	Secrets map[string]string
}

func (f Filling) in(place where, s string) (string, error) {
	var problem error
	query := strings.IndexByte(s, '?')
	var out strings.Builder
	last := 0
	for _, m := range filler.FindAllStringSubmatchIndex(s, -1) {
		out.WriteString(s[last:m[0]])
		last = m[1]
		if m[4] >= 0 {
			out.WriteString("{{secret." + f.Secrets[s[m[4]:m[5]]] + "}}")
			continue
		}
		value := f.Values[s[m[2]:m[3]]]
		switch {
		case place != inURL || m[0] == 0:
		case query >= 0 && m[0] > query:
			value = url.QueryEscape(value)
		case value == "" || value == "." || value == "..":
			problem = domain.Invalid(s[m[2]:m[3]], "can't be empty or only dots, because it's a part of an address")
		default:
			value = url.PathEscape(value)
		}
		out.WriteString(value)
	}
	out.WriteString(s[last:])
	return out.String(), problem
}

// Request fills the fields in. Each is filled in once, so a value can't bring another field along.
func (f Filling) Request(r Request) (Request, error) {
	var err error
	if r.URL, err = f.in(inURL, r.URL); err != nil {
		return r, err
	}
	headers := map[string]string{}
	for name, value := range r.Headers {
		if headers[name], err = f.in(inHeader, value); err != nil {
			return r, err
		}
	}
	r.Headers = headers
	r.Body, err = rewrite(r.Body, func(s string) string {
		s, _ = f.in(inBody, s)
		return s
	})
	return r, err
}

// rewrite changes the texts inside JSON, so that nothing in one can end it. Without a change it's
// the same JSON in one spelling.
func rewrite(raw json.RawMessage, change func(string) string) (json.RawMessage, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var body any
	if err := d.Decode(&body); err != nil {
		return nil, errors.New("the body isn't JSON")
	}
	var text bytes.Buffer
	e := json.NewEncoder(&text)
	e.SetEscapeHTML(false)
	err := e.Encode(texts(body, change))
	return bytes.TrimSpace(text.Bytes()), err
}

// Plain is a body the way it's sent. Nothing in it is hidden behind an escape.
func Plain(body json.RawMessage) string {
	plain, err := rewrite(body, func(s string) string { return s })
	if err != nil {
		return string(body)
	}
	return string(plain)
}

func texts(v any, change func(string) string) any {
	switch v := v.(type) {
	case string:
		return change(v)
	case []any:
		for i, item := range v {
			v[i] = texts(item, change)
		}
	case map[string]any:
		for key, item := range v {
			v[key] = texts(item, change)
		}
	}
	return v
}

func (f Filling) Runbook(r Runbook) Runbook {
	r.Body, _ = f.in(inText, r.Body)
	return r
}

func (f Filling) Monitor(m Monitor) Monitor {
	m.Name, _ = f.in(inText, m.Name)
	m.Help, _ = f.in(inText, m.Help)
	return m
}

func (f Filling) ToolServer(s ToolServer) (ToolServer, error) {
	var err error
	s.URL, err = f.in(inURL, s.URL)
	return s, err
}

// uses lists the fields in these texts, in the order of the file.
func (c Content) uses(texts ...string) []string {
	found := map[string]bool{}
	for _, s := range texts {
		for _, m := range filler.FindAllStringSubmatch(s, -1) {
			found[m[1]+m[2]] = true
		}
	}
	names := []string{}
	for _, f := range c.Fields {
		if found[f.Name] {
			names = append(names, f.Name)
		}
	}
	return names
}

// texts are all the places of a request that can hold a field or an argument.
func (r Request) texts() []string {
	found := []string{r.URL}
	for _, value := range r.Headers {
		found = append(found, value)
	}
	_, _ = rewrite(r.Body, func(s string) string {
		found = append(found, s)
		return s
	})
	return found
}

// RequestFields are the fields that a request needs.
func (c Content) RequestFields(r Request) []string { return c.uses(r.texts()...) }

// Host is the fixed server of an address, or the name of the url field that it starts with.
func Host(address string) (host, field string) {
	if m := fieldFirst.FindStringSubmatch(address); m != nil {
		return "", m[1]
	}
	rest := strings.TrimPrefix(address, "https://")
	if i := strings.IndexAny(rest, "/?"); i >= 0 {
		rest = rest[:i]
	}
	return rest, ""
}

func (c Content) MonitorFields(m Monitor) []string       { return c.uses(m.Name, m.Help) }
func (c Content) RunbookFields(r Runbook) []string       { return c.uses(r.Body) }
func (c Content) ToolServerFields(s ToolServer) []string { return c.uses(s.URL) }
