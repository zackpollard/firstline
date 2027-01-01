package author

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/fit"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Once is one call of the code with the real service.
type Once struct {
	Call  string // such as lockers.fetch
	Input *string
	// Settings are what was entered, and FromFile names those that came from a file. Ask gets the secrets that
	// aren't in there, by the label of their field.
	Settings map[string]string
	FromFile []string
	Ask      func(label string, required bool) (string, error)
	// Show includes logins, successful answers and the value that comes of them.
	Show bool
}

// Try makes one call, and writes down what happens. Only Show includes the login.
func (p Plugin) Try(ctx context.Context, o Once, out io.Writer) error {
	call := o.Call
	if strings.Count(call, ".") == 2 {
		call = strings.TrimPrefix(call, p.ID+".")
	}
	kind, fn, _ := strings.Cut(call, ".")
	v, err := p.function(kind, fn)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(o.Settings)) {
		f, ok := v.Field(name)
		if !ok {
			return fmt.Errorf("there's no field called %s in %s", file.Quote(name), Manifest)
		}
		if f.Type == "secret" && !slices.Contains(o.FromFile, name) {
			return fmt.Errorf("leave out %s. You're asked for it, so that it stays out of what your shell remembers", name)
		}
	}
	host := p.host()
	defer host.Close()
	w := &witness{out: out, logins: logins{show: o.Show}}
	var h heard
	code := fit.New(host, p.File, fit.Options{Ran: h.run, AuthorText: w.words, Hosts: func(integration.Runtime) http.RoundTripper { return w.between(run.Written()) }})
	defer code.Close()
	d := code.SecretStores()[p.nth(v)]
	c, err := storeCall(d, fn, o.Input)
	if err != nil {
		return err
	}
	settings := maps.Clone(o.Settings)
	if settings == nil {
		settings = map[string]string{}
	}
	for _, f := range v.Fields {
		if _, given := settings[f.Name]; f.Type == "secret" && !given {
			if settings[f.Name], err = o.Ask(f.Label, f.Required); err != nil {
				return err
			}
		}
	}
	w.add(d.Secrets(settings)...)
	// The rules for what somebody enters are those of a server, whose admin may point it into their own network.
	client := outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: api.RequestTime})
	got, err := c(ctx, integration.NewRuntime(&http.Client{Transport: w.between(client.Transport)}, clock.System, nil), settings)
	// A later request can tell us that something in an earlier answer was a session token.
	for _, line := range w.trace {
		w.say("%s%s", line.prefix, w.preview(line.text))
	}
	if h.said != "" {
		w.say("\nconsole.log\n  %s", strings.ReplaceAll(strings.TrimRight(w.mask(h.said), "\n"), "\n", "\n  "))
	}
	if err != nil {
		return errors.New(w.mask(p.reason(err)))
	}
	w.say("")
	switch got := got.(type) {
	case nil:
		w.say("It works.")
	case []secretstores.StoreKey:
		w.say("It lists %d.", len(got))
		for _, k := range got {
			w.say("  %s", strings.TrimSpace(domain.Visible(w.mask(k.Key))+"  "+w.mask(k.Name)))
		}
	case string:
		switch {
		case got == "":
			w.say("It returns \"\", so Firstline says that the store has no value for this one or doesn't show it.")
		case o.Show:
			w.say("%s", got)
		default:
			w.say("It returns a value of %d characters. With --show you see it.", len([]rune(got)))
		}
	}
	return w.err
}

// witness keeps each request and its answer until it knows which values to hide.
type witness struct {
	mu  sync.Mutex
	out io.Writer
	err error
	logins
	trace []line
}

type line struct{ prefix, text string }

func (w *witness) note(prefix, text string) {
	w.trace = append(w.trace, line{prefix, text})
}

func (w *witness) headers(h http.Header, answer bool) {
	for _, name := range slices.Sorted(maps.Keys(h)) {
		for _, value := range h[name] {
			if w.header(name, value) {
				value = "[redacted]"
			} else if answer && !w.show {
				continue
			}
			w.note("  "+name+": ", value)
		}
	}
}

func (w *witness) say(format string, a ...any) {
	if _, err := fmt.Fprintf(w.out, format+"\n", a...); w.err == nil {
		w.err = err
	}
}

// mostShown is how much of a body somebody sees.
const mostShown = 4000

func (w *witness) preview(text string) string {
	text = w.mask(text)
	cut := ""
	if len(text) > mostShown {
		text, cut = strings.ToValidUTF8(text[:mostShown], ""), " …"
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = domain.Visible(strings.TrimRight(lines[i], "\r"))
	}
	return strings.Join(lines, "\n    ") + cut
}

func (w *witness) between(next http.RoundTripper) http.RoundTripper { return watched{w, next} }

type watched struct {
	*witness
	next http.RoundTripper
}

func (w watched) RoundTrip(req *http.Request) (*http.Response, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.note("\n"+req.Method+" ", req.URL.String())
	w.headers(req.Header, false)
	if req.Body != nil {
		body, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(body) > 0 {
			w.note("    ", string(body))
			req.Body = io.NopCloser(bytes.NewReader(body))
		} else {
			req.Body = http.NoBody
		}
	}
	res, err := w.next.RoundTrip(req)
	if err != nil {
		w.note("  no answer: ", err.Error())
		return nil, err
	}
	// Firstline reads no more than that of it.
	body, broken := io.ReadAll(io.LimitReader(res.Body, api.AnswerSize+1))
	w.note(fmt.Sprintf("  %d, ", res.StatusCode), sizeOf(body, res.Header.Get("Content-Type")))
	w.headers(res.Header, true)
	if len(body) > 0 && (w.show || res.StatusCode >= 300) {
		w.note("    ", string(body))
	}
	rest := io.Reader(bytes.NewReader(body))
	if broken != nil {
		rest = io.MultiReader(rest, failing{broken})
	}
	res.Body = both{rest, res.Body}
	return res, nil
}

func sizeOf(body []byte, kind string) string {
	switch kind = domain.Visible(kind); {
	case len(body) == 0:
		return "with nothing in it"
	case len(body) > api.AnswerSize:
		return "too large for Firstline, which reads up to 2 MB"
	case kind == "":
		return fmt.Sprintf("%d bytes", len(body))
	}
	return fmt.Sprintf("%d bytes of %s", len(body), kind)
}

type failing struct{ error }

func (f failing) Read([]byte) (int, error) { return 0, f.error }

type both struct {
	io.Reader
	io.Closer
}
