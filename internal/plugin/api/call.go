package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// What's below crosses the pipe between the server and a plugin's process. Both are the same
// binary, so none of it is a promise to anybody, but for the kinds of problems.

// Ask is what running code wants from the server. One of them is set.
type Ask struct {
	HTTP *Request `json:"http,omitempty"`
	Rows *Rows    `json:"rows,omitempty"`
}

// Request is a request to send. Its body is beside it, or it's File.
type Request struct {
	Method   string            `json:"method"`
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers,omitempty"`
	Delivers *Yes              `json:"delivers,omitempty"`
	// File is a page of a site, whose bytes never pass through the code.
	File string `json:"file,omitempty"`
}

// Size is what counts toward RequestHeaders.
func (r *Request) Size() int {
	n := len(r.URL)
	for name, value := range r.Headers {
		n += len(name) + len(value)
	}
	return n
}

// ConnectionHeader says whether a header belongs to the connection, which Firstline makes. Neither the code
// nor the plugin's file can set one. With an encoding of its own choice the code would get an answer that
// nothing was taken out of.
func ConnectionHeader(name string) bool {
	switch name = http.CanonicalHeaderKey(name); name {
	case "Host", "Connection", "Upgrade", "Content-Length", "Transfer-Encoding", "Te", "Trailer", "Keep-Alive", "Expect", "Accept-Encoding":
		return true
	}
	return strings.HasPrefix(name, "Proxy-")
}

// Yes is what a service's answer looks like when it took a page: a 2xx, with these values in its
// JSON if there are any.
type Yes struct {
	JSON map[string]any `json:"json,omitempty"`
}

// Rows asks for a part of a table in the uploaded file.
type Rows struct {
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
	After   int64    `json:"after,omitempty"`
	Limit   int      `json:"limit,omitempty"`
}

// Answer is what became of an Ask. The bytes of a service's answer are beside it.
type Answer struct {
	Status  int               `json:"status,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Cookies are the values of Set-Cookie. Joined like other headers they can't be taken apart.
	Cookies []string `json:"cookies,omitempty"`
	After   int64    `json:"after,omitempty"` // seconds, from Retry-After
	Problem *Problem `json:"problem,omitempty"`
}

// These kinds of problems come out of fetch, where authors tell them apart. The rest are for the code
// to throw.
const (
	Private     = "private"
	Timeout     = "timeout"
	Unreachable = "unreachable"
	TooLarge    = "too_large"
)

// Problem is something that the code wanted to say. Its text is somebody else's, so Error doesn't
// repeat it: whoever shows it masks and shortens it first, and no log gets it by accident.
type Problem struct {
	Kind  string `json:"kind,omitempty"`
	Field string `json:"field,omitempty"`
	Text  string `json:"text,omitempty"`
	Code  int    `json:"code,omitempty"`
	After int64  `json:"after,omitempty"` // seconds
	// Ours means that fetch or expect threw it and the code didn't make it.
	Ours bool `json:"ours,omitempty"`
}

func (*Problem) Error() string { return "the plugin reported a problem" }

// Crash is a mistake in the code. Its text is for the plugin's own page and nothing else.
type Crash struct{ Text string }

func (*Crash) Error() string { return "the plugin has a mistake in it" }

// Raw is what a function returned, before anybody trusts it.
type Raw = json.RawMessage

// Opening is what a session begins with.
type Opening struct {
	Family string `json:"family"`
	Kind   string `json:"kind"` // as the code exports it, without the plugin's name
	// Kinds are all that the plugin's file has. The code exports these and nothing else, so that a
	// later release can give another name a meaning. Left out, it's Kind alone.
	Kinds []string `json:"kinds,omitempty"`
	// Settings are texts, numbers, true or false, by the type of their field, and nil for one
	// that's empty.
	Settings map[string]any `json:"settings,omitempty"`
	// Unread are the secrets that the code isn't given. Asking for one says so.
	Unread []string `json:"unread,omitempty"`
	// State is what an earlier session kept.
	State json.RawMessage `json:"state,omitempty"`
	// Tools are the names in the plugin's file, for that family.
	Tools []string `json:"tools,omitempty"`
	// Rows and File are only for the families that have an uploaded file or a site to publish.
	Rows bool `json:"rows,omitempty"`
	File bool `json:"file,omitempty"`
	// Now is a time that stands still, for a test of code that signs with it.
	Now time.Time `json:"now,omitzero"`
}
