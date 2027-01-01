// Package exchange fills in one named request, sends it and picks what may be seen of the answer.
// The server and a runner both do that, so this imports nothing that only the server needs.
package exchange

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/zackpollard/firstline/internal/appreport"
	"golang.org/x/net/http/httpguts"
)

var (
	placeholder = regexp.MustCompile(`\{\{secret\.([A-Za-z0-9_.-]+)\}\}|\{([a-zA-Z][a-zA-Z0-9_]*)\}`)
	// unwritable is what a URL can only hold as an escape. What's escaped already stays as it is.
	unwritable = regexp.MustCompile("[^!-~]|[\"<>\\\\^`|]")
	fieldPath  = regexp.MustCompile(`^([a-zA-Z0-9_-]+|\*)(\.([a-zA-Z0-9_-]+|\*))*$`)
	hostName   = regexp.MustCompile(`^[a-z0-9_.-]{1,253}$`)
)

// validStatus reports whether a status code or range is written as probe.StatusRange reads it.
func validStatus(status string) bool {
	low, high, both := strings.Cut(status, "-")
	if !both {
		high = low
	}
	a, err1 := strconv.Atoi(low)
	b, err2 := strconv.Atoi(high)
	return err1 == nil && err2 == nil && a >= 100 && a <= b && b <= 599
}

// StatusAccepted reports whether a status code is one the request counts as an answer.
func (r Request) StatusAccepted(code int) bool {
	if len(r.ExpectStatus) == 0 {
		return code >= 200 && code < 300
	}
	for _, status := range r.ExpectStatus {
		low, high, both := strings.Cut(status, "-")
		if !both {
			high = low
		}
		a, err1 := strconv.Atoi(low)
		b, err2 := strconv.Atoi(high)
		if err1 == nil && err2 == nil && code >= a && code <= b {
			return true
		}
	}
	return false
}

// Request is what to send, with placeholders for the arguments and the secrets, and what may come
// back. A runner gets it like this. Arguments and secrets go in together, because an argument can
// look like the placeholder of a secret.
type Request struct {
	Method  string            `json:"method"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    Body              `json:"body,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
	Secrets []string          `json:"secrets,omitempty"` // the names of those it uses, in order
	Answer  Answer            `json:"answer"`
	// Read, when set, reads the answer as an app report instead of picking what Answer says.
	// Answer plays no part then. An older runner refuses the field and says it didn't run.
	Read *appreport.Rules `json:"read,omitempty"`
	// Newer is that of Read. Nothing looks at it: it's there so that a runner from before those rules refuses the
	// request instead of finding no problems.
	Newer bool `json:"newer,omitempty"`
	// ExpectStatus lists the status codes that count as an answer, such as "200-299" or "400".
	// Empty is 200-299. It plays no part without Read.
	ExpectStatus []string `json:"expectStatus,omitempty"`
	// TimeoutSeconds is how long the app has to answer. Zero is Limit. It plays no part without Read.
	TimeoutSeconds int64 `json:"timeoutSeconds,omitempty"`
}

// Body is JSON text. The console sends every request back when it saves one, and a browser
// that took the text apart would round long numbers.
type Body string

// UnmarshalJSON also takes the value itself, which is how files write it.
func (b *Body) UnmarshalJSON(raw []byte) error {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	*b = Body(text)
	return nil
}

type Answer struct {
	Text   bool          `json:"text,omitempty"`
	Fields []AnswerField `json:"fields,omitempty"`
	Limit  int           `json:"limit,omitempty"`
}

type AnswerField struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Filled is a request with everything in its place.
type Filled struct {
	Address, Host, Body string
	Headers             map[string]string
	Secrets             []string
}

// Fill puts everything in its place. Without values, a secret's name stands where it goes.
func (r Request) Fill(values map[string]string) (Filled, error) {
	p := Filled{Headers: map[string]string{}}
	if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}, r.Method) {
		return p, errors.New("choose GET, POST, PUT, PATCH, DELETE or HEAD")
	}
	if r.Read != nil {
		// An app report reads the whole answer; what Answer picks plays no part.
		if err := r.Read.Validate(); err != nil {
			return p, err
		}
		for _, status := range r.ExpectStatus {
			if !validStatus(status) {
				return p, errors.New("expected a status code or range such as 200-299")
			}
		}
		if r.TimeoutSeconds < 0 || r.TimeoutSeconds > 300 {
			return p, errors.New("the timeout is at most 300 seconds")
		}
	} else if r.Answer.Text && len(r.Answer.Fields) > 0 || r.Answer.Limit < 0 || r.Answer.Limit > 100 {
		return p, errors.New("choose text or fields and a limit of up to 100 items")
	}
	labels := map[string]bool{}
	if r.Read == nil {
		for _, f := range r.Answer.Fields {
			if !fieldPath.MatchString(f.Path) || f.Name == "" || labels[f.Name] {
				return p, errors.New("give each field a unique name and a dot-separated path")
			}
			labels[f.Name] = true
		}
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || strings.ContainsAny(u.Host, "{}") || strings.Contains(r.URL, "#") || strings.Contains(r.URL, "{{") {
		return p, errors.New("use a fixed HTTP or HTTPS host without credentials, secrets or fragments")
	}
	p.Host = u.Host
	var problem error
	fill := func(s, place string) string {
		if strings.ContainsAny(placeholder.ReplaceAllString(s, ""), "{}") {
			problem = errors.New("check the braces around a placeholder")
		}
		return placeholder.ReplaceAllStringFunc(s, func(token string) string {
			m := placeholder.FindStringSubmatch(token)
			if name := m[1]; name != "" {
				if !slices.Contains(p.Secrets, name) {
					p.Secrets = append(p.Secrets, name)
				}
				if values == nil {
					return "[secret " + name + "]"
				}
				value, ok := values[name]
				if !ok {
					problem = fmt.Errorf("the value of secret %s is missing", name)
				}
				return value
			}
			value, ok := r.Args[m[2]]
			if !ok || place == "header" || place != "body" && token != s {
				problem = errors.New("use an argument for a whole path segment, query value or in a JSON string")
			}
			switch place {
			case "path":
				if ok && (value == "" || value == "." || value == "..") {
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
	p.Address = strings.Join(parts, "/")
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
		p.Address += "?" + strings.Join(pairs, "&")
	}
	for k, h := range r.Headers {
		k = http.CanonicalHeaderKey(k)
		if _, dup := p.Headers[k]; dup {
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
		p.Headers[k] = fill(h, "header")
		if values != nil && k == "Authorization" && strings.HasPrefix(h, "Basic {{secret.") {
			raw := strings.TrimPrefix(p.Headers[k], "Basic ")
			if strings.Contains(raw, ":") {
				p.Headers[k] = "Basic " + base64.StdEncoding.EncodeToString([]byte(raw))
			}
		}
		if !httpguts.ValidHeaderFieldValue(p.Headers[k]) {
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
		p.Body = string(b)
	}
	slices.Sort(p.Secrets)
	return p, problem
}

// Origin is the scheme, host and port of an address in the one spelling that lists of them are
// compared in.
func Origin(address string) (string, error) {
	bad := errors.New("use an address such as http://app:8080")
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil {
		return "", bad
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		if host = ip.String(); ip.Is6() {
			host = "[" + host + "]"
		}
	} else if !hostName.MatchString(host) {
		return "", bad
	}
	origin := u.Scheme + "://" + host
	if u.Port() == "" {
		return origin, nil
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return "", bad
	}
	if u.Scheme == "http" && port == 80 || u.Scheme == "https" && port == 443 {
		return origin, nil
	}
	return origin + ":" + strconv.FormatUint(port, 10), nil
}
