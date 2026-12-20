package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestArgumentsHaveOneForm(t *testing.T) {
	for in, want := range map[string]string{
		``:                              `{}`,
		`null`:                          `{}`,
		` { "b" : 1 , "a" : [ ] } `:     `{"a":[],"b":1}`,
		`{"a":1.0}`:                     `{"a":1}`,
		`{"a":1e2}`:                     `{"a":100}`,
		`{"a":-0}`:                      `{"a":0}`,
		`{"a":-0.0}`:                    `{"a":0}`,
		`{"a":0.10}`:                    `{"a":0.1}`,
		`{"a":12345678901234567890123}`: `{"a":12345678901234567890123}`,
		`{"a":1e300}`:                   `{"a":1e+300}`,
		`{"a":9007199254740993}`:        `{"a":9007199254740993}`,
		`{"a":9007199254740993.0}`:      `{"a":9007199254740993}`,
		`{"a":9.007199254740993e15}`:    `{"a":9007199254740993}`,
		`{"a":1e22}`:                    `{"a":10000000000000000000000}`,
		`{"a":-2.5E-7}`:                 `{"a":-2.5e-07}`,
		`{"a":0e999999999}`:             `{"a":0}`,
		`{"a":"\u0070hotos"}`:           `{"a":"photos"}`,
		`{"a":"<b>&"}`:                  `{"a":"<b>&"}`,
		`{"a":{"z":null,"b":true}}`:     `{"a":{"b":true,"z":null}}`,
	} {
		args, err := parseArgs(json.RawMessage(in))
		if err != nil {
			t.Errorf("%s: %v", in, err)
			continue
		}
		got, err := canonical(args)
		if err != nil || string(got) != want {
			t.Errorf("%s: got %s (%v), want %s", in, got, err, want)
		}
		again, err := parseArgs(got)
		if err != nil {
			t.Fatal(err)
		}
		if twice, _ := canonical(again); string(twice) != want {
			t.Errorf("%s: reading it again gives %s", in, twice)
		}
	}
}

func TestArgumentsRefused(t *testing.T) {
	for in, why := range map[string]string{
		`{"a":1,"a":2}`:                          `has "a" twice`,
		`{"a":1,"\u0061":2}`:                     `has "a" twice`,
		`{"x":{"a":1,"a":1}}`:                    `x: has "a" twice`,
		`{"x":[{"a":1,"a":1}]}`:                  `has "a" twice`,
		`{"a":1e999}`:                            "out of range",
		`{"a":-1e999}`:                           "out of range",
		`{"a":NaN}`:                              "valid JSON",
		`{"a":Infinity}`:                         "valid JSON",
		`{"a":1} {"a":2}`:                        "valid JSON",
		`{"a":1}x`:                               "valid JSON",
		`[1]`:                                    "must be a JSON object",
		`"a"`:                                    "must be a JSON object",
		"{\"a\":\"\xff\"}":                       "UTF-8",
		`{"a":` + strings.Repeat("9", 400) + `}`: "out of range",
		`{"a":` + strings.Repeat("9", 100) + `}`: "out of range",
		`{"a":` + strings.Repeat("[", 30) + strings.Repeat("]", 30) + `}`: "nested too deeply",
		`{"a":"` + strings.Repeat("x", maxArgsBytes) + `"}`:               "longer than",
	} {
		_, err := parseArgs(json.RawMessage(in))
		var invalid *domain.InvalidError
		if !errors.As(err, &invalid) || !strings.Contains(err.Error(), why) {
			t.Errorf("%.40s: got %v, want %q", in, err, why)
		}
	}
}

func TestArgumentTexts(t *testing.T) {
	args, err := parseArgs(json.RawMessage(`{"s":"a b","n":1.50,"l":["<",1],"b":false,"o":{"b":1,"a":2}}`))
	if err != nil {
		t.Fatal(err)
	}
	texts, err := argTexts(args)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"s": "a b", "n": "1.5", "l": `["<",1]`, "b": "false", "o": `{"a":2,"b":1}`} {
		if texts[name] != want {
			t.Errorf("%s: %v, want %s", name, texts[name], want)
		}
	}
}

func FuzzArguments(f *testing.F) {
	f.Add(`{"a":1,"b":[1.5,"x",null]}`)
	f.Add(`{"a":{"a":1}}`)
	f.Fuzz(func(t *testing.T, in string) {
		args, err := parseArgs(json.RawMessage(in))
		if err != nil {
			return
		}
		once, err := canonical(args)
		if err != nil {
			t.Fatal(err)
		}
		again, err := parseArgs(once)
		if err != nil {
			t.Fatalf("%q became %q, which isn't accepted: %v", in, once, err)
		}
		if twice, _ := canonical(again); string(twice) != string(once) {
			t.Fatalf("%q has two forms: %q and %q", in, once, twice)
		}
	})
}
