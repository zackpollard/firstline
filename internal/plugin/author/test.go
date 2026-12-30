package author

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/exchange"
)

// Recorded tries one named request, an app report or one call of the code, on answers that the author recorded. Nothing is sent.
type Recorded struct {
	Name string `json:"-"`
	// Settings are what somebody would enter for the fields. For the code they're put over its example.
	Settings map[string]string `json:"settings"`
	Answers  []Answer          `json:"answers"`
	// Returns is what comes out. For a request that's what the responder sees: an object for an answer of
	// fields, and the text for one of text.
	Returns json.RawMessage `json:"returns"`

	// Request is the name of the one to try, and Args what the responder would fill in.
	Request string            `json:"request"`
	Args    map[string]string `json:"args"`

	// A monitor reads the whole answer, before the request picks fields for the responder.
	Monitor  string   `json:"monitor"`
	Answer   *Answer  `json:"answer"`
	Problems []string `json:"problems"`

	// Call is a function of the code, such as lockers.fetch, and Input what it's given.
	Call  string  `json:"call"`
	Input *string `json:"input"`
	// Now is a time that stands still, and State what an earlier call kept.
	Now   time.Time       `json:"now"`
	State json.RawMessage `json:"state"`
	// Problem is what it says, for a call that should fail.
	Problem string `json:"problem"`
}

// Answer is what the service answers, and to which request.
type Answer struct {
	Request string `json:"request"`
	// Headers and Body are what the code's request has to have besides. Headers are only some of them.
	Headers map[string]string `json:"headers"`
	Body    json.RawMessage   `json:"body"`

	Status int             `json:"status"`
	JSON   json.RawMessage `json:"json"`
	Text   string          `json:"text"`
	// AnswerHeaders are only those that the code looks at.
	AnswerHeaders map[string]Texts `json:"answerHeaders"`
}

// Texts is one text, or a list for a header that comes more than once, as a cookie does.
type Texts []string

func (t *Texts) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*t = Texts{one}
		return nil
	}
	return json.Unmarshal(raw, (*[]string)(t))
}

// body is the answer's.
func (a Answer) body() string {
	if len(a.JSON) > 0 {
		return string(a.JSON)
	}
	return a.Text
}

func readTest(dir, name string) (Recorded, error) {
	t := Recorded{Name: name}
	tree, err := mapping(dir, name)
	if err != nil {
		return t, err
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		return t, errors.New("there's a value in it that JSON doesn't have")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&t); err != nil {
		if wrong, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && wrong.Field != "" {
			return t, fmt.Errorf("%s can't be a %s. Put a text into quotes", wrong.Field, wrong.Value)
		}
		if key, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return t, fmt.Errorf("there's no key called %s here", domain.Visible(key))
		}
		return t, errors.New("this can't be read as a test")
	}
	if err := t.complete(); err != nil || t.Monitor == "" {
		return t, err
	}
	return t, exactNumbers(dir, name)
}

// complete says what doesn't belong together.
func (t Recorded) complete() error {
	if t.Monitor != "" {
		if t.Request != "" || t.Call != "" || t.Args != nil || t.Returns != nil || t.Input != nil || !t.Now.IsZero() || t.State != nil || t.Problem != "" {
			return errors.New("give the monitor an answer and the problems it should find")
		}
		if t.Answer == nil || t.Answers != nil || t.Problems == nil {
			return errors.New("a monitor needs one answer under answer and a list of problems, even if it's empty")
		}
		t.Answers = []Answer{*t.Answer}
	} else if t.Answer != nil || t.Problems != nil {
		return errors.New("answer and problems are for a monitor")
	} else if (t.Request == "") == (t.Call == "") {
		return errors.New("name either a request, a monitor, or with call a function of the code, such as lockers.fetch")
	}
	for _, a := range t.Answers {
		if a.Status < 100 || a.Status > 599 {
			return errors.New("give the answer a status, such as 200")
		}
		if len(a.JSON) > 0 && a.Text != "" {
			return errors.New("give the answer either json or text")
		}
	}
	if t.Request != "" || t.Monitor != "" {
		if len(t.Answers) != 1 {
			return errors.New("give the request one answer under answers")
		}
		if a := t.Answers[0]; t.Input != nil || !t.Now.IsZero() || t.State != nil || t.Problem != "" || a.Headers != nil || a.Body != nil || a.AnswerHeaders != nil {
			return errors.New("input, now, state, problem, headers, body and answerHeaders are for a test of the code, which has call")
		}
		return nil
	}
	if t.Args != nil {
		return errors.New("args are for a request. What the code is given goes under input")
	}
	if len(t.Returns) > 0 && t.Problem != "" {
		return errors.New("it either returns something or has a problem")
	}
	return nil
}

// run returns what's wrong, or nil.
func (t Recorded) run(f *file.File) error {
	if t.Monitor != "" {
		i := slices.IndexFunc(f.Content.Monitors, func(m file.Monitor) bool { return m.Name == t.Monitor })
		if i < 0 {
			return fmt.Errorf("there's no monitor called %s", file.Quote(t.Monitor))
		}
		m := f.Content.Monitors[i]
		if t.Answer.Request != "" || t.Settings != nil {
			t.Request = m.Request
			if _, err := t.sent(f, *t.Answer); err != nil {
				return err
			}
		}
		if !(exchange.Request{ExpectStatus: m.ExpectStatus}).StatusAccepted(t.Answer.Status) {
			return fmt.Errorf("the monitor doesn't take an answer with status %d", t.Answer.Status)
		}
		report, err := appreport.Read([]byte(t.Answer.body()), appreport.Rules(m.Read), nil)
		if err != nil {
			return err
		}
		if report.LeftOut+report.Unread > 0 {
			return fmt.Errorf("the monitor only looks at the first %d entries and keeps %d problems, and this answer has more. Record a shorter one", appreport.MaxEntries, appreport.MaxProblems)
		}
		got := []string{}
		for _, p := range report.Problems {
			got = append(got, p.Text)
		}
		if !slices.Equal(got, t.Problems) {
			var hide logins
			return fmt.Errorf("it finds %s, expected %s", hide.oneLine(got), hide.oneLine(t.Problems))
		}
		return nil
	}
	answer := t.Answers[0]
	request, err := t.sent(f, answer)
	if err != nil {
		return err
	}
	return t.answered(request.Answer, answer)
}

func (t Recorded) sent(f *file.File, answer Answer) (requests.Request, error) {
	i := slices.IndexFunc(f.Content.Requests, func(r file.Request) bool { return r.Name == t.Request })
	if i < 0 {
		return requests.Request{}, fmt.Errorf("there's no request called %s", file.Quote(t.Request))
	}
	r := f.Content.Requests[i]
	fill := file.Filling{Values: map[string]string{}, Secrets: map[string]string{}}
	for name := range t.Settings {
		if _, ok := f.Content.Field(name); !ok {
			return requests.Request{}, fmt.Errorf("settings: there's no field called %s", file.Quote(name))
		}
	}
	for _, name := range f.Content.RequestFields(r) {
		field, _ := f.Content.Field(name)
		if field.Type == file.FieldSecret {
			// Its value never gets near an answer, so a test doesn't need one.
			if _, ok := t.Settings[name]; ok {
				return requests.Request{}, fmt.Errorf("settings: leave out %s, because a test sends nothing", name)
			}
			fill.Secrets[name] = name
			continue
		}
		value, err := field.Value(t.Settings[name])
		if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
			return requests.Request{}, fmt.Errorf("settings: %s %s", name, invalid.Message)
		}
		fill.Values[name] = value
	}
	filled, err := fill.Request(r)
	if err != nil {
		return requests.Request{}, err
	}
	args := t.Args
	if args == nil {
		args = map[string]string{}
	}
	request := content.ToRequest(filled)
	sent, err := content.Alone(request).Preview(request, args)
	if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
		return requests.Request{}, fmt.Errorf("args: %s", invalid.Message)
	} else if err != nil {
		return requests.Request{}, err
	}
	if first, _, _ := strings.Cut(sent, "\n"); first != answer.Request {
		return requests.Request{}, fmt.Errorf("it sends %s, and the answer is for %s", first, domain.Visible(answer.Request))
	}
	return request, nil
}

func (t Recorded) answered(pick requests.Answer, answer Answer) error {
	seen, missing := pick.Read(answer.body(), nil)
	if len(missing) > 0 {
		return fmt.Errorf("the answer has nothing at the path of %s", strings.Join(missing, ", "))
	}
	seen = redact.StoredText(seen)
	var got, want any
	switch {
	case pick.Text:
		got = seen
	case len(pick.Fields) > 0:
		// A note for the responder comes after the fields.
		if json.NewDecoder(strings.NewReader(seen)).Decode(&got) != nil {
			return errors.New(seen)
		}
	default:
		if len(t.Returns) > 0 {
			return errors.New("it returns the status only, so take out returns, or give the request an answer")
		}
		return nil
	}
	var hide logins
	if len(t.Returns) == 0 {
		return fmt.Errorf("write what it should return. Now it's %s", hide.oneLine(got))
	}
	if json.Unmarshal(t.Returns, &want) != nil || !reflect.DeepEqual(got, want) {
		return fmt.Errorf("it returns %s, and not %s", hide.oneLine(got), hide.oneLine(want))
	}
	return nil
}

func (l *logins) oneLine(v any) string {
	raw, _ := json.Marshal(v)
	s := domain.Visible(l.mask(string(raw)))
	if r := []rune(s); len(r) > 500 {
		s = string(r[:500]) + "…"
	}
	return s
}

// Test runs the tests, and what every plugin with code has to do besides. What it returns is for the author to
// read, one thing on each line. ok is false if something failed.
func (p Plugin) Test(ctx context.Context) (lines []string, ok bool) {
	out := report{ok: true}
	if p.Code != "" {
		p.testCode(ctx, &out)
	}
	tried := map[string]bool{}
	monitored := map[string]bool{}
	for _, t := range p.Tests {
		if ctx.Err() != nil {
			return out.lines, false
		}
		if t.Call != "" {
			if p.Code == "" {
				out.fail(t.Name, "this plugin has no code")
			}
			continue
		}
		out.of(t.Name, t.run(p.File))
		tried[t.Request] = true
		monitored[t.Monitor] = true
	}
	for _, r := range p.Content.Requests {
		if !tried[r.Name] && len(r.Answer.Fields) > 0 {
			out.note(r.Name + " picks fields from an answer, and no test shows that its paths are right.")
		}
	}
	for _, m := range p.Content.Monitors {
		if !monitored[m.Name] {
			out.note(m.Name + " reads problems from an answer, and no test shows that it finds the right ones.")
		}
	}
	return out.lines, out.ok && ctx.Err() == nil
}

// report is what an author reads.
type report struct {
	lines []string
	ok    bool
}

func (r *report) add(mark, text string) {
	line := fmt.Sprintf("%-6s %s", mark, text)
	r.lines = append(r.lines, strings.ReplaceAll(strings.TrimRight(line, "\n"), "\n", "\n       "))
}

func (r *report) note(text string) { r.add("note", text) }

func (r *report) fail(what, why string) {
	r.ok = false
	r.add("FAILED", what+": "+why)
}

func (r *report) all(what string, problems []string) {
	for _, problem := range problems {
		r.fail(what, problem)
	}
	if len(problems) == 0 {
		r.add("ok", what)
	}
}

func (r *report) of(what string, err error) {
	if err != nil {
		r.fail(what, err.Error())
		return
	}
	r.add("ok", what)
}
