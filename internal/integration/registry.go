// Package integration describes providers registered at startup. A provider imports this
// package and its family's, and nothing else of Firstline.
package integration

import (
	"cmp"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

type Info struct {
	Kind, Name, Description, Docs string
	// Order is the place in the lists people choose from. A lower one comes first, and
	// equal ones keep the order they were registered in.
	Order        int
	Fields       []Field
	Capabilities []Capability
	Display      Display
}

type Capability struct{ Name, Condition string }

func (i Info) Has(name string) bool {
	for _, c := range i.Capabilities {
		if c.Name == name {
			return true
		}
	}
	return false
}

type Field struct {
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Help     string   `json:"help,omitempty"`
	Type     string   `json:"type" enum:"text,secret,url,email,phone,number,boolean,select"`
	Options  []string `json:"options,omitempty"`
	Default  string   `json:"default,omitempty"`
	Required bool     `json:"required"`
	Secret   bool     `json:"-"`
	Pattern  string   `json:"-"`
	// Width is "short" or "medium" for a value that needs little room, and empty otherwise.
	Width string `json:"-"`
}

// Required and Optional are fields without extras. What's typed into a "secret" one is hidden.
func Required(name, label, kind string) Field {
	return Field{Name: name, Label: label, Type: kind, Secret: kind == "secret", Required: true}
}

func Optional(name, label, kind string) Field {
	return Field{Name: name, Label: label, Type: kind, Secret: kind == "secret"}
}

type Entry[T any] struct {
	Info
	Provider T
}

type Registry[T any] struct {
	entries map[string]Entry[T]
	order   []string
}

var fieldName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_.-]*$`)
var kind = regexp.MustCompile("^[a-z][a-z0-9_-]*$")

func (r *Registry[T]) Register(i Info, provider T) {
	if r.entries == nil {
		r.entries = make(map[string]Entry[T])
	}
	if _, ok := r.entries[i.Kind]; ok {
		panic("duplicate integration: " + i.Kind)
	}
	if !kind.MatchString(i.Kind) || strings.TrimSpace(i.Name) == "" || strings.TrimSpace(i.Description) == "" || strings.TrimSpace(i.Docs) == "" {
		panic("invalid integration: " + i.Kind)
	}
	seen := map[string]bool{}
	for _, f := range i.Fields {
		if !fieldName.MatchString(f.Name) || seen[f.Name] || strings.TrimSpace(f.Label) == "" {
			panic("invalid field: " + f.Name)
		}
		switch f.Type {
		case "text", "url", "secret", "strings", "number", "boolean", "select", "email", "phone":
		default:
			panic("invalid field type: " + f.Type)
		}
		if f.Width != "" && f.Width != "short" && f.Width != "medium" {
			panic("invalid width: " + f.Name)
		}
		if (f.Type == "select") != (len(f.Options) > 0) || len(f.Options) > 0 && f.Pattern != "" {
			panic("invalid choices: " + f.Name)
		}
		choices := map[string]bool{}
		for _, choice := range f.Options {
			if choice == "" || choices[choice] {
				panic("invalid choice: " + f.Name)
			}
			choices[choice] = true
		}
		if f.Pattern != "" {
			regexp.MustCompile(f.Pattern)
		}
		if f.Default != "" {
			if _, why := (Info{Fields: []Field{f}}).Check(map[string]string{f.Name: f.Default}); why != "" || f.Secret || f.Type == "secret" {
				panic("invalid default: " + f.Name)
			}
		}
		seen[f.Name] = true
	}
	seen = map[string]bool{}
	for _, c := range i.Capabilities {
		if !kind.MatchString(c.Name) || seen[c.Name] {
			panic("invalid capability: " + c.Name)
		}
		seen[c.Name] = true
	}
	if why := i.Display.problem(i.Fields); why != "" {
		panic("invalid display data: " + i.Kind + ": " + why)
	}
	r.entries[i.Kind] = Entry[T]{i, provider}
	r.order = append(r.order, i.Kind)
}

func (r *Registry[T]) Lookup(kind string) (Entry[T], bool) { e, ok := r.entries[kind]; return e, ok }

// List has the order people see.
func (r *Registry[T]) List() []Entry[T] {
	out := make([]Entry[T], 0, len(r.order))
	for _, k := range r.order {
		out = append(out, r.entries[k])
	}
	slices.SortStableFunc(out, func(a, b Entry[T]) int { return cmp.Compare(a.Order, b.Order) })
	return out
}

// With returns the kinds that have a capability.
func (r *Registry[T]) With(capability string) []string {
	var out []string
	for _, k := range r.order {
		if r.entries[k].Has(capability) {
			out = append(out, k)
		}
	}
	return out
}

// Enum preserves the order published in the API.
func (r *Registry[T]) Enum() []any {
	out := make([]any, len(r.order))
	for n, k := range r.order {
		out[n] = k
	}
	return out
}

// HTTP sends requests. The client behind it is shared, so a provider can't see or change it.
type HTTP interface {
	Do(*http.Request) (*http.Response, error)
}

type Runtime interface {
	HTTP() HTTP
	// Transport is for a library that brings its own client. It has the same limits on where
	// a request may go, and none on time, so give every call a context.
	Transport() http.RoundTripper
	Now() time.Time
	// Log accepts only a predefined event, never configuration or response text.
	Log(Event)
}

type Event uint8

const (
	Refused Event = iota
	Unreachable
	Limited
)

var phone = regexp.MustCompile(`^\+[1-9][0-9]{6,14}$`)

func Endpoint(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.Fragment == ""
}

// Complete is a copy of settings without empty ones, and with the default of each that's left out.
func (i Info) Complete(settings map[string]string) map[string]string {
	out := map[string]string{}
	maps.Copy(out, settings)
	for _, f := range i.Fields {
		if out[f.Name] = cmp.Or(out[f.Name], f.Default); out[f.Name] == "" {
			delete(out, f.Name)
		}
	}
	return out
}

// way returns whether a setting belongs to the way to connect that the others are for, and false when
// they're for several ways at once.
func (i Info) way(cfg map[string]string) (func(name string) bool, bool) {
	all := func(string) bool { return true }
	if len(i.Display.Ways) == 0 {
		return all, true
	}
	for _, w := range i.Display.Ways {
		has := func(name string) bool { return slices.Contains(w.Fields, name) }
		if !slices.ContainsFunc(i.Fields, func(f Field) bool { return cfg[f.Name] != "" && !has(f.Name) }) {
			return has, true
		}
	}
	return all, false
}

// Check returns only field names from the schema, never submitted keys or values. Patterns
// come last, after everything that holds for any provider.
func (i Info) Check(cfg map[string]string) (string, string) {
	if len(cfg) > len(i.Fields) {
		return "config", "unknown setting"
	}
	has, ok := i.way(cfg)
	if !ok {
		return "config", "use the settings of only one way to connect it"
	}
	count := 0
	for _, f := range i.Fields {
		v, ok := cfg[f.Name]
		if ok {
			count++
		}
		if f.Required && has(f.Name) && strings.TrimSpace(v) == "" {
			return f.Name, "is required"
		}
		if v == "" {
			continue
		}
		if strings.ContainsAny(v, "\r\n\x00") {
			return f.Name, "use a single line"
		}
		switch f.Type {
		case "url":
			if !Endpoint(v) {
				return f.Name, "use an HTTP or HTTPS address without credentials"
			}
		case "phone":
			if !phone.MatchString(v) {
				return f.Name, "include the country code starting with +"
			}
		case "email":
			if _, err := mail.ParseAddress(v); err != nil {
				return f.Name, "use a valid email address"
			}
		case "boolean":
			if v != "true" && v != "false" {
				return f.Name, "use true or false"
			}
		case "number":
			if n, err := strconv.ParseFloat(v, 64); err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
				return f.Name, "use a number"
			}
		case "select":
			if !slices.Contains(f.Options, v) {
				return f.Name, "choose a listed value"
			}
		}
	}
	if count != len(cfg) {
		return "config", "unknown setting"
	}
	for _, f := range i.Fields {
		if v := cfg[f.Name]; f.Pattern != "" && v != "" {
			if ok, err := regexp.MatchString(f.Pattern, v); err != nil || !ok {
				return f.Name, "invalid format"
			}
		}
	}
	return "", ""
}

// Invalid is an error about one setting. What it says is shown as it is, so it must not
// repeat what was submitted.
func Invalid(field, format string, args ...any) error { return domain.Invalid(field, format, args...) }

type runtime struct {
	client *http.Client
	clock  interface{ Now() time.Time }
	log    *slog.Logger
}

func NewRuntime(client *http.Client, clock interface{ Now() time.Time }, log *slog.Logger) Runtime {
	return runtime{client, clock, log}
}

// sender and carrier hide the client, so that nobody can change one that others use too.
type sender struct{ client *http.Client }

func (s sender) Do(r *http.Request) (*http.Response, error) {
	return s.client.Do(r) //nolint:gosec // the client decides where a request may go
}

type carrier struct{ client *http.Client }

func (c carrier) RoundTrip(r *http.Request) (*http.Response, error) {
	next := c.client.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(r)
}

func (r runtime) HTTP() HTTP                   { return sender{r.client} }
func (r runtime) Transport() http.RoundTripper { return carrier{r.client} }
func (r runtime) Now() time.Time               { return r.clock.Now() }
func (r runtime) Log(e Event) {
	if r.log != nil {
		r.log.Warn("Integration request failed", "event", uint8(e))
	}
}
