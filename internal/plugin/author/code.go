package author

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/integration/integrationtest"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/fit"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/secretstorestest"
)

// host runs code on the author's computer. A Mac can't lock its process, and neither can Windows. That's fine for
// somebody's own folder, and not for a file that they may have from anybody.
func (p Plugin) host() *run.Host {
	h := run.NewHost()
	h.AllowUnlocked(p.folder)
	return h
}

// heard is what the runs of some code said, besides what its caller gets.
type heard struct {
	mu      sync.Mutex
	crashes []string
	said    string
	told    bool
}

func (h *heard) run(r fit.Ran) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Crash != "" && !slices.Contains(h.crashes, r.Crash) {
		h.crashes = append(h.crashes, r.Crash)
	}
	h.said += r.Said
	h.told = h.told || r.Told
}

// wrong is a mistake in the code that doesn't show in what its caller got.
func (h *heard) wrong() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.crashes) > 0 {
		return errors.New("there's a mistake in the code\n" + h.crashes[0])
	}
	if h.told {
		return errors.New("what the code says has a secret in it, in console.log, a problem or a mistake. Firstline takes it out there, but it can't know every way to write one")
	}
	return nil
}

// reason is an error the way that the author needs it. They have no page of the plugin to look at.
func (p Plugin) reason(err error) string {
	if crash, ok := errors.AsType[*api.Crash](err); ok {
		return "there's a mistake in the code\n" + crash.Text
	}
	if errors.Is(err, run.ErrUnlocked) {
		return "this computer can't lock the process of a plugin, so only the code in a folder of your own runs here. Firstline's container image can do it"
	}
	if errors.Is(err, run.ErrGone) {
		return run.ErrGone.Error()
	}
	return strings.TrimPrefix(err.Error(), p.Name+": ")
}

// testCode runs what every plugin with code has to do, and then the author's own tests.
func (p Plugin) testCode(ctx context.Context, out *report) {
	host := p.host()
	defer host.Close()
	var all heard
	var examples logins
	code := fit.New(host, p.File, fit.Options{Ran: all.run, AuthorText: examples.words, Hosts: integration.Runtime.Transport})
	defer code.Close()
	stores := code.SecretStores()
	for _, d := range stores {
		examples.add(d.Secrets(d.Example)...)
	}
	if err := code.Check(ctx); err != nil {
		out.fail(Code, examples.mask(p.reason(err)))
		return // nothing else would work either
	}
	for _, d := range stores {
		all = heard{}
		problems := secretstorestest.ProblemsContext(ctx, d)
		if ctx.Err() != nil {
			return
		}
		if err := all.wrong(); err != nil {
			problems = append(problems, err.Error()+"\nThat was with a service that can't be reached, refuses or breaks off")
		}
		out.all(strings.TrimPrefix(d.Kind, p.ID+".")+" with a service that fails", problems)
	}
	works := map[string]bool{}
	for _, t := range p.Tests {
		if t.Call == "" {
			continue
		}
		said, problems := p.testCall(ctx, host, t)
		if ctx.Err() != nil {
			return
		}
		out.all(t.Name, problems)
		if said != "" {
			out.add("log", said)
		}
		works[t.Call] = works[t.Call] || t.Problem == "" // one that failed says so itself
	}
	if !p.folder {
		return // a packed file has no tests
	}
	for _, v := range p.Provides {
		for _, fn := range api.FamilyOf(v.Family).Functions {
			if call := v.Kind + "." + fn.Name; !works[call] {
				out.fail(call, "no test in tests/ shows that it works. Add one with an answer from the real service")
			}
		}
	}
}

// testCall runs one test, and then the same call once more with what it kept, and with everything that can go
// wrong on the way.
func (p Plugin) testCall(ctx context.Context, host *run.Host, t Recorded) (said string, problems []string) {
	one := func(format string, a ...any) (string, []string) { return said, []string{fmt.Sprintf(format, a...)} }
	kind, fn, _ := strings.Cut(t.Call, ".")
	v, err := p.function(kind, fn)
	if err != nil {
		return one("call: %s", err)
	}
	for name := range t.Settings {
		if _, ok := v.Field(name); !ok {
			return one("settings: there's no field called %s", file.Quote(name))
		}
	}
	var h heard
	var hide logins
	code := fit.New(host, p.File, fit.Options{Ran: h.run, AuthorText: hide.words, Hosts: integration.Runtime.Transport, Now: t.Now, State: t.State})
	defer code.Close()
	d := code.SecretStores()[p.nth(v)]
	settings := maps.Clone(v.Example)
	if settings == nil {
		settings = map[string]string{}
	}
	maps.Copy(settings, t.Settings)
	hide.add(d.Secrets(settings)...)
	for _, a := range t.Answers {
		for name, value := range a.Headers {
			hide.header(name, value)
		}
		for name, values := range a.AnswerHeaders {
			for _, value := range values {
				hide.header(name, value)
			}
		}
	}
	defer func() {
		said = hide.mask(said)
		for i, problem := range problems {
			problems[i] = hide.mask(problem)
		}
	}()
	c, err := storeCall(d, fn, t.Input)
	if err != nil {
		return one("input: %s", err)
	}

	service := newReplay(t.Answers, &hide)
	again := func(refuses []string) (asked []string, wrong error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		service.begin(refuses)
		h = heard{}
		got, err := c(ctx, (&integrationtest.Server{Works: service, Good: 1 << 20}).Runtime(nil), settings)
		if service.wrong != "" {
			return service.asked, errors.New(service.wrong)
		}
		if err := h.wrong(); err != nil {
			return service.asked, err
		}
		if err != nil {
			err = errors.New(p.reason(err))
		}
		return service.asked, t.compare(got, err, &hide)
	}
	first, err := again(nil)
	said = h.said // the same comes again each time
	if err != nil {
		return one("%s", err)
	}
	// One with a state of its own is about that one alone.
	if t.Problem == "" && t.State == nil {
		second, err := again(nil)
		if err != nil {
			return one("once more, with what it kept in state: %s", err)
		}
		signIn := slices.DeleteFunc(first, func(line string) bool { return slices.Contains(second, line) })
		if len(signIn) > 0 {
			if _, err := again(signIn); err != nil {
				return one("once more, with a sign-in in state that has run out (everything gets a 401 until %s): %s", signIn[0], err)
			}
		}
	}
	if unused := service.unused(); unused != "" {
		return one("nothing asks for %s, so take that answer out", unused)
	}
	if t.Problem != "" || t.State != nil {
		return said, nil
	}
	h = heard{}
	s := secretstorestest.Service{Settings: settings, Only: fn, New: func() http.Handler {
		code.Forget()
		return newReplay(t.Answers, &hide)
	}}
	if t.Input != nil {
		s.Key = *t.Input
	}
	if fn == "fetch" {
		_ = json.Unmarshal(t.Returns, &s.Value) // compare has seen that it's a text
	}
	problems = secretstorestest.ServiceProblemsContext(ctx, d, s)
	if err := h.wrong(); err != nil {
		problems = append(problems, err.Error()+"\nThat was with these answers, and something that goes wrong on the way")
	}
	return said, problems
}

// function finds what a test or somebody at a terminal calls, such as lockers.fetch.
func (p Plugin) function(kind, fn string) (file.Provider, error) {
	var kinds []string
	for _, v := range p.Provides {
		if v.Kind != kind {
			kinds = append(kinds, v.Kind)
			continue
		}
		var names []string
		for _, f := range api.FamilyOf(v.Family).Functions {
			names = append(names, f.Name)
		}
		if !slices.Contains(names, fn) {
			return v, fmt.Errorf("%s has no function %s. It has %s", kind, file.Quote(fn), strings.Join(names, ", "))
		}
		return v, nil
	}
	if len(kinds) == 0 {
		return file.Provider{}, errors.New("this plugin has no code")
	}
	return file.Provider{}, fmt.Errorf("the plugin provides no %s. It provides %s, and a call is written as %s.check", file.Quote(kind), strings.Join(kinds, ", "), kinds[0])
}

// nth is where a provider is among those of its family.
func (p Plugin) nth(v file.Provider) (n int) {
	for _, other := range p.Provides {
		if other.Kind == v.Kind {
			break
		}
		if other.Family == v.Family {
			n++
		}
	}
	return n
}

// call is one use of a provider with some settings. What it returns has the form that the code's answer has.
type call func(context.Context, integration.Runtime, map[string]string) (any, error)

// storeCall is one of the three functions of a secret store.
func storeCall(d secretstores.Definition, fn string, input *string) (call, error) {
	if (fn == "fetch") != (input != nil) {
		if fn == "fetch" {
			return nil, errors.New("say which secret, as people enter it")
		}
		return nil, fmt.Errorf("%s isn't given anything", fn)
	}
	if input != nil {
		if err := d.CheckKey(*input); err != nil {
			return nil, fmt.Errorf("%s doesn't fit the pattern of key in %s", file.Quote(*input), Manifest)
		}
	}
	return func(ctx context.Context, rt integration.Runtime, settings map[string]string) (any, error) {
		st, err := d.Open(rt, settings)
		if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
			return nil, fmt.Errorf("settings: %s %s", invalid.Field, invalid.Message)
		} else if err != nil {
			return nil, err
		}
		if c, ok := st.(io.Closer); ok {
			defer c.Close()
		}
		switch fn {
		case "list":
			found, err := st.List(ctx)
			return append([]secretstores.StoreKey{}, found...), err
		case "fetch":
			value, err := st.Fetch(ctx, *input)
			return value, err
		}
		return nil, st.Check(ctx)
	}, nil
}

// compare holds what came out against what the author expects.
func (t Recorded) compare(got any, err error, hide *logins) error {
	switch {
	case err != nil && t.Problem == "":
		return errors.New("it fails: " + err.Error())
	case err != nil && err.Error() != t.Problem && hide.mask(err.Error()) != hide.mask(t.Problem): // both, or a cookie's value makes them differ
		return fmt.Errorf("it says %q, and not %q", err.Error(), t.Problem)
	case err != nil:
		return nil //nolint:nilerr // it's the mistake the author expects
	case t.Problem != "":
		return fmt.Errorf("it works, and should say %q", t.Problem)
	case got == nil && len(t.Returns) == 0:
		return nil
	case got == nil:
		return errors.New("it returns nothing, so take out returns")
	case len(t.Returns) == 0 || string(t.Returns) == "null":
		return fmt.Errorf("write what it should return. Now it's %s", hide.oneLine(got))
	}
	raw, err := json.Marshal(got)
	if err != nil {
		return err
	}
	if !same(raw, t.Returns) {
		var want any
		_ = json.Unmarshal(t.Returns, &want)
		return fmt.Errorf("it returns %s, and not %s", hide.oneLine(got), hide.oneLine(want))
	}
	return nil
}

func same(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// replay is a service that gives the answers that an author recorded.
type replay struct {
	answers []Answer
	hide    *logins
	ever    []bool // used, since the beginning

	mu      sync.Mutex
	used    []bool // in this run
	asked   []string
	wrong   string   // the first request that there's no answer for
	refuses []string // everything gets a 401 until somebody asks one of these
}

func newReplay(answers []Answer, hide *logins) *replay {
	r := &replay{answers: answers, hide: hide, ever: make([]bool, len(answers))}
	r.begin(nil)
	return r
}

// begin starts another run.
func (r *replay) begin(refuses []string) {
	r.used, r.asked, r.wrong, r.refuses = make([]bool, len(r.answers)), nil, "", refuses
}

// unused is the request of an answer that nobody wanted, or "".
func (r *replay) unused() string {
	if i := slices.Index(r.ever, false); i >= 0 {
		return domain.Visible(r.answers[i].Request)
	}
	return ""
}

func (r *replay) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, values := range req.Header {
		for _, value := range values {
			r.hide.header(name, value)
		}
	}
	body, _ := io.ReadAll(req.Body)
	line := req.Method + " " + req.URL.String()
	r.asked = append(r.asked, line)
	if len(r.refuses) > 0 {
		if !slices.Contains(r.refuses, line) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		r.refuses = nil
	}
	// The same request can have several answers, which come in their order. The last one stays.
	found, why := -1, ""
	for i, a := range r.answers {
		if a.Request != line {
			continue
		}
		if differs := a.differs(req, body, r.hide); differs != "" {
			why = differs
			continue
		}
		if found = i; !r.used[i] {
			break
		}
	}
	if found < 0 {
		if r.wrong == "" {
			r.wrong = "it sends " + line + ", and there's no answer for that"
			if why != "" {
				r.wrong = "it sends " + line + why
			}
		}
		w.WriteHeader(http.StatusNotFound)
		return
	}
	r.used[found], r.ever[found] = true, true
	a := r.answers[found]
	if len(a.JSON) > 0 {
		w.Header().Set("Content-Type", "application/json")
	}
	for name, values := range a.AnswerHeaders {
		w.Header()[http.CanonicalHeaderKey(name)] = values
	}
	w.WriteHeader(a.Status)
	_, _ = io.WriteString(w, a.body())
}

// differs says what a request has that the author didn't expect, or "".
func (a Answer) differs(req *http.Request, body []byte, hide *logins) string {
	for _, name := range slices.Sorted(maps.Keys(a.Headers)) {
		if got := req.Header.Get(name); got != a.Headers[name] {
			if hide.header(name, got) {
				return fmt.Sprintf(" with a different value for the header %s: [redacted]", name)
			}
			return fmt.Sprintf(" with the header %s: %s, and the answer is for %s", name, strconv.Quote(got), strconv.Quote(a.Headers[name]))
		}
	}
	if len(a.Body) == 0 {
		return ""
	}
	want := string(a.Body)
	if json.Unmarshal(a.Body, &want) == nil && want == string(body) || same(body, a.Body) {
		return ""
	}
	return fmt.Sprintf(" with the body %s, and the answer is for %s", strconv.Quote(string(body)), strconv.Quote(want))
}
