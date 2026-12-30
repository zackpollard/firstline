package firstline

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Firstline has a table of all that a plugin is given and can answer. The kit says the same, key by key.
func TestTheAPI(t *testing.T) {
	raw, err := os.ReadFile("../../internal/plugin/api/testdata/1/api.json")
	if _, none := os.Stat("../../internal"); errors.Is(none, fs.ErrNotExist) {
		t.Skip("this is the kit alone, without Firstline")
	} else if err != nil {
		t.Fatal(err)
	}
	var api struct {
		Families []struct {
			Name      string
			Functions []struct{ Name string }
		}
		Objects []struct {
			Name string
			Keys []struct {
				Name, Type, Unit string
				Values           []string
			}
		}
	}
	if err := json.Unmarshal(raw, &api); err != nil {
		t.Fatal(err)
	}
	objects := map[string]map[string]string{}
	for _, o := range api.Objects {
		objects[o.Name] = map[string]string{}
		for _, k := range o.Keys {
			objects[o.Name][k.Name] = k.Type + k.Unit
			if k.Name != "kind" {
				continue
			}
			ours := slices.Clone(kinds)
			if o.Name == "Problem" {
				ours = append(ours, Private, Timeout, Unreachable, TooLarge)
			}
			if !reflect.DeepEqual(k.Values, texts(ours)) {
				t.Errorf("the kinds of %s are %v, and here %v", o.Name, k.Values, ours)
			}
		}
	}
	for _, v := range []any{StoreKey{}, Message{}, Signal{}, Page{}, Sent{}} {
		of, got := reflect.TypeOf(v), map[string]string{}
		for i := range of.NumField() {
			f := of.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			switch f.Type {
			case reflect.TypeFor[string]():
				got[name] = "string"
			case reflect.TypeFor[bool]():
				got[name] = "boolean"
			case reflect.TypeFor[time.Time]():
				got[name] = "stringISO 8601"
			case reflect.TypeFor[[]byte](): // a message arrives beside the JSON
				got["body"] = "string"
			case reflect.TypeFor[map[string]string]():
				got[name] = "Record<string, string>"
				if of.Name() == "Signal" { // numbers, true and false would become text there
					got[name] = "Record<string, string | number | boolean>"
				}
			}
		}
		if want := objects[of.Name()]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s has %v, and here %v", of.Name(), want, got)
		}
	}
	ProvideSecretStore("secretStore", nil)
	ProvideChannel("channel", nil)
	ProvideSource("source", nil)
	ProvideTools("tools", nil, nil)
	defer clear(provided)
	for _, f := range api.Families {
		if len(f.Functions) != len(provided[f.Name].functions) {
			t.Errorf("%s has %v, and here %d functions", f.Name, f.Functions, len(provided[f.Name].functions))
		}
		for _, fn := range f.Functions {
			if provided[f.Name].functions[fn.Name] == nil {
				t.Errorf("%s has no %s here", f.Name, fn.Name)
			}
		}
	}
}

func texts(kinds []Kind) (out []string) {
	for _, k := range kinds {
		out = append(out, string(k))
	}
	return out
}
