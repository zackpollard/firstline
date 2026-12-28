package api

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func said(err error) string {
	var c *Crash
	if errors.As(err, &c) {
		return c.Text
	}
	if err != nil {
		return "not a crash: " + err.Error()
	}
	return ""
}

func TestAnAnswerIsReadStrictly(t *testing.T) {
	nothing := func(raw Raw) error { return ReadNothing(raw) }
	text := func(raw Raw) error { _, err := ReadText(raw); return err }
	keys := func(raw Raw) error { _, err := ReadStoreKeys(raw); return err }
	sent := func(raw Raw) error { _, err := ReadSent(raw); return err }
	for _, c := range []struct {
		read func(Raw) error
		raw  string
		want string
	}{
		{nothing, ``, ""},
		{nothing, `{"ok":true}`, "it returned something"},

		{text, `"a"`, ""},
		{text, `""`, ""},
		{text, `12`, "has to be text, not a number"},
		{text, ``, "has to be text, not nothing"},
		{text, `null`, "not null"},
		{text, `"a\u0000b"`, "null character"},
		{text, `"a" "b"`, "isn't JSON"},

		{keys, `[]`, ""},
		{keys, `[{"key":"a"},{"key":"b","name":"B"}]`, ""},
		{keys, ``, "has to return a list, not nothing"},
		{keys, `{"key":"a"}`, "has to return a list, not an object"},
		{keys, `[{"key":"a"},{"name":"B"}]`, "entry 1 has no key"},
		{keys, `[{"key":""}]`, "entry 0 is wrong: key is empty"},
		{keys, `[{"key":"a","nam":"B"}]`, `entry 0 has "nam", which nothing knows. There's key, name`},
		{keys, `[{"Key":"a"}]`, `entry 0 has "Key", which nothing knows`},
		{keys, `[{"key":"a","key":"b"}]`, "entry 0 has key twice"},
		{keys, `[{"key":7}]`, "key has to be text, not a number"},
		{keys, `[{"key":"a","name":null}]`, "name has to be text, not null"},
		{keys, `["a"]`, "entry 0 has to be an object, not text"},
		{keys, `[{"key":"a"}`, "isn't JSON"},
		{keys, `[{"key":"a"}] []`, "isn't JSON"},
		{keys, `[{"key":"a"},]`, "isn't JSON"},
		{keys, "[" + strings.Repeat(`{"key":"a"},`, ReturnEntries-1) + `{"key":"a"}]`, ""},
		{keys, "[" + strings.Repeat(`{"key":"a"},`, ReturnEntries) + `{"key":"a"}]`, "more than 5000 entries"},

		{sent, `{}`, ""},
		{sent, `{"ref":"1"}`, ""},
		{sent, ``, "has to be an object, not nothing"},
		{sent, `{"ref":"1","id":2}`, `has "id"`},
		{sent, `[]`, "has to be an object, not a list"},
	} {
		got := said(c.read(Raw(c.raw)))
		if c.want == "" && got != "" || !strings.Contains(got, c.want) {
			t.Errorf("%.60s: got %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestAWrongAlertDoesNotSpoilTheOthers(t *testing.T) {
	got, wrong, err := ReadSignals(Raw(`[
		{"key":"a","state":"firing","labels":{"room":"cellar","floor":-1,"wet":true},"changedAt":"2026-12-24T11:00:00+01:00","impact":"degraded"},
		{"key":"b","state":"broken"},
		{"key":"c","state":"ok","secretKey":true,"payload":"p","summary":"s","url":"https://example.com","name":"C"},
		{"key":"d"},
		{"heartbeat":true},
		{"key":"e","state":"ok","labels":{"list":[1]}},
		{"key":"f","state":"ok","changedAt":"yesterday"},
		{"key":"g","state":"ok","impact":"huge"},
		{"key":"` + strings.Repeat("k", 1025) + `","state":"ok"},
		{"state":"ok"},
		{"key":"","state":"ok"},
		7
	]`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Signal{
		{Key: "a", State: "firing", Labels: Labels{"room": "cellar", "floor": "-1", "wet": "true"}, ChangedAt: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), Impact: "degraded"},
		{Key: "c", State: "ok", SecretKey: true, Payload: "p", Summary: "s", URL: "https://example.com", Name: "C"},
		{Heartbeat: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if wrong == nil || wrong.Count != 9 || strings.Count(wrong.Text, "\n") != firstWrong-1 {
		t.Fatalf("got %+v", wrong)
	}
	for _, text := range []string{`entry 1 is wrong: state is "broken". It can be firing, ok, unknown`, "entry 3 has no state", `entry 5 is wrong: labels have "list" with a list`, `entry 6 is wrong: changedAt is "yesterday"`} {
		if !strings.Contains(wrong.Text, text) {
			t.Errorf("%q isn't in %q", text, wrong.Text)
		}
	}
	for _, raw := range []string{``, `{}`, `[{"key":"a","state":"ok"}`, `null`} {
		if _, _, err := ReadSignals(Raw(raw)); said(err) == "" {
			t.Errorf("%q was read", raw)
		}
	}
}

func TestATool(t *testing.T) {
	for raw, want := range map[string]string{`"a\nb"`: "a\nb", `{"a": 1}`: `{"a": 1}`, `7`: "7", `null`: "null"} {
		if got, err := ReadAny(Raw(raw)); err != nil || got != want {
			t.Errorf("%s: got %q, %v", raw, got, err)
		}
	}
	if _, err := ReadAny(Raw(`{"a"`)); said(err) == "" {
		t.Error("half an object was read")
	}
	// A forgotten return would be an answer that whoever asked believes.
	if _, err := ReadAny(nil); !strings.Contains(said(err), "it returned nothing") {
		t.Errorf("nothing at all was read: %v", err)
	}
}

// A process that's no longer ours can send whatever fits into its limit. What the server makes of
// that has to stay small, because four calls of a plugin run at once.
func TestTheLargestAnswerStaysSmall(t *testing.T) {
	many := func(before, each, after string) Raw {
		n := (ReturnSize - len(before) - len(after)) / len(each)
		return Raw(before + strings.TrimSuffix(strings.Repeat(each, n), ",") + after)
	}
	labels := &strings.Builder{}
	for i := 0; labels.Len() < ReturnSize-100; i++ {
		labels.WriteString(`"` + string(rune('a'+i%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i/676%26)) + string(rune('a'+i/17576%26)) + `":1,`)
	}
	for name, raw := range map[string]Raw{
		"empty entries": many("[", `{},`, "]"),
		"numbers":       many("[", `1,`, "]"),
		"labels":        Raw(`[{"key":"a","state":"ok","labels":{` + strings.TrimSuffix(labels.String(), ",") + `}}]`),
		"deep":          Raw(strings.Repeat("[", ReturnSize)),
		"unknown keys":  many(`[{"key":"a","state":"ok",`, `"x":1,`, "}]"),
	} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		got, _, err := ReadSignals(raw)
		runtime.GC()
		runtime.ReadMemStats(&after)
		all, kept := (after.TotalAlloc-before.TotalAlloc)>>20, (int64(after.HeapAlloc)-int64(before.HeapAlloc))>>20
		t.Logf("%s: %d entries, %d MB in all, %d MB kept, %v", name, len(got), all, kept, err)
		if all > 200 || kept > 50 {
			t.Errorf("%s: it took %d MB to read, and %d MB stayed", name, all, kept)
		}
		runtime.KeepAlive(raw)
		runtime.KeepAlive(got)
	}
}

func TestNoErrorRepeatsWhatAPluginSays(t *testing.T) {
	for _, err := range []error{&Crash{Text: "private-value"}, &Problem{Text: "private-value", Field: "private-value"}} {
		if strings.Contains(err.Error(), "private") {
			t.Errorf("%q", err)
		}
	}
}
