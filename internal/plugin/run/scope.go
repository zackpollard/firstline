package run

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/redact"
)

// Reach is a place that requests may go to, and what Firstline adds to them there. In the texts
// {name} stands for a setting.
type Reach struct {
	// Host is what the plugin's file names: always https, and never private. It can begin with "*."
	// for every name below one, and a setting can be one part of it.
	Host string
	// Setting is the field whose address somebody enters: exactly its scheme, host and port.
	Setting string
	Headers map[string]string
	Basic   string // user and password, with a colon
}

// Verdict is what became of the one request that hands a page over. Firstline sends it, so this holds
// whatever the code says.
type Verdict int

const (
	// Unasked means that nothing of the page has left this server.
	Unasked Verdict = iota
	// Unknown means that it left, and nobody can tell whether it arrived.
	Unknown
	// No means that the service answered and didn't take it.
	No
	// Yes means that it did.
	Yes
)

// Report is what a call did, whatever came of it.
type Report struct {
	Page       Verdict
	PageStatus int // of the answer to that request
	Last       int // the status of the last answer, or 0 if the last request had none
	// Worked says that at least one request got a 2xx.
	Worked bool
	// Changed is the host that may have done something: it got a request other than a GET, and
	// didn't refuse the login. After that nobody should repeat the call by themselves.
	Changed string
}

// Scope is what one call may ask for, and what it did. It belongs to that call alone.
type Scope struct {
	// Entered makes the requests to addresses that somebody entered, by the rules of their family. It's
	// one of internal/outbound's, because that's where an answer's headers have a limit while they're
	// read. Go's own takes 10 MB of them, which are hundreds of megabytes in memory.
	Entered http.RoundTripper
	// Written makes those to a Host. Left out it's the usual way, which refuses private addresses.
	Written http.RoundTripper
	Network []Reach
	// Settings are all of them, for the addresses and headers in Network.
	Settings map[string]string
	// Hidden are values that Firstline fills in and the code isn't given.
	Hidden []string
	// Rows reads the uploaded file, and File opens a page of a site. Only few families have one.
	Rows func(context.Context, api.Rows) (json.RawMessage, error)
	File func(ctx context.Context, path string) (io.ReadCloser, int64, error)

	requests int
	read     int64
	hide     func(string) string

	mu     sync.Mutex // the connection reports from elsewhere
	report Report
}

// Report says what the call did. Call it once the call is over.
func (s *Scope) Report() Report {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.report
}

// untouched says whether the call can run again as if it never had.
func (s *Scope) untouched() bool {
	if s == nil {
		return true
	}
	r := s.Report()
	return r.Page == Unasked && r.Changed == ""
}

func (s *Scope) reset() {
	if s != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests, s.read, s.report = 0, 0, Report{}
	}
}

func (s *Scope) note(f func(*Report)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.report)
}

// written is for addresses that an author chose. It goes nowhere private, follows nothing, and uses
// each connection once, because Go repeats a GET by itself when an old connection breaks.
var written = sync.OnceValue(func() http.RoundTripper {
	return outbound.Client(outbound.Options{Timeout: api.RequestTime, PublicOnly: true, NoRedirects: true, Once: true}).Transport
})

func mistake(format string, a ...any) error { return &api.Crash{Text: fmt.Sprintf(format, a...)} }

func problem(kind, text string) (api.Answer, []byte, error) {
	return api.Answer{Problem: &api.Problem{Kind: kind, Text: text}}, nil, nil
}

// Send makes a request that Firstline itself has a reason for, by the same rules as the code's: a page
// in its plain form, once the code has failed. An error is a mistake in the plugin's file. It can follow
// a call on the same Scope, because what that one used up doesn't count here: code that asked too
// often is one of the reasons to send the plain form.
func (s *Scope) Send(ctx context.Context, r api.Request, body []byte) (api.Answer, []byte, error) {
	s.requests, s.read = 0, 0
	return s.serve(ctx, ctx, api.Ask{HTTP: &r}, body)
}

// serve does what the code asked for. The third thing that it returns is a mistake that only an
// author can make. It ends the call, so no catch hides it.
func (s *Scope) serve(whole, code context.Context, a api.Ask, body []byte) (api.Answer, []byte, error) {
	switch {
	case a.HTTP != nil && a.Rows == nil:
		return s.fetch(whole, code, a.HTTP, body)
	case a.Rows != nil && a.HTTP == nil && s != nil && s.Rows != nil:
		out, err := s.Rows(code, *a.Rows)
		if err != nil {
			return problem("other", "this part of the file can't be read")
		}
		if len(out) > api.AnswerSize {
			return problem(api.TooLarge, "these rows are too large. Ask for fewer")
		}
		return api.Answer{}, out, nil
	}
	return api.Answer{}, nil, mistake("it asked for something that this family doesn't have")
}

func (s *Scope) fetch(whole, code context.Context, r *api.Request, body []byte) (api.Answer, []byte, error) {
	if s == nil || s.Entered == nil {
		return api.Answer{}, nil, mistake("fetch: this family can't send requests")
	}
	if s.requests++; s.requests > api.Requests {
		return api.Answer{}, nil, mistake("it sent more than %d requests in one call", api.Requests)
	}
	if r.Size() > api.RequestHeaders {
		return api.Answer{}, nil, mistake("fetch: the address and the headers have more than 64 KB")
	}
	to, u, err := s.reach(r.URL)
	if err != nil {
		return api.Answer{}, nil, err
	}
	header, err := s.header(r.Headers)
	if err != nil {
		return api.Answer{}, nil, err
	}
	if field, ok := s.add(header, to); !ok {
		return api.Answer{Problem: &api.Problem{Kind: "invalid", Text: "it has a character that can't be sent. Enter it again", Field: field}}, nil, nil
	}
	if !slices.Contains(api.ValuesOf[api.FetchOptions]("method"), r.Method) {
		return api.Answer{}, nil, mistake("fetch: this method isn't one that it takes")
	}
	req := &http.Request{Method: r.Method, URL: u, Host: u.Host, Header: header, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	if len(body) == 0 && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch) {
		req.Body = http.NoBody // says "Content-Length: 0", which some want to see
	}
	if r.File != "" {
		if s.File == nil {
			return api.Answer{}, nil, mistake("file: this family has none")
		}
		if req.Body, req.ContentLength, err = s.File(code, r.File); err != nil {
			return api.Answer{}, nil, mistake("file: there's no %.200q", r.File)
		}
	}
	// A connection that's used once can't repeat a request by itself.
	req.Close = true
	return s.send(whole, code, to, req, r.Delivers)
}

// send makes one request, and finds out what it did.
func (s *Scope) send(whole, code context.Context, to *Reach, req *http.Request, delivers *api.Yes) (api.Answer, []byte, error) {
	ctx := code
	if delivers != nil {
		if page := s.Report().Page; page == Unknown || page == Yes {
			req.Body.Close()
			return api.Answer{}, nil, mistake("fetch: this page was handed over already. Only one request says delivers")
		}
		// The page may use the time that the code has no part of.
		ctx = whole
	}
	ctx, cancel := context.WithTimeout(ctx, api.RequestTime)
	defer cancel()
	changes := req.Method != http.MethodGet && req.Method != http.MethodHead
	s.note(func(r *Report) {
		r.Last = 0
		if delivers != nil {
			r.Page, r.PageStatus = Unasked, 0
		}
	})
	req = req.WithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
		s.note(func(r *Report) { // from here on it may arrive
			if delivers != nil {
				r.Page = Unknown
			}
			if changes {
				r.Changed = req.URL.Host
			}
		})
	}}))
	before := s.Report().Changed
	through := s.Entered
	if to.Host != "" {
		if through = s.Written; through == nil {
			through = written()
		}
	}
	res, err := through.RoundTrip(req)
	if err != nil {
		switch {
		case errors.Is(err, outbound.ErrPrivate):
			return problem(api.Private, outbound.ErrPrivate.Error())
		case errors.Is(err, outbound.ErrLocal):
			return problem(api.Private, outbound.ErrLocal.Error())
		case ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded):
			return problem(api.Timeout, "it took too long")
		case strings.Contains(err.Error(), "response headers exceeded"): // Go has no other name for it
			return problem(api.TooLarge, tooLarge)
		}
		return problem(api.Unreachable, "it didn't answer")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 {
		return problem(api.Unreachable, "its answer makes no sense")
	}
	good := res.StatusCode < 300
	s.note(func(r *Report) {
		r.Last = res.StatusCode
		r.Worked = r.Worked || good
		if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			r.Changed = before
		}
		if delivers != nil {
			r.PageStatus = res.StatusCode
			switch {
			case !good:
				r.Page = No
			case delivers.JSON == nil:
				r.Page = Yes // whatever happens to the rest of the answer
			}
		}
	})
	return s.receive(res, good, delivers)
}

const tooLarge = "its answer is too large"

// receive reads an answer up to its limits, and takes the login out if it repeats that.
func (s *Scope) receive(res *http.Response, good bool, delivers *api.Yes) (api.Answer, []byte, error) {
	out := api.Answer{Status: res.StatusCode, Headers: map[string]string{}, After: after(res.Header.Get("Retry-After"))}
	size := 0
	for name, values := range res.Header {
		value := strings.Join(values, ", ")
		size += len(name) + len(value)
		out.Headers[strings.ToLower(name)] = s.masked(value)
	}
	if size > api.AnswerHeaders {
		return problem(api.TooLarge, tooLarge)
	}
	most := min(int64(api.AnswerSize-size), api.AnswersSize-s.read)
	raw, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	s.read += int64(size + len(raw))
	if int64(len(raw)) > most {
		return problem(api.TooLarge, tooLarge)
	}
	if err != nil {
		return problem(api.Unreachable, "its answer broke off")
	}
	if good && delivers != nil && delivers.JSON != nil {
		s.note(func(r *Report) {
			if r.Page = No; holds(raw, delivers.JSON) {
				r.Page = Yes
			}
		})
	}
	for _, cookie := range res.Header.Values("Set-Cookie") {
		out.Cookies = append(out.Cookies, s.masked(cookie))
	}
	return out, []byte(s.masked(string(raw))), nil
}

// shortestHidden keeps a short value from cutting pieces out of every answer.
const shortestHidden = 8

// masked takes out what the code isn't given. It knows the usual ways to write a value and not every
// one, so this helps against accidents and not against a server that wants to tell.
func (s *Scope) masked(text string) string {
	if s.hide == nil {
		var values []string
		for _, v := range s.Hidden {
			if len(v) >= shortestHidden {
				values = append(values, v)
			}
		}
		for _, r := range s.Network {
			// The user's name alone is no secret, and is in many answers.
			if login, ok := s.fill(r.Basic); ok && len(login) >= shortestHidden {
				values = append(values, base64.StdEncoding.EncodeToString([]byte(login)))
			}
		}
		s.hide = func(text string) string { return text }
		if len(values) > 0 {
			s.hide = redact.Spellings(values...).Mask
		}
	}
	return s.hide(text)
}

// reach finds out where an address leads and whether that's allowed. It's strict about anything that a
// server could read in another way than Firstline.
func (s *Scope) reach(address string) (*Reach, *url.URL, error) {
	for _, c := range []byte(address) {
		if c <= ' ' || c >= 0x7f || c == '\\' {
			return nil, nil, mistake("fetch: a character in the address has to be encoded. Use encodeURIComponent or form for what's put into it")
		}
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, nil, mistake("fetch: this isn't an address with http or https")
	}
	if u.User != nil || strings.Contains(address, "#") {
		return nil, nil, mistake("fetch: an address can't have a login or a # in it")
	}
	for part := range strings.FieldsFuncSeq(u.Path, func(r rune) bool { return r == '/' || r == '\\' }) {
		// Some servers drop what follows a semicolon.
		if name, _, _ := strings.Cut(part, ";"); name == "." || name == ".." {
			return nil, nil, mistake("fetch: the address has %q in its path. Use encodeURIComponent for what's put into it", name)
		}
	}
	for i := range s.Network {
		if s.leads(&s.Network[i], u) {
			return &s.Network[i], u, nil
		}
	}
	return nil, nil, mistake("fetch: %.200s isn't in network", u.Host)
}

// leads says whether an address is at a place.
func (s *Scope) leads(r *Reach, u *url.URL) bool {
	if r.Host == "" {
		at, err := url.Parse(s.Settings[r.Setting])
		return err == nil && r.Setting != "" && at.Hostname() != "" && origin(at) == origin(u)
	}
	name, below := strings.CutPrefix(r.Host, "*.")
	at, err := url.Parse("https://" + s.host(name))
	if err != nil || at.Hostname() == "" {
		return false
	}
	if below {
		prefix, ok := strings.CutSuffix(strings.ToLower(u.Hostname()), "."+strings.ToLower(at.Hostname()))
		return ok && prefix != "" && u.Scheme == "https" && port(u) == port(at)
	}
	return origin(at) == origin(u)
}

var hole = regexp.MustCompile(`\{(\w+)\}`)

// label is one part of a name, so a setting can't lead to a domain that the file doesn't name.
var label = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func (s *Scope) host(name string) string {
	return hole.ReplaceAllStringFunc(name, func(m string) string {
		if v := s.Settings[m[1:len(m)-1]]; label.MatchString(v) {
			return v
		}
		return " " // which no address has
	})
}

func origin(u *url.URL) string {
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port(u))
}

func port(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	return map[string]string{"http": "80", "https": "443"}[u.Scheme]
}

// theirs are headers that belong to the connection, which Firstline makes. With an encoding of its own
// choice the code would get an answer that nothing was taken out of.
var theirs = []string{"Host", "Connection", "Upgrade", "Content-Length", "Transfer-Encoding", "Te", "Trailer", "Keep-Alive", "Expect", "Accept-Encoding"}

func (s *Scope) header(given map[string]string) (http.Header, error) {
	if len(given) > api.HeaderCount {
		return nil, mistake("fetch: it has more than %d headers", api.HeaderCount)
	}
	out := http.Header{}
	for name, value := range given {
		if !token(name) || !fieldValue(value) {
			return nil, mistake("fetch: a header has a character that isn't allowed there")
		}
		name = http.CanonicalHeaderKey(name)
		if slices.Contains(theirs, name) || strings.HasPrefix(name, "Proxy-") {
			return nil, mistake("fetch: Firstline sets the header %s itself", name)
		}
		if _, twice := out[name]; twice {
			return nil, mistake("fetch: it has the header %s twice", name)
		}
		out.Set(name, value)
	}
	return out, nil
}

// add puts in what the plugin's file says, which wins over what the code set. If that can't be sent,
// it returns the setting that's at fault.
func (s *Scope) add(h http.Header, to *Reach) (field string, ok bool) {
	headers := map[string]string{}
	for name, text := range to.Headers {
		if v, ok := s.fill(text); ok {
			headers[name] = v
		}
	}
	if login, ok := s.fill(to.Basic); ok && to.Basic != "" {
		headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte(login))
	}
	for name, v := range headers {
		if !fieldValue(v) { // a login that was copied with the end of its line
			if m := hole.FindStringSubmatch(to.Headers[name]); m != nil {
				field = m[1]
			}
			return field, false
		}
		h.Set(name, v)
	}
	return "", true
}

// fill puts settings into a text. It says no if the text has some and all of them are empty: then
// there's no login, and half a header would be refused.
func (s *Scope) fill(text string) (string, bool) {
	any, filled := false, false
	out := hole.ReplaceAllStringFunc(text, func(m string) string {
		v := s.Settings[m[1:len(m)-1]]
		any, filled = true, filled || v != ""
		return v
	})
	return out, !any || filled
}

func token(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		return !letter && !strings.ContainsRune("!#$%&'*+-.^_`|~", r)
	})
}

func fieldValue(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' && r != '\t' || r == 0x7f })
}

// after reads how long a service wants to be left alone, in seconds. It can be a date.
func after(v string) int64 {
	n, err := strconv.ParseInt(v, 10, 64)
	if errors.Is(err, strconv.ErrSyntax) {
		at, err := http.ParseTime(v)
		if err != nil {
			return 0
		}
		n = int64((time.Until(at) + time.Second - 1) / time.Second)
	}
	return min(max(0, n), longestAfter)
}

// longestAfter is a day. Nobody should be silent for longer because a service said so.
const longestAfter = 24 * 60 * 60

// holds says whether JSON is an object with these values. What else is in it doesn't matter. The
// service and the code can agree on something large and deep, so this reads each byte once however deep
// it goes, and keeps nothing of what isn't wanted.
func holds(raw []byte, want map[string]any) bool {
	r := &reader{json.NewDecoder(bytes.NewReader(raw)), raw}
	yes, err := r.object(want)
	if err != nil {
		return false
	}
	_, err = r.Token()
	return yes && errors.Is(err, io.EOF)
}

type reader struct {
	*json.Decoder
	raw []byte
}

// next is the first character of the next value.
func (r *reader) next() byte {
	if left := bytes.TrimLeft(r.raw[r.InputOffset():], " \t\r\n:"); len(left) > 0 {
		return left[0]
	}
	return 0
}

// object compares the next value, and is behind it afterwards. An error means that it isn't JSON.
func (r *reader) object(want map[string]any) (bool, error) {
	if r.next() != '{' {
		return false, r.Decode(&json.RawMessage{})
	}
	if _, err := r.Token(); err != nil {
		return false, err
	}
	found := map[string]bool{}
	var v json.RawMessage
	for r.More() {
		t, err := r.Token()
		if err != nil {
			return false, err
		}
		name, _ := t.(string)
		w, wanted := want[name]
		if in, ok := w.(map[string]any); ok {
			if found[name], err = r.object(in); err != nil {
				return false, err
			}
			continue
		}
		plain := r.next() != '{' && r.next() != '['
		if err := r.Decode(&v); err != nil {
			return false, err
		}
		if wanted { // none of the values that can be wanted is a list
			var got any
			found[name] = plain && json.Unmarshal(v, &got) == nil && got == w
		}
	}
	all := true
	for name := range want {
		all = all && found[name]
	}
	_, err := r.Token()
	return all, err
}
