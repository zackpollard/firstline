package api

import (
	"reflect"
	"strings"
	"sync"
	"time"
)

// Object is one kind of object that the code is given or returns.
type Object struct {
	Name string
	Keys []Key
}

// Key is one of its keys.
type Key struct {
	Name     string
	Type     string // as TypeScript writes it
	Unit     string
	Required bool
	Values   []string // the only ones, if there are any
	Since    string
	Doc      string
}

// Objects describes everything that the tables name, for the reference and an author's editor.
func Objects() []Object {
	of := func(t reflect.Type) Object { return Object{t.Name(), keysOf(t)} }
	return append([]Object{
		context, of(reflect.TypeFor[StoreKey]()), of(reflect.TypeFor[Message]()), of(reflect.TypeFor[Signal]()),
		of(reflect.TypeFor[Page]()), of(reflect.TypeFor[Sent]()),
		of(reflect.TypeFor[FetchOptions]()), of(reflect.TypeFor[ProblemOptions]()),
	}, inGlobals...)
}

// Options returns the names that fetch or problem takes.
func Options[T FetchOptions | ProblemOptions]() (names []string) {
	for _, k := range keysOf(reflect.TypeFor[T]()) {
		names = append(names, k.Name)
	}
	return names
}

// ValuesOf returns the only values that one key can have.
func ValuesOf[T FetchOptions | ProblemOptions](name string) []string {
	for _, k := range keysOf(reflect.TypeFor[T]()) {
		if k.Name == name {
			return k.Values
		}
	}
	return nil
}

var keys sync.Map // of what keysOf returned

// keysOf reads the tags of a struct. What encoding/json leaves out when it's empty is optional.
func keysOf(t reflect.Type) []Key {
	if known, ok := keys.Load(t); ok {
		return known.([]Key)
	}
	out := make([]Key, 0, t.NumField())
	for f := range t.Fields() {
		name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
		k := Key{Name: name, Type: f.Tag.Get("type"), Unit: f.Tag.Get("unit"), Required: !strings.Contains(options, "omit"), Since: since, Doc: f.Tag.Get("doc")}
		if later, ok := f.Tag.Lookup("since"); ok {
			k.Since = later
		}
		if values, ok := f.Tag.Lookup("values"); ok {
			k.Values = strings.Split(values, ",")
		}
		if k.Type == "" {
			k.Type = typeName(f.Type)
		}
		if f.Type == reflect.TypeFor[time.Time]() {
			k.Unit = "ISO 8601"
		}
		out = append(out, k)
	}
	keys.Store(t, out)
	return out
}

func typeName(t reflect.Type) string {
	switch t {
	case reflect.TypeFor[time.Time]():
		return "string"
	case reflect.TypeFor[Arguments]():
		return "any"
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Float64:
		return "number"
	case reflect.Map:
		return "Record<string, " + typeName(t.Elem()) + ">"
	case reflect.Slice:
		return typeName(t.Elem()) + "[]"
	case reflect.Struct:
		return t.Name()
	}
	return "any"
}
