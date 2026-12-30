// Package appreport reads the problems out of what an app says about itself.
package appreport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/redact"
)

// Rules say where the problems are in an answer. A path is names joined by dots, such as "data.issues".
// The JSON names are those of domain.AppRead, so a monitor's settings convert without copying.
type Rules struct {
	List string              `json:"list,omitempty"` // where the list is. Empty is the whole answer
	Only map[string][]string `json:"only,omitempty"` // which entries count: each named field has to have one of the values. Empty is all
	ID   []string            `json:"id,omitempty"`   // the fields that make it the same problem next time. Empty is the text
	Text []string            `json:"text,omitempty"` // the fields people read. At least one
	Link string              `json:"link,omitempty"` // a field with an address, or empty
}

// Problem is one problem an app reported. The JSON names are chosen to survive
// redact.StoredText, which the report passes through as a whole on its way from a runner.
type Problem struct {
	Key  string `json:"key"`            // the same for the same problem in the next answer
	Text string `json:"text"`           // what people read
	Link string `json:"link,omitempty"` // an address to read more, or empty
}

// Report is what reading an answer gave. It crosses from a runner to the server as JSON.
// The field names are shorter than 8 characters, the shortest secret that's masked, so no
// secret's value can be a field's name and masking can't rename one.
type Report struct {
	Problems []Problem `json:"found,omitempty"`   // in the order of the answer
	Entries  int       `json:"entries,omitempty"` // how many entries of the list were looked at, MaxEntries at most
	LeftOut  int       `json:"leftOut,omitempty"` // how many more there were beyond MaxProblems
	Unread   int       `json:"unread,omitempty"`  // how many entries beyond MaxEntries weren't looked at
}

const (
	MaxEntries  = 500
	MaxProblems = 50
	MaxText     = 500 // characters, not bytes
)

// FieldError is a rule that can't be followed, with the field of Rules it belongs to, so a
// mistake can be put on the setting that caused it.
type FieldError struct {
	Field string
	Err   error
}

func (e *FieldError) Error() string { return e.Err.Error() }
func (e *FieldError) Unwrap() error { return e.Err }

// refused puts a mistake on the field of Rules that caused it.
func refused(field, format string, args ...any) error {
	return &FieldError{Field: field, Err: fmt.Errorf(format, args...)}
}

// Validate refuses rules that cannot be followed, so a mistake is caught before an answer is read with them.
func (r Rules) Validate() error {
	if len(r.Text) == 0 {
		return refused("text", "is required")
	}
	// A path is names joined by dots, so an empty name would sit between two dots or at an end.
	check := func(path, field string, emptyOK bool) error {
		if path == "" {
			if emptyOK {
				return nil
			}
			return refused(field, "the %s path is empty", field)
		}
		for _, name := range strings.Split(path, ".") {
			if name == "" {
				return refused(field, "the path %q has an empty name", path)
			}
		}
		return nil
	}
	if err := check(r.List, "list", true); err != nil {
		return err
	}
	for _, path := range r.Text {
		if err := check(path, "text", false); err != nil {
			return err
		}
	}
	for _, path := range r.ID {
		if err := check(path, "id", false); err != nil {
			return err
		}
	}
	// Sorted, so that the same broken rules always give the same error.
	for _, path := range slices.Sorted(maps.Keys(r.Only)) {
		if err := check(path, "only", false); err != nil {
			return err
		}
		if len(r.Only[path]) == 0 {
			return refused("only", "the only field %q has no values", path)
		}
	}
	return check(r.Link, "link", true)
}

// Read returns the problems in one answer, in the order the answer gives them. The answer
// is decoded as it came; mask, when it is not nil, is applied to each string and number
// that ends up in a text or a link, before redact.StoredText and before cutting, so that
// masking can neither break the JSON nor hide a field's name. The names of fields and the
// values that Only compares stay as they are. The key is computed over the text and the
// IDs after mask, so that a secret isn't in the hash either and the key is the same from
// the server and from a runner.
func Read(answer []byte, r Rules, mask func(string) string) (Report, error) {
	if err := r.Validate(); err != nil {
		return Report{}, err
	}
	root, err := decode(answer)
	if err != nil {
		return Report{}, err
	}
	entries, err := listAt(root, r.List)
	if err != nil {
		return Report{}, err
	}
	var report Report
	seen := map[string]struct{}{}
	// Only the first MaxEntries entries are looked at, so a huge answer costs bounded work.
	report.Entries = min(len(entries), MaxEntries)
	report.Unread = len(entries) - report.Entries
	for _, raw := range entries[:report.Entries] {
		e, err := entryOf(raw)
		if err != nil {
			return Report{}, err
		}
		if !e.counts(r.Only) {
			continue
		}
		text := e.text(r.Text, mask)
		if text == "" {
			text = "The app gave no details"
		}
		key := e.key(r.ID, text, mask)
		if _, twice := seen[key]; twice {
			continue // the same problem twice is one problem, and the first stays
		}
		seen[key] = struct{}{}
		if len(report.Problems) == MaxProblems {
			report.LeftOut++
			continue
		}
		// The text is masked before it's cut, not after: a cut can leave part of a
		// credential that no pattern recognises any more.
		report.Problems = append(report.Problems, Problem{Key: key, Text: cut(redact.StoredText(text)), Link: e.link(r.Link, mask)})
	}
	return report, nil
}

// decode reads the one JSON value an answer is. Numbers keep the digits they were written with,
// and data after the value is refused rather than read past.
func decode(answer []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(answer))
	d.UseNumber()
	var root any
	if err := d.Decode(&root); err != nil {
		return nil, errors.New("the answer isn't valid json")
	}
	var rest any
	if err := d.Decode(&rest); err != io.EOF {
		return nil, errors.New("the answer has data after the json value")
	}
	return root, nil
}

// listAt returns the entries the List path leads to: an array, or an object whose values are the
// entries. The path goes through objects by name, and null where it ends means no problems.
func listAt(root any, list string) ([]any, error) {
	value := root
	if list != "" {
		for _, name := range strings.Split(list, ".") {
			obj, ok := value.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("the path %q isn't in the answer", list)
			}
			next, ok := obj[name]
			if !ok {
				return nil, fmt.Errorf("the path %q isn't in the answer", list)
			}
			value = next
		}
	}
	if value == nil {
		return nil, nil
	}
	switch v := value.(type) {
	case []any:
		return v, nil
	case map[string]any:
		// The names are sorted, because the order an object was written in means nothing.
		names := slices.Sorted(maps.Keys(v))
		entries := make([]any, 0, len(names))
		for _, name := range names {
			entries = append(entries, v[name])
		}
		return entries, nil
	}
	if list == "" {
		return nil, errors.New("the answer isn't an array or an object")
	}
	return nil, fmt.Errorf("the path %q isn't an array or an object", list)
}
