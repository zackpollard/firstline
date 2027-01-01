package module

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/plugin/api"
)

// strict reads what a module said into one of api's heads, and lets less through than encoding/json:
// each key is one of the head's, spelled the same and there once, the ones that aren't optional are there,
// nothing is null, and nothing follows.
// Whatever a release lets through here, every later one has to.
func strict(raw []byte, to any) error {
	into := reflect.ValueOf(to).Elem()
	var known, missing []string
	for f := range into.Type().Fields() {
		name, optional, _ := strings.Cut(f.Tag.Get("json"), ",")
		known = append(known, name)
		if optional == "" {
			missing = append(missing, name)
		}
	}
	err := each(raw, func(name string, v json.RawMessage) error {
		at := slices.Index(known, name)
		if at < 0 {
			return fmt.Errorf("nothing knows %.60q. There's %s", name, strings.Join(known, ", "))
		}
		if bytes.Equal(v, []byte("null")) {
			return fmt.Errorf("%s is null. Leave it out instead", name)
		}
		missing = slices.DeleteFunc(missing, func(other string) bool { return other == name })
		var err error
		switch field := into.Field(at).Addr().Interface().(type) {
		case **api.ModuleProblem:
			*field = &api.ModuleProblem{}
			err = strict(v, *field)
		case *map[string]string:
			*field = map[string]string{}
			err = each(v, func(name string, v json.RawMessage) error {
				var text *string
				if json.Unmarshal(v, &text) != nil || text == nil {
					return fmt.Errorf("%.60q has to be text", name)
				}
				(*field)[name] = *text
				return nil
			})
		default:
			if json.Unmarshal(v, field) != nil {
				err = errors.New("it has the wrong type")
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	})
	if err == nil && len(missing) > 0 {
		return fmt.Errorf("%s is missing", strings.Join(missing, ", "))
	}
	return err
}

// each goes through an object, and finds a key that's there twice.
func each(raw []byte, f func(string, json.RawMessage) error) error {
	switch {
	case !utf8.Valid(raw):
		return errors.New("it isn't text in UTF-8")
	case !json.Valid(raw):
		return errors.New("it isn't JSON, or something follows it")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return errors.New("it has to be an object")
	}
	seen := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		name, _ := t.(string)
		if seen[name] {
			return fmt.Errorf("%.60q is there twice", name)
		}
		seen[name] = true
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
		if err := f(name, v); err != nil {
			return err
		}
	}
	return nil
}

// yes reads what delivers says: "status", or {"json": {…}} with what the answer has to hold.
func yes(raw json.RawMessage) (*api.Yes, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil && text == "status" {
		return &api.Yes{}, nil
	}
	out := &api.Yes{}
	err := each(raw, func(name string, v json.RawMessage) (err error) {
		if name != "json" {
			return fmt.Errorf("nothing knows %.60q. There's json", name)
		}
		out.JSON, err = wanted(v)
		return err
	})
	if err != nil || len(out.JSON) == 0 {
		return nil, errors.New(`fetch: delivers says what a yes looks like. It takes "status", or {"json": {"ok": true}} with what the answer has to hold: text, numbers, true, false, null, or objects of these`)
	}
	return out, nil
}

// wanted reads values to compare with. A list has too many ways to be nearly the same.
func wanted(raw json.RawMessage) (map[string]any, error) {
	out := map[string]any{}
	return out, each(raw, func(name string, v json.RawMessage) (err error) {
		switch v[0] {
		case '[':
			return errors.New("a list can't be compared")
		case '{':
			out[name], err = wanted(v)
			return err
		}
		var plain any
		err = json.Unmarshal(v, &plain)
		out[name] = plain
		return err
	})
}

// check finds what a script couldn't have said either: a call ends with an answer, a problem or a crash,
// and what doesn't belong together in a problem is a mistake.
func check(d *api.ModuleDone, answer []byte) error {
	p := d.Problem
	switch {
	case d.Crash != nil && (p != nil || d.State != nil || len(answer) > 0):
		return errors.New("beside a crash there's no problem, no state and no answer")
	case p != nil && len(answer) > 0:
		return errors.New("a call ends with a problem or with an answer, and not with both")
	case d.State != nil && (d.State[0] != '{' || len(d.State) > api.StateSize):
		return errors.New("state has to be an object, and can hold up to 64 KB")
	case !utf8.Valid(answer):
		return errors.New("its answer isn't text in UTF-8")
	case p == nil:
		return nil
	case p.Text == "":
		return errors.New("a problem needs a text")
	}
	kind, kinds := "other", api.ValuesOf[api.ProblemOptions]("kind")
	if p.Kind != nil {
		kind = *p.Kind
	}
	if p.Ours { // Firstline's own on its way back, or what a kit made of a status
		kinds = api.ProblemKinds()
	}
	switch {
	case !slices.Contains(kinds, kind):
		return fmt.Errorf("nothing knows the kind of problem %.60q. There's %s", kind, strings.Join(kinds, ", "))
	case p.Ours:
		return nil
	case (kind == "invalid") != (p.Field != nil) || p.Field != nil && *p.Field == "":
		return errors.New("the kind of problem invalid and field, the setting that's wrong, belong together")
	case (kind == "status") != (p.Code != nil):
		return errors.New("the kind of problem status and code, the status of the answer, belong together")
	case p.Code != nil && (*p.Code < 100 || *p.Code > 999):
		return errors.New("a problem's code has to be a status such as 429")
	case p.After != nil && (kind != "status" || *p.After < 0):
		return errors.New("a problem's after is a number of seconds, and belongs to the kind status")
	}
	return nil
}

func problemOf(p *api.ModuleProblem) *api.Problem {
	return &api.Problem{Kind: value(p.Kind, "other"), Field: value(p.Field, ""), Text: p.Text, Code: value(p.Code, 0), After: value(p.After, 0), Ours: p.Ours}
}

func value[T any](v *T, without T) T {
	if v == nil {
		return without
	}
	return *v
}

// opOf finds out which head it is, before that's read strictly.
func opOf(head []byte) string {
	var what struct {
		Op string `json:"op"`
	}
	_ = json.NewDecoder(bytes.NewReader(head)).Decode(&what)
	return what.Op
}
