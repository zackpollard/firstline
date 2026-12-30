package firstline

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Request is what Fetch can send. Firstline adds the login that the plugin's file names.
type Request struct {
	// Method is GET, HEAD, POST, PUT, PATCH or DELETE. Left out, it's POST with a body and GET without.
	Method  string
	Headers map[string]string
	// Body has up to 2 MB. JSON is sent instead of it, with its Content-Type.
	Body []byte
	JSON any
	// Delivers marks the one request that hands a page over, and says what a yes to it looks like.
	Delivers Yes
}

// Yes is what a service answers when it took the page. Firstline goes by that, whatever the plugin says
// afterwards.
type Yes struct{ json string }

// AnyOK is a yes for every status from 200 to 299.
var AnyOK = Yes{`"status"`}

// Holds is for a service that can say no with a 200: a yes has these values in its JSON. They can be text,
// numbers, true, false, nil or maps of them.
func Holds(values map[string]any) Yes {
	raw := encode(values)
	var plain map[string]any
	if json.Unmarshal(raw, &plain) != nil || len(plain) == 0 {
		panic("Holds has to say what the answer holds")
	}
	noLists(plain)
	return Yes{`{"json":` + string(raw) + `}`}
}

// noLists is strict, because Firstline compares no list, and such a page would never count
// as sent.
func noLists(values map[string]any) {
	for name, v := range values {
		switch v := v.(type) {
		case []any:
			panic(fmt.Sprintf("Holds can't compare a list, which %q is", name))
		case map[string]any:
			noLists(v)
		}
	}
}

// Response is what came back. If nothing did, Err says why, and so do JSON and Text.
type Response struct {
	Status  int
	Headers map[string]string // the names in lower case. Header finds one in any case
	Cookies []string          // what each Set-Cookie said
	After   time.Duration     // how long the service wants to be left alone
	Body    []byte
	Err     error
}

// Fetch sends a request to an address that the plugin's file lists under network, and waits for the
// answer, up to 10 seconds within the call's time. A call can send up to 100 requests. Goroutines
// send them one after another. Fetch doesn't follow a redirect. An address that isn't listed
// or another mistake in the request ends the call.
func Fetch(url string, with ...Request) *Response {
	var r Request
	switch len(with) {
	case 0:
	case 1:
		r = with[0]
	default:
		panic("Fetch sends one request")
	}
	headers := map[string]string{}
	typed := false
	for name, value := range r.Headers {
		headers[name] = value
		typed = typed || strings.EqualFold(name, "Content-Type")
	}
	if r.JSON != nil {
		if r.Body != nil {
			panic("a request has a Body or JSON, and not both")
		}
		if r.Body = encode(r.JSON); !typed {
			headers["Content-Type"] = "application/json"
		}
	}
	if r.Method == "" {
		r.Method = "GET"
		if r.Body != nil {
			r.Method = "POST"
		}
	}
	a, body := ask(said{Op: "http", Method: r.Method, URL: &url, Headers: headers, Delivers: json.RawMessage(r.Delivers.json)}, r.Body)
	if a.Problem != nil {
		return &Response{Err: a.Problem.theirs()}
	}
	return &Response{Status: a.Status, Headers: a.Headers, Cookies: a.Cookies, After: seconds(a.After), Body: body}
}

// OK says whether there's an answer with a status from 200 to 299.
func (r *Response) OK() bool { return r.Err == nil && r.Status >= 200 && r.Status < 300 }

// Header returns a header of the answer, or "". One that came more than once is joined with commas.
func (r *Response) Header(name string) string { return r.Headers[strings.ToLower(name)] }

// Or says what a status means, for Expect.
type Or map[int]string

// AnyOther stands in Or for every status that isn't there.
const AnyOther = 0

// Expect makes a problem of anything but a status from 200 to 299. Without a text of the plugin's own
// it's "it answered with status 500".
func (r *Response) Expect(say ...Or) *Response {
	if r.Err != nil || r.OK() {
		return r
	}
	text := ""
	for _, s := range say {
		if t := s[r.Status]; t != "" {
			text = t
		} else if text == "" {
			text = s[AnyOther]
		}
	}
	if text == "" {
		text = fmt.Sprintf("it answered with status %d", r.Status)
	}
	refused := *r
	refused.Err = &Problem{Kind: Status, Code: r.Status, After: r.After, Text: text, ours: true}
	return &refused
}

// JSON reads the answer into a pointer. An answer that isn't JSON is a problem. One that's JSON of
// another shape is a mistake in the plugin, whose page then says where.
func (r *Response) JSON(v any) error {
	if r.Err != nil {
		return r.Err
	}
	body := bytes.TrimPrefix(r.Body, []byte("\ufeff"))
	err := json.Unmarshal(body, v)
	if err != nil && !json.Valid(body) {
		return &Problem{Kind: Uncertain, Text: "its answer isn't JSON", ours: true}
	}
	return err
}

// Text returns the answer as text. Bytes that aren't any are a problem.
func (r *Response) Text() (string, error) {
	if r.Err != nil {
		return "", r.Err
	}
	if !utf8.Valid(r.Body) {
		return "", &Problem{Kind: Uncertain, Text: "its answer isn't text", ours: true}
	}
	return string(r.Body), nil
}
