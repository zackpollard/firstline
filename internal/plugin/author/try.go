package author

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
)

// Test tries one named request on an answer that the author recorded. Nothing is sent.
type Test struct {
	Name string `json:"-"`
	// Request is the name of the one to try, Settings what somebody would enter for the fields, and
	// Args what the responder would fill in.
	Request  string            `json:"request"`
	Settings map[string]string `json:"settings"`
	Args     map[string]string `json:"args"`
	Answers  []Recorded        `json:"answers"`
	// Returns is what the responder should see. For an answer of fields that's an object, and for
	// one of text it's the text.
	Returns json.RawMessage `json:"returns"`
}

// Recorded is what the service answers, and to which request.
type Recorded struct {
	Request string          `json:"request"`
	Status  int             `json:"status"`
	JSON    json.RawMessage `json:"json"`
	Text    string          `json:"text"`
}

func readTest(dir, name string) (Test, error) {
	t := Test{Name: name}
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
	if t.Request == "" || len(t.Answers) != 1 {
		return t, errors.New("name a request, and give it one answer under answers")
	}
	return t, nil
}

// run returns what's wrong, or nil.
func (t Test) run(f *file.File) error {
	i := slices.IndexFunc(f.Content.Requests, func(r file.Request) bool { return r.Name == t.Request })
	if i < 0 {
		return fmt.Errorf("there's no request called %s", file.Quote(t.Request))
	}
	r := f.Content.Requests[i]
	fill := file.Filling{Values: map[string]string{}, Secrets: map[string]string{}}
	for name := range t.Settings {
		if _, ok := f.Content.Field(name); !ok {
			return fmt.Errorf("settings: there's no field called %s", file.Quote(name))
		}
	}
	for _, name := range f.Content.RequestFields(r) {
		field, _ := f.Content.Field(name)
		if field.Type == file.FieldSecret {
			// Its value never gets near an answer, so a test doesn't need one.
			if _, ok := t.Settings[name]; ok {
				return fmt.Errorf("settings: leave out %s, because a test sends nothing", name)
			}
			fill.Secrets[name] = name
			continue
		}
		value, err := field.Value(t.Settings[name])
		if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
			return fmt.Errorf("settings: %s %s", name, invalid.Message)
		}
		fill.Values[name] = value
	}
	filled, err := fill.Request(r)
	if err != nil {
		return err
	}
	args := t.Args
	if args == nil {
		args = map[string]string{}
	}
	request := content.ToRequest(filled)
	sent, err := content.Alone(request).Preview(request, args)
	if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
		return fmt.Errorf("args: %s", invalid.Message)
	} else if err != nil {
		return err
	}
	answer := t.Answers[0]
	if first, _, _ := strings.Cut(sent, "\n"); first != answer.Request {
		return fmt.Errorf("it sends %s, and the answer is for %s", first, domain.Visible(answer.Request))
	}
	return t.answered(request.Answer, answer)
}

func (t Test) answered(pick requests.Answer, answer Recorded) error {
	if answer.Status < 100 || answer.Status > 599 {
		return errors.New("give the answer a status, such as 200")
	}
	body := answer.Text
	if len(answer.JSON) > 0 {
		body = string(answer.JSON)
	}
	seen, missing := pick.Read(body, nil)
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
	if len(t.Returns) == 0 {
		return fmt.Errorf("write what it should return. Now it's %s", oneLine(got))
	}
	if json.Unmarshal(t.Returns, &want) != nil || !reflect.DeepEqual(got, want) {
		return fmt.Errorf("it returns %s, and not %s", oneLine(got), oneLine(want))
	}
	return nil
}

func oneLine(v any) string {
	raw, _ := json.Marshal(v)
	s := domain.Visible(string(raw))
	if r := []rune(s); len(r) > 500 {
		s = string(r[:500]) + "…"
	}
	return s
}

// Try runs the tests. What it returns is for the author to read, one thing on each line. ok is
// false if one of them failed.
func (p Plugin) Try() (lines []string, ok bool) {
	ok = true
	tried := map[string]bool{}
	for _, t := range p.Tests {
		if err := t.run(p.File); err != nil {
			lines, ok = append(lines, "FAILED "+t.Name+": "+err.Error()), false
		} else {
			lines = append(lines, "ok     "+t.Name)
		}
		tried[t.Request] = true
	}
	for _, r := range p.Content.Requests {
		if !tried[r.Name] && len(r.Answer.Fields) > 0 {
			lines = append(lines, "note   "+r.Name+" picks fields from an answer, and no test shows that its paths are right.")
		}
	}
	return lines, ok
}
