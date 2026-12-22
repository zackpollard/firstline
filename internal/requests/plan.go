package requests

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"golang.org/x/net/http/httpguts"
)

var (
	placeholder = regexp.MustCompile(`\{\{secret\.([A-Za-z0-9_.-]+)\}\}|\{([a-zA-Z][a-zA-Z0-9_]*)\}`)
	argName     = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)
	// unwritable is what a URL can only hold as an escape. What's escaped already stays as it is.
	unwritable = regexp.MustCompile("[^!-~]|[\"<>\\\\^`|]")
	fieldPath  = regexp.MustCompile(`^([a-zA-Z0-9_-]+|\*)(\.([a-zA-Z0-9_-]+|\*))*$`)
)

type plan struct {
	address, host, body string
	headers             map[string]string
	names               []string
}

func (v Settings) Spec(r Request) (domain.ToolSpec, error) {
	p, err := v.plan(r, nil, nil)
	if err != nil {
		return domain.ToolSpec{}, err
	}
	description := r.Description
	for _, name := range p.names {
		sec, _ := v.secret(name)
		if sec.Description != "" {
			description += "\nUses " + name + ". " + sec.Description
		}
	}
	props := map[string]any{}
	for name, a := range r.Args {
		prop := map[string]any{"type": "string", "description": a.Description}
		if a.Pattern != "" {
			prop["pattern"] = "^(?:" + a.Pattern + ")$"
		} else {
			prop["enum"] = a.Values
		}
		props[name] = prop
	}
	required := append([]string{}, slices.Sorted(maps.Keys(props))...)
	schema, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false})
	return domain.ToolSpec{Name: "request_" + r.Name, Class: r.Class, Description: description, Schema: schema}, nil
}

func (v Settings) plan(r Request, args, values map[string]string) (plan, error) {
	p := plan{headers: map[string]string{}}
	if !slug.MatchString(r.Name) || len(r.Name) > 56 || strings.TrimSpace(r.Description) == "" {
		return p, errors.New("give a lowercase slug of up to 56 characters and a description")
	}
	if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}, r.Method) {
		return p, errors.New("choose GET, POST, PUT, PATCH, DELETE or HEAD")
	}
	if !slices.Contains([]domain.ToolClass{domain.ClassRead, domain.ClassOperate, domain.ClassWrite}, r.Class) || r.Ask != "" && r.Ask != "always" && r.Ask != "policy" {
		return p, errors.New("choose a class and whether to ask every time or follow policy")
	}
	if r.Answer.Text && len(r.Answer.Fields) > 0 || r.Answer.Limit < 0 || r.Answer.Limit > 100 {
		return p, errors.New("choose text or fields and a limit of up to 100 items")
	}
	labels := map[string]bool{}
	for _, f := range r.Answer.Fields {
		if !fieldPath.MatchString(f.Path) || f.Name == "" || labels[f.Name] {
			return p, errors.New("give each field a unique name and a dot-separated path")
		}
		labels[f.Name] = true
	}
	if args != nil && len(args) != len(r.Args) {
		return p, errors.New("give exactly the listed arguments")
	}
	for name, a := range r.Args {
		if _, collision := r.Args["firstline_"+name]; collision && slices.Contains([]string{"reason", "incident", "runner"}, name) {
			return p, fmt.Errorf("choose a different argument name for %s", name)
		}
		value, ok := args[name]
		re, err := regexp.Compile("^(?:" + a.Pattern + ")$")
		if !argName.MatchString(name) || a.Description == "" || (a.Pattern == "") == (len(a.Values) == 0) || err != nil {
			return p, fmt.Errorf("give %s a description and either values or a valid pattern", name)
		}
		if args != nil && (!ok || a.Pattern != "" && !re.MatchString(value) || a.Pattern == "" && !slices.Contains(a.Values, value)) {
			return p, fmt.Errorf("check the value of %s", name)
		}
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || strings.ContainsAny(u.Host, "{}") || strings.Contains(r.URL, "#") || strings.Contains(r.URL, "{{") {
		return p, errors.New("use a fixed HTTP or HTTPS host without credentials, secrets or fragments")
	}
	p.host = u.Host
	var problem error
	fill := func(s, place string) string {
		if strings.ContainsAny(placeholder.ReplaceAllString(s, ""), "{}") {
			problem = errors.New("check the braces around a placeholder")
		}
		return placeholder.ReplaceAllStringFunc(s, func(token string) string {
			m := placeholder.FindStringSubmatch(token)
			if name := m[1]; name != "" {
				sec, err := v.secret(name)
				if err != nil || !slices.ContainsFunc(sec.Hosts, func(h string) bool { return strings.EqualFold(h, p.host) }) {
					problem = fmt.Errorf("secret %s isn't allowed on %s", name, p.host)
				}
				if !slices.Contains(p.names, name) {
					p.names = append(p.names, name)
				}
				if values == nil {
					return "[secret " + name + "]"
				}
				return values[name]
			}
			name := m[2]
			if _, ok := r.Args[name]; !ok || place == "header" || place != "body" && token != s {
				problem = errors.New("use an argument for a whole path segment, query value or in a JSON string")
			}
			value := args[name]
			switch place {
			case "path":
				if args != nil && (value == "" || value == "." || value == "..") {
					problem = errors.New("give a nonempty path segment without dot traversal")
				}
				return url.PathEscape(value)
			case "query":
				return url.QueryEscape(value)
			}
			return value
		})
	}
	// Go escapes a whole path again when any of it isn't valid, and an argument's slash would
	// then start a new segment.
	path, query, hasQuery := strings.Cut(r.URL, "?")
	parts := strings.Split(path, "/")
	for i := 3; i < len(parts); i++ { // after the scheme and the host
		parts[i] = fill(unwritable.ReplaceAllStringFunc(parts[i], url.PathEscape), "path")
	}
	p.address = strings.Join(parts, "/")
	if hasQuery {
		pairs := strings.Split(unwritable.ReplaceAllStringFunc(query, url.PathEscape), "&")
		for i, pair := range pairs {
			key, val, ok := strings.Cut(pair, "=")
			if strings.ContainsAny(key, "{}") {
				return p, errors.New("query names must be fixed")
			}
			if ok {
				pairs[i] = key + "=" + fill(val, "query")
			}
		}
		p.address += "?" + strings.Join(pairs, "&")
	}
	for k, h := range r.Headers {
		k = http.CanonicalHeaderKey(k)
		if _, dup := p.headers[k]; dup {
			return p, errors.New("give each header a different name")
		}
		if slices.Contains([]string{"Host", "Content-Length", "Transfer-Encoding", "Trailer"}, k) {
			return p, fmt.Errorf("leave out the header %s, because Firstline can't send one you choose", k)
		}
		if (k == "Authorization" || k == "Proxy-Authorization" || k == "Cookie" || k == "X-Api-Key") && !strings.Contains(h, "{{secret.") {
			return p, errors.New("pick a stored secret for authentication headers")
		}
		if !httpguts.ValidHeaderFieldName(k) || !httpguts.ValidHeaderFieldValue(h) {
			return p, errors.New("check the header name and value")
		}
		p.headers[k] = fill(h, "header")
		if values != nil && k == "Authorization" && strings.HasPrefix(h, "Basic {{secret.") {
			raw := strings.TrimPrefix(p.headers[k], "Basic ")
			if strings.Contains(raw, ":") {
				p.headers[k] = "Basic " + base64.StdEncoding.EncodeToString([]byte(raw))
			}
		}
		if !httpguts.ValidHeaderFieldValue(p.headers[k]) {
			return p, errors.New("a secret cannot be sent in an HTTP header")
		}
	}
	if len(r.Body) > 0 {
		var data any
		d := json.NewDecoder(strings.NewReader(string(r.Body)))
		d.UseNumber()
		if !json.Valid([]byte(r.Body)) || d.Decode(&data) != nil {
			return p, errors.New("give a JSON body")
		}
		var visit func(any) any
		visit = func(x any) any {
			switch t := x.(type) {
			case string:
				return fill(t, "body")
			case []any:
				for i, y := range t {
					t[i] = visit(y)
				}
			case map[string]any:
				for k, y := range t {
					if strings.ContainsAny(k, "{}") {
						problem = errors.New("body keys must be fixed")
					}
					t[k] = visit(y)
				}
			}
			return x
		}
		b, _ := json.Marshal(visit(data))
		p.body = string(b)
	}
	slices.Sort(p.names)
	return p, problem
}

func (v Settings) Preview(r Request, args map[string]string) (string, error) {
	p, err := v.plan(r, args, nil)
	if err != nil {
		return "", domain.Invalid("arguments", "%s", err)
	}
	lines := []string{r.Method + " " + p.address}
	for _, name := range slices.Sorted(maps.Keys(p.headers)) {
		lines = append(lines, "Header "+name+": "+p.headers[name])
	}
	for _, name := range p.names {
		lines = append(lines, "Send secret "+name+" to "+p.host+".")
	}
	if p.body != "" {
		lines = append(lines, "Body: "+p.body)
	}
	answer := "Return status and duration"
	if r.Answer.Text {
		answer += " and up to 4 KiB of text"
	}
	for _, f := range r.Answer.Fields {
		answer += ", " + f.Name + " (" + f.Path + ")"
	}
	if len(r.Answer.Fields) > 0 {
		answer += fmt.Sprintf(", up to %d items", r.Answer.limit())
	}
	lines = append(lines, answer+".")
	for i, line := range lines {
		lines[i] = domain.Visible(line)
	}
	return strings.Join(lines, "\n"), nil
}
