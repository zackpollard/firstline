// Package web reads public pages as text for a model. What a page says is data from outside, and
// so are its title and address: mask them and mark them as untrusted before a model sees them.
package web

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html/charset"

	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/version"
)

const (
	MaxText = 46 << 10 // bytes of text in one answer, which leaves room for what goes before it
	MaxFind = 200      // characters of the words to find

	maxPage      = 5 << 20
	maxError     = 4 << 10 // of the text that comes with an error
	maxRedirects = 5
)

type Options struct {
	// Client asks for the pages. Without one, it's a client that only connects to public addresses.
	Client *http.Client
	// Timeout is for a whole page, 30 seconds if it isn't given.
	Timeout time.Duration
}

type Reader struct{ client http.Client }

func New(o Options) *Reader {
	if o.Timeout == 0 {
		o.Timeout = 30 * time.Second
	}
	if o.Client == nil {
		o.Client = outbound.Client(outbound.Options{Timeout: o.Timeout, PublicOnly: true, Redirects: true})
	}
	r := &Reader{client: *o.Client}
	r.client.Timeout, r.client.Jar = o.Timeout, nil
	return r
}

type Request struct {
	URL string
	// Find asks only for what's around these words, in any letter case.
	Find string
	// Offset is where in the text to start: Next of the page before.
	Offset int
	// Allow is asked about each address that a page sends us on to, in its normal form. Its error
	// comes back as it is. Nil allows all that are public.
	Allow func(address string) error
	// Mask runs before selecting passages, so a cut cannot reveal half a secret.
	Mask func(string) string
}

// Page is what a page says. Positions in its text are in bytes.
type Page struct {
	Address string // where the text came from in the end, in its normal form
	Title   string
	Status  int
	Type    string // such as text/html
	Text    string // or the passages around what was to be found
	Offset  int
	Next    int    // where to go on, or 0 at the end
	Length  int    // of the whole text
	Matches int    // from Offset on
	Note    string // what the text is missing, in Firstline's own words
}

// Read asks for one page. An error is in words for the model, and holds nothing that the page said.
// It's Refused if nothing was sent.
func (r *Reader) Read(ctx context.Context, q Request) (Page, error) {
	address, err := Normal(q.URL)
	if err != nil {
		return Page{}, err
	}
	find := Clean(q.Find)
	if utf8.RuneCountInString(find) > MaxFind {
		return Page{}, refuse("The words to find have more than %d characters. A few of them are enough.", MaxFind)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return Page{}, refuse("That isn't a web address.")
	}
	req.Header.Set("User-Agent", "Firstline/"+version.Version+" (+https://github.com/zackpollard/firstline)")
	req.Header.Set("Accept", "text/html, text/markdown, text/plain, */*;q=0.8")
	req.Header.Set("Accept-Language", "en, *;q=0.5")

	asked := req.URL.Hostname()
	var notAllowed error
	client := r.client
	client.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		next.Header.Del("Referer") // it tells the next site what was asked of this one
		if len(via) > maxRedirects {
			return failure(asked + " keeps sending us on to other addresses.")
		}
		if next.URL.Scheme != "https" && via[len(via)-1].URL.Scheme == "https" {
			return failure(asked + " sends us on from https to http, where anybody on the way could change the page.")
		}
		to, err := Normal(next.URL.String())
		if err != nil {
			return failure(asked + " sends us on to another address. " + err.Error())
		}
		if q.Allow != nil {
			if notAllowed = q.Allow(to); notAllowed != nil {
				return notAllowed
			}
		}
		next.URL, _ = url.Parse(to)
		next.Host = ""
		asked = next.URL.Hostname()
		return nil
	}
	resp, err := client.Do(req)
	if notAllowed != nil {
		return Page{}, notAllowed
	}
	if err != nil {
		return Page{}, explain(asked, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPage))
	if err != nil {
		return Page{}, explain(asked, err)
	}
	return read(resp, body, find, max(0, q.Offset), q.Mask)
}

func read(resp *http.Response, body []byte, find string, offset int, mask func(string) string) (Page, error) {
	var notes []string
	note := func(format string, args ...any) { notes = append(notes, fmt.Sprintf(format, args...)) }
	if len(body) == maxPage && resp.ContentLength != maxPage {
		note("Only the first %d MB were read.", maxPage>>20)
		body = wholeLetters(body)
	}
	from := resp.Request.URL
	p := Page{Status: resp.StatusCode, Type: mediaType(resp.Header.Get("Content-Type"), body)}
	p.Address = from.String()
	if what := unreadable(p.Type); what != "" {
		if p.Status < 400 {
			return p, failure(fmt.Sprintf("HTTP %d at %s returned %s, which can't be read as text.", p.Status, p.Address, what))
		}
		p.Note = "What came with the error is " + what + "."
		return p, nil
	}
	text := strings.TrimPrefix(decode(body, resp.Header.Get("Content-Type")), "\uFEFF")
	marked := p.Type == "text/markdown" || p.Type == "text/x-markdown" ||
		slices.Contains([]string{".md", ".mdx", ".markdown"}, strings.ToLower(path.Ext(from.Path)))
	if p.Type == "text/html" || p.Type == "application/xhtml+xml" {
		d, err := readable(text, from, parseTime)
		if err != nil {
			return Page{}, failure("The HTML of this page is too broken to read. Look for another page that says the same.")
		}
		marked, text, p.Title = true, d.text, d.title
		if d.cut {
			note("The page is too long or too tangled to write out, and the end is missing.")
		}
		if d.drawn && p.Status < 400 {
			note("There's almost no text in this page. Scripts probably draw it in a browser, and they don't run here. Look for another page that says the same.")
		}
	} else {
		text = Clean(text)
	}

	if mask != nil {
		text = mask(text)
		p.Title = mask(p.Title)
	}
	var heads []heading
	var code []block
	if marked {
		heads, code = outline(text)
		if p.Title == "" && len(heads) > 0 {
			p.Title = short(heads[0].text, 200)
		}
	}
	p.Title = short(p.Title, 200)
	p.Length = len(text)
	switch p.Offset = start(text, offset); {
	case strings.TrimSpace(text) == "":
		note("The page has no text.")
	case p.Status >= 400:
		p.Offset, p.Text = 0, text
		if len(text) > maxError {
			p.Text = text[:breakAt(text[:maxError])]
			note("Only the start of what came with the error is here.")
		}
	case offset >= len(text):
		note("The text ends before that offset.")
	case find != "":
		p.Text, p.Matches, p.Next = passages(text, regexp.MustCompile("(?i)"+regexp.QuoteMeta(find)), p.Offset, heads, code)
		switch p.Matches {
		case mostMatches:
			note("There are more matches than were counted. Longer words to find would help.")
		case 0:
			note("No matches from this offset. Try fewer words or read the page without find.")
		}
	default:
		to := cut(text, p.Offset, code)
		p.Text = text[p.Offset:to]
		if to < len(text) {
			p.Next = to
		}
	}
	p.Note = strings.Join(notes, " ")
	return p, nil
}

// wholeLetters leaves out a letter that the limit cut in half. With it, the text wouldn't be taken for UTF-8.
func wholeLetters(body []byte) []byte {
	for i := 1; i < utf8.UTFMax && i <= len(body); i++ {
		if last := body[len(body)-i:]; utf8.RuneStart(last[0]) {
			if !utf8.FullRune(last) {
				return body[:len(body)-i]
			}
			break
		}
	}
	return body
}

// failure is why a page couldn't be read, after somebody was asked for it.
type failure string

func (f failure) Error() string { return string(f) }

// explain says what went wrong in words that no site has a part in. The error itself can hold
// what a site sent, or the address of the resolver here.
func explain(host string, err error) error {
	if f, ok := errors.AsType[failure](err); ok {
		return f
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if slow, ok := errors.AsType[net.Error](err); ok && slow.Timeout() || errors.Is(err, context.DeadlineExceeded) {
		return failure(host + " didn't send the page in time.")
	}
	if errors.Is(err, outbound.ErrPrivate) {
		return failure(host + " leads to a private address. " + useInstead)
	}
	if name, ok := errors.AsType[*net.DNSError](err); ok {
		if name.IsNotFound {
			return failure("There's no host called " + host + ".")
		}
		return failure("The name " + host + " couldn't be looked up.")
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return failure(host + " has no valid certificate, so the page could come from somebody else.")
	}
	if _, ok := errors.AsType[*net.OpError](err); ok {
		return failure(host + " can't be reached.")
	}
	return failure(host + " didn't send a proper answer.")
}

// mediaType is what the site says that this is, or what it looks like if the site doesn't know.
func mediaType(header string, body []byte) string {
	media, params, _ := mime.ParseMediaType(header)
	looks, _, _ := strings.Cut(http.DetectContentType(body), ";")
	switch {
	case media == "" || strings.HasSuffix(media, "/octet-stream"):
		return looks
	case media == "text/plain" && params["charset"] == "" && unreadable(looks) != "":
		return looks
	}
	return media
}

// texts are types that are text without saying so.
var texts = []string{"json", "xml", "yaml", "x-yaml", "toml", "x-toml", "javascript", "x-javascript", "ecmascript", "x-sh", "x-shellscript",
	"x-ndjson", "ndjson", "jsonl", "json5", "graphql", "sql", "x-httpd-php", "x-perl", "x-python"}

// unreadable says what a type is if it isn't text. The site's own words for it stay out.
func unreadable(media string) string {
	kind, name, _ := strings.Cut(media, "/")
	switch {
	case kind == "text":
		return ""
	case name == "pdf":
		return "a PDF document"
	case kind == "image":
		return "an image"
	case kind == "audio" || kind == "video":
		return "a recording"
	}
	if _, last, ok := strings.Cut(name, "+"); slices.Contains(texts, name) || ok && slices.Contains(texts, last) {
		return ""
	}
	for _, archive := range []string{"zip", "tar", "7z", "rar", "java-archive"} {
		if strings.Contains(name, archive) {
			return "an archive"
		}
	}
	return "a file that isn't text"
}

// decode returns the text of a page whatever its letters are written in.
func decode(body []byte, contentType string) string {
	encoding, name, certain := charset.DetermineEncoding(body, contentType)
	// It only looks at the start, and takes a page without other letters there for a Western one.
	if guess := !certain && name == "windows-1252"; !guess || !utf8.Valid(body) {
		if plain, err := encoding.NewDecoder().Bytes(body); err == nil {
			body = plain
		}
	}
	return strings.ToValidUTF8(string(body), "\uFFFD")
}

func (p Page) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP %d • %s\n%s\n%d bytes, starting at %d.", p.Status, p.Address, p.Title, p.Length, p.Offset)
	if p.Matches > 0 {
		fmt.Fprintf(&b, " %d matches.", p.Matches)
	}
	if p.Next > 0 {
		fmt.Fprintf(&b, " Continue with offset %d.", p.Next)
	}
	if p.Note != "" {
		b.WriteString(" " + p.Note)
	}
	b.WriteString("\n\n" + p.Text)
	return b.String()
}
