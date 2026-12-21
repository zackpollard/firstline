package api

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/redact"
)

func init() {
	huma.DefaultArrayNullable = false
	huma.ErrorFormatter = func(format string, args ...any) string {
		for _, arg := range args {
			// What's wrong with a URL comes with the URL, which can have a password in it.
			if _, ok := arg.(error); ok {
				return strings.TrimSuffix(format, ": %v")
			}
		}
		return fmt.Sprintf(format, args...)
	}
}

// noNulls is a response transformer that turns nil slices and maps into empty
// ones, so clients never have to check lists for null.
func noNulls(_ huma.Context, _ string, v any) (any, error) {
	if v == nil {
		return v, nil
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		if !rv.IsNil() {
			fill(rv.Elem())
		}
		return v, nil
	}
	// Values in an interface aren't settable, so work on a copy.
	c := reflect.New(rv.Type()).Elem()
	c.Set(rv)
	fill(c)
	return c.Interface(), nil
}

// noEcho is a response transformer that leaves what was sent out of validation errors. It can
// be a whole form with a token or a private key in it. The name of an unknown field stays,
// because it says what to fix, unless it looks like a credential itself.
func noEcho(_ huma.Context, _ string, v any) (any, error) {
	if problem, ok := v.(*huma.ErrorModel); ok {
		for _, detail := range problem.Errors {
			detail.Value, detail.Location = nil, redact.Secrets(detail.Location)
		}
	}
	return v, nil
}

func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			fill(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Field(i); f.CanSet() {
				fill(f)
			}
		}
	case reflect.Slice:
		if v.IsNil() {
			// Raw JSON is a byte slice; null is its honest empty value.
			if v.CanSet() && v.Type().Elem().Kind() != reflect.Uint8 {
				v.Set(reflect.MakeSlice(v.Type(), 0, 0))
			}
			return
		}
		if k := v.Type().Elem().Kind(); k == reflect.Struct || k == reflect.Pointer || k == reflect.Slice {
			for i := range v.Len() {
				fill(v.Index(i))
			}
		}
	case reflect.Map:
		if v.IsNil() && v.CanSet() {
			v.Set(reflect.MakeMap(v.Type()))
		}
	}
}
