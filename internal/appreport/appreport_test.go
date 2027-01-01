package appreport

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// textKey is the key a problem gets when the text itself is its identity.
func textKey(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum)[:16]
}

// problems reads an answer and fails the test when it is refused.
func problems(t *testing.T, answer string, r Rules) []Problem {
	t.Helper()
	report, err := Read([]byte(answer), r, nil)
	if err != nil {
		t.Fatal(err)
	}
	return report.Problems
}

func textsOf(ps []Problem) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.Text)
	}
	return out
}

func TestListLeadsToTheEntries(t *testing.T) {
	for _, tc := range []struct {
		answer string
		list   string
		want   []string
	}{
		{`{"data":{"issues":[{"message":"a"},{"message":"b"}]}}`, "data.issues", []string{"a", "b"}},
		{`[{"message":"a"},{"message":"b"}]`, "", []string{"a", "b"}},
		// An object's entries come in the order of their sorted names, not of the answer.
		{`{"b":{"message":"2"},"a":{"message":"1"}}`, "", []string{"1", "2"}},
		{`{"data":{"issues":null}}`, "data.issues", nil},
		{`null`, "", nil},
		{`{"data":{"issues":[]}}`, "data.issues", nil},
		// It goes into every element of an array, and one that leads on is enough.
		{`{"data":[{"issues":[{"message":"a"}]},{"other":1},{"issues":{"y":{"message":"c"},"x":{"message":"b"}}}]}`, "data.issues", []string{"a", "b", "c"}},
		{`[[{"issues":[{"message":"a"}]}],[{"issues":null}]]`, "issues", []string{"a"}},
		{`{"data":[{"issues":[]}]}`, "data.issues", nil},
	} {
		got := problems(t, tc.answer, Rules{List: tc.list, Text: []string{"message"}})
		if !slices.Equal(textsOf(got), tc.want) {
			t.Errorf("%s list %q: got %v, want %v", tc.answer, tc.list, textsOf(got), tc.want)
		}
	}
}

func TestListErrorsNameThePath(t *testing.T) {
	for _, tc := range []struct {
		answer, list, path string
	}{
		{`{"data":{}}`, "data.issues", "data.issues"},
		{`{"other":1}`, "data.issues", "data.issues"},
		{`{"data":{"issues":"nope"}}`, "data.issues", "data.issues"},
		{`{"data":{"issues":42}}`, "data.issues", "data.issues"},
		{`{"data":[]}`, "data.issues", "data.issues"}, // no element, so none that leads on
		{`{"data":[{"other":[]},7]}`, "data.issues", "data.issues"},
		{`{"data":[{"issues":[]},{"issues":7}]}`, "data.issues", `"data.issues" isn't an array or an object`},
		// Something else in the array may be what's left of an element, so the others don't speak for it.
		{`{"data":[{"issues":[]},null]}`, "data.issues", `"data.issues" isn't in every part`},
		{`{"data":[{"issues":[]},"gone"]}`, "data.issues", `"data.issues" isn't in every part`},
		{`{"data":[[null,{"issues":[{"message":"a"}]}],{"issues":[]}]}`, "data.issues", `"data.issues" isn't in every part`},
		{`null`, "data.issues", "data.issues"},
		{`42`, "", ""},
		{`"text"`, "", ""},
		{`true`, "", ""},
	} {
		_, err := Read([]byte(tc.answer), Rules{List: tc.list, Text: []string{"message"}}, nil)
		if err == nil {
			t.Errorf("%s list %q: no error", tc.answer, tc.list)
			continue
		}
		if tc.path != "" && !strings.Contains(err.Error(), tc.path) {
			t.Errorf("%s list %q: error %q does not name the path", tc.answer, tc.list, err.Error())
		}
	}
}

func TestNameOfAnEntry(t *testing.T) {
	const answer = `{"data":[{"lines":{"b":{"up":false},"a":{"up":false},"c":{"up":true}}},{"kind":"other"}]}`
	down := map[string][]string{"up": {"false"}}
	got := problems(t, answer, Rules{List: "data.lines", Only: down, ID: []string{NameOf}, Text: []string{NameOf}})
	if !slices.Equal(textsOf(got), []string{"a", "b"}) || got[0].Key == got[1].Key {
		t.Fatal(got)
	}
	// It's the name that keeps it the same problem, whatever else changes.
	again := problems(t, `{"data":[{"lines":{"b":{"up":false,"since":7}}}]}`, Rules{List: "data.lines", Only: down, ID: []string{NameOf}, Text: []string{"since", NameOf}})
	if len(again) != 1 || again[0].Key != got[1].Key || again[0].Text != "7: b" {
		t.Fatal(again)
	}
	for _, tc := range []struct {
		name, answer string
		rules        Rules
		want         []string
	}{
		{"only some names", `{"a":{"up":false},"b":{"up":false}}`, Rules{Only: map[string][]string{NameOf: {"b"}}, Text: []string{NameOf}}, []string{"b"}},
		{"beside a plain string", `{"disk":"full"}`, Rules{Text: []string{NameOf, "message"}}, []string{"disk: full"}},
		{"none in an array", `[{"up":false}]`, Rules{Text: []string{NameOf}}, []string{"The app gave no details"}},
		{"plain strings in an array", `["disk full","fan failed"]`, Rules{Text: []string{NameOf}}, []string{"disk full", "fan failed"}},
		{"not further inside", `{"a":{"b":{"up":false}}}`, Rules{Text: []string{"b." + NameOf}}, []string{"The app gave no details"}},
		{"a field that's called that", `{"a":{"@name":"own"}}`, Rules{Text: []string{NameOf}}, []string{"own"}},
	} {
		if got := textsOf(problems(t, tc.answer, tc.rules)); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
	// A name is masked like any other value.
	report, err := Read([]byte(`{"hunter2":{"up":false}}`), Rules{ID: []string{NameOf}, Text: []string{NameOf}}, func(s string) string { return strings.ReplaceAll(s, "hunter2", "***") })
	masked := problems(t, `{"***":{"up":false}}`, Rules{ID: []string{NameOf}, Text: []string{NameOf}})
	if err != nil || len(report.Problems) != 1 || report.Problems[0] != masked[0] {
		t.Fatal(report, masked, err)
	}
}

func TestAnyValue(t *testing.T) {
	const answer = `{"a":{"down":0},"b":{"up":7},"c":{"down":null},"d":{"down":""},"e":{"down":[]},"f":{"down":false},"g":{"down":{}},"h":{"down":{"code":503}},"i":{"down":[{},{"code":1}]},"j":{"down":[null,""]},"k":"plain","l":{"down":"*"},"m":{"down":"@any"}}`
	got := problems(t, answer, Rules{Only: map[string][]string{"down": {Any}}, Text: []string{NameOf}})
	if !slices.Equal(textsOf(got), []string{"a", "f", "h", "i", "l", "m"}) {
		t.Fatal(textsOf(got))
	}
	got = problems(t, `{"a":{"x":[{"y":1},{"z":2}]},"b":{"x":[{"y":1}]},"c":{"x":3}}`, Rules{Only: map[string][]string{"x.z": {Any}, NameOf: {Any}}, Text: []string{NameOf}})
	if !slices.Equal(textsOf(got), []string{"a"}) {
		t.Fatal(textsOf(got))
	}
	for name, tc := range map[string]struct {
		rules Rules
		newer bool
	}{
		"plain":        {Rules{Only: map[string][]string{"a": {"b"}}, ID: []string{"c"}, Text: []string{"d"}, Link: "e"}, false},
		"any":          {Rules{Only: map[string][]string{"a": {"b", Any}}, Text: []string{"d"}}, true},
		"name in id":   {Rules{ID: []string{"c", NameOf}, Text: []string{"d"}}, true},
		"except":       {Rules{Except: map[string][]string{"a": {"b"}}, Text: []string{"d"}}, true},
		"name in only": {Rules{Only: map[string][]string{NameOf: {"b"}}, Text: []string{"d"}}, true},
	} {
		if tc.rules.Newer() != tc.newer {
			t.Error(name)
		}
	}
}

func TestExceptTheseEntries(t *testing.T) {
	const cameras = `[
		{"name":"gate","site":"home","disks":[]},
		{"name":"yard","site":"home","disks":[{"id":1,"failed":true},{"id":2,"failed":true}]},
		{"name":"shed","site":"home","disks":[{"id":3,"failed":true},{"id":4,"failed":false}]},
		{"name":"lake","site":"away","disks":[]},
		{"name":"barn","site":"home"},
		{"name":"door","site":"home","disks":null}
	]`
	type rules = map[string][]string
	for _, tc := range []struct {
		name         string
		only, except rules
		want         []string
	}{
		{"nothing there", nil, rules{"disks.id": {Any}}, []string{"gate", "lake", "barn", "door"}},
		{"one of the fields is enough", nil, rules{"disks.id": {Any}, "site": {"away"}}, []string{"gate", "barn", "door"}},
		{"one of the values is enough", nil, rules{"name": {"gate", "yard", "shed"}, "site": {"abroad", "away"}}, []string{"barn", "door"}},
		{"every one of them", rules{"disks.failed": {"true"}}, rules{"disks.failed": {"false"}}, []string{"yard"}},
		{"a field that none has", nil, rules{"colour": {Any, "red"}}, []string{"gate", "yard", "shed", "lake", "barn", "door"}},
		{"what Only counts is passed over too", rules{"site": {"home"}}, rules{"site": {"home"}}, nil},
	} {
		got := textsOf(problems(t, cameras, Rules{Only: tc.only, Except: tc.except, Text: []string{"name"}}))
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q", tc.name, got)
		}
	}
	got := problems(t, `{"a":{"up":false},"b":{"up":false},"c":"plain"}`, Rules{Except: rules{NameOf: {"b"}}, Text: []string{NameOf}})
	if !slices.Equal(textsOf(got), []string{"a", "c"}) {
		t.Error(textsOf(got))
	}
}

func TestAnswerMustBeOneJSONValue(t *testing.T) {
	for _, answer := range []string{
		``,
		`   `,
		`not json`,
		`{"issues":`,
		`{} {}`,
		`{} trailing`,
		"{}\n{}",
		`[] ]`,
	} {
		if _, err := Read([]byte(answer), Rules{Text: []string{"message"}}, nil); err == nil {
			t.Errorf("%q: no error", answer)
		}
	}
	// Space after the one value is fine.
	if _, err := Read([]byte("[] \n\t "), Rules{Text: []string{"message"}}, nil); err != nil {
		t.Error(err)
	}
}

func TestStringEntryStandsInEveryTextField(t *testing.T) {
	got := problems(t, `["boom"]`, Rules{Text: []string{"message", "detail"}})
	if len(got) != 1 || got[0].Text != "boom: boom" {
		t.Fatal(got)
	}
	// Only and ID find nothing in a string entry.
	got = problems(t, `["boom"]`, Rules{Text: []string{"message"}, Only: map[string][]string{"state": {"down"}}})
	if len(got) != 0 {
		t.Fatal(got)
	}
	got = problems(t, `["boom"]`, Rules{Text: []string{"message"}, ID: []string{"id"}})
	if len(got) != 1 || got[0].Key != textKey("boom") {
		t.Fatal(got)
	}
}

func TestOtherEntryKindsAreAnError(t *testing.T) {
	for _, answer := range []string{`[42]`, `[1.5]`, `[true]`, `[null]`, `[["x"]]`, `[{"message":"a"},42]`} {
		if _, err := Read([]byte(answer), Rules{Text: []string{"message"}}, nil); err == nil {
			t.Errorf("%s: no error", answer)
		}
	}
}

func TestPathsGoThroughObjectsAndArrays(t *testing.T) {
	rules := Rules{Text: []string{"failures.message"}}
	got := problems(t, `[{"failures":[{"message":"a"},{"message":"b"}]}]`, rules)
	if len(got) != 1 || got[0].Text != "a; b" {
		t.Fatal(got)
	}
	// An array at the end of a path gives each of its elements.
	got = problems(t, `[{"tags":["a","b"]}]`, Rules{Text: []string{"tags"}})
	if len(got) != 1 || got[0].Text != "a; b" {
		t.Fatal(got)
	}
	// A scalar met before the path ends gives nothing.
	got = problems(t, `[{"failures":"none"}]`, rules)
	if len(got) != 1 || got[0].Text != "The app gave no details" {
		t.Fatal(got)
	}
}

func TestNumbersKeepTheirDigits(t *testing.T) {
	for answer, want := range map[string]string{
		`[{"message":12345678901234567890}]`: "12345678901234567890",
		`[{"message":1.0}]`:                  "1.0",
		`[{"message":1e3}]`:                  "1e3",
		`[{"message":-0.5}]`:                 "-0.5",
		`[{"message":false}]`:                "false",
		`[{"message":true}]`:                 "true",
	} {
		got := problems(t, answer, Rules{Text: []string{"message"}})
		if len(got) != 1 || got[0].Text != want {
			t.Errorf("%s: got %v, want %q", answer, textsOf(got), want)
		}
	}
}

func TestWhatGivesNoText(t *testing.T) {
	for _, answer := range []string{
		`[{"message":null}]`,
		`[{"other":"x"}]`,
		`[{"message":{}}]`,
		`[{"message":""}]`,
		`[{"message":[]}]`,
		`[{"message":[""]}]`,
		`[{"message":[null,{}]}]`,
	} {
		got := problems(t, answer, Rules{Text: []string{"message"}})
		if len(got) != 1 || got[0].Text != "The app gave no details" {
			t.Errorf("%s: got %v", answer, textsOf(got))
		}
	}
}

func TestOnlySaysWhichEntriesCount(t *testing.T) {
	rules := Rules{Text: []string{"message"}, Only: map[string][]string{"state": {"down"}}}
	got := problems(t, `[{"state":"down","message":"a"},{"state":"up","message":"b"}]`, rules)
	if !slices.Equal(textsOf(got), []string{"a"}) {
		t.Fatal(textsOf(got))
	}
	// Every named field has to have one of its values.
	rules.Only = map[string][]string{"state": {"down"}, "sev": {"high"}}
	got = problems(t, `[{"state":"down","sev":"low","message":"a"},{"state":"down","sev":"high","message":"b"}]`, rules)
	if !slices.Equal(textsOf(got), []string{"b"}) {
		t.Fatal(textsOf(got))
	}
	// One of several values is enough.
	got = problems(t, `[{"state":["up","down"],"message":"a"}]`, Rules{Text: []string{"message"}, Only: map[string][]string{"state": {"down"}}})
	if len(got) != 1 {
		t.Fatal(got)
	}
}

func TestOnlyComparesAsText(t *testing.T) {
	for _, tc := range []struct {
		answer, field, want string
		counts              bool
	}{
		{`[{"ok":false,"message":"a"}]`, "ok", "false", true},
		{`[{"ok":false,"message":"a"}]`, "ok", "true", false},
		{`[{"ok":true,"message":"a"}]`, "ok", "true", true},
		{`[{"code":1.0,"message":"a"}]`, "code", "1.0", true},
		{`[{"code":1.0,"message":"a"}]`, "code", "1", false},
		{`[{"code":12345678901234567890,"message":"a"}]`, "code", "12345678901234567890", true},
		{`[{"state":"Down","message":"a"}]`, "state", "down", false}, // exactly
	} {
		rules := Rules{Text: []string{"message"}, Only: map[string][]string{tc.field: {tc.want}}}
		got := problems(t, tc.answer, rules)
		if (len(got) == 1) != tc.counts {
			t.Errorf("%s only %s=%q: got %v", tc.answer, tc.field, tc.want, textsOf(got))
		}
	}
}

func TestTextJoinsFieldsAndValues(t *testing.T) {
	for _, tc := range []struct {
		answer string
		text   []string
		want   string
	}{
		{`[{"a":"1","b":"2"}]`, []string{"a", "b"}, "1: 2"},
		{`[{"a":["1","2"]}]`, []string{"a"}, "1; 2"},
		{`[{"a":["1","2"],"b":"3"}]`, []string{"a", "b"}, "1; 2: 3"},
		{`[{"a":"1"}]`, []string{"a", "b"}, "1"}, // a field without values adds nothing
		{`[{"b":"2"}]`, []string{"a", "b"}, "2"},
	} {
		got := problems(t, tc.answer, Rules{Text: tc.text})
		if len(got) != 1 || got[0].Text != tc.want {
			t.Errorf("%s %v: got %v, want %q", tc.answer, tc.text, textsOf(got), tc.want)
		}
	}
}

func TestTextCollapsesWhiteSpaceAndControlCharacters(t *testing.T) {
	got := problems(t, `[{"message":"  disk\t\n full\u0000  stop\u0007"}]`, Rules{Text: []string{"message"}})
	if len(got) != 1 || got[0].Text != "disk full stop" {
		t.Fatal(textsOf(got))
	}
}

func TestTextDropsValuesThatAreBlankAfterCollapsing(t *testing.T) {
	for _, tc := range []struct {
		answer string
		text   []string
		want   string
	}{
		{`[{"n":"   ","b":"y"}]`, []string{"n", "b"}, "y"},
		{`[{"n":"\t\n ","b":"y"}]`, []string{"n", "b"}, "y"},
		{`[{"a":["x","   ","y"]}]`, []string{"a"}, "x; y"},
		{`[{"n":"   "}]`, []string{"n"}, "The app gave no details"},
		{`["   "]`, []string{"a", "b"}, "The app gave no details"},
		// A value that is not blank keeps its own white space; only the joined text is collapsed.
		{`[{"n":" x ","b":"y"}]`, []string{"n", "b"}, "x : y"},
	} {
		got := problems(t, tc.answer, Rules{Text: tc.text})
		if len(got) != 1 || got[0].Text != tc.want {
			t.Errorf("%s %v: got %v, want %q", tc.answer, tc.text, textsOf(got), tc.want)
		}
	}
}

// An empty string gives nothing in every field, and each path says so in its own test: it leaves
// no separator in Text, counts as no ID value, and matches nothing in Only.
func TestEmptyStringGivesNothing(t *testing.T) {
	for _, tc := range []struct {
		answer string
		text   []string
		want   string
	}{
		{`[{"a":"","b":"y"}]`, []string{"a", "b"}, "y"},
		{`[{"a":["","x"]}]`, []string{"a"}, "x"},
	} {
		got := problems(t, tc.answer, Rules{Text: tc.text})
		if len(got) != 1 || got[0].Text != tc.want {
			t.Errorf("%s %v: got %v, want %q", tc.answer, tc.text, textsOf(got), tc.want)
		}
	}
	// An empty ID value counts as not found, so the text is the identity.
	got := problems(t, `[{"id":"","message":"m"}]`, Rules{Text: []string{"message"}, ID: []string{"id"}})
	if len(got) != 1 || got[0].Key != textKey("m") {
		t.Errorf("empty ID value: got %+v", got)
	}
	// An empty string matches nothing in Only, not even a listed empty value.
	got = problems(t, `[{"state":"","message":"m"}]`, Rules{Text: []string{"message"}, Only: map[string][]string{"state": {""}}})
	if len(got) != 0 {
		t.Errorf("empty Only value: got %+v", got)
	}
}

// Outside Text a value of only white space is still a value, as it was before.
func TestBlankValuesOutsideTextStayAsTheyAre(t *testing.T) {
	// The same blank ID value makes one problem of two entries.
	got := problems(t, `[{"id":"   ","message":"a"},{"id":"   ","message":"b"}]`, Rules{Text: []string{"message"}, ID: []string{"id"}})
	if len(got) != 1 || got[0].Text != "a" {
		t.Errorf("blank ID value: got %+v", got)
	}
	// A blank Only value matches the same listed value.
	got = problems(t, `[{"state":"   ","message":"m"}]`, Rules{Text: []string{"message"}, Only: map[string][]string{"state": {"   "}}})
	if len(got) != 1 {
		t.Errorf("blank Only value: got %+v", got)
	}
}

func TestTextIsCutAtMaxText(t *testing.T) {
	long := strings.Repeat("x", MaxText+1)
	got := problems(t, fmt.Sprintf(`[{"message":%q}]`, long), Rules{Text: []string{"message"}})
	if len(got) != 1 {
		t.Fatal(got)
	}
	if utf8.RuneCountInString(got[0].Text) != MaxText || !strings.HasSuffix(got[0].Text, "…") {
		t.Fatalf("cut text has %d characters and ends %q", utf8.RuneCountInString(got[0].Text), got[0].Text[len(got[0].Text)-3:])
	}
	if got[0].Text != strings.Repeat("x", MaxText-1)+"…" {
		t.Fatal("the cut text is not the first characters plus an ellipsis")
	}
	// Exactly MaxText characters are not cut.
	exact := strings.Repeat("x", MaxText)
	got = problems(t, fmt.Sprintf(`[{"message":%q}]`, exact), Rules{Text: []string{"message"}})
	if got[0].Text != exact {
		t.Fatal("a text of exactly MaxText characters was cut")
	}
	// Characters, not bytes: é takes two bytes.
	wide := strings.Repeat("é", MaxText+1)
	got = problems(t, fmt.Sprintf(`[{"message":%q}]`, wide), Rules{Text: []string{"message"}})
	if got[0].Text != strings.Repeat("é", MaxText-1)+"…" {
		t.Fatal("the cut counted bytes, not characters")
	}
}

// A text is masked before it's cut, not after: a cut can leave part of a credential
// that no pattern recognises any more. The key stays as it's computed now, over the
// text as it was before masking and cutting.
func TestTextIsMaskedBeforeItIsCut(t *testing.T) {
	const secret = "hunter2hunter2hunter2hunter2"
	// The credential starts before the cut and ends after it.
	text := strings.Repeat("x", 460) + ` password: "` + secret + `"`
	got := problems(t, fmt.Sprintf(`[{"message":%q}]`, text), Rules{Text: []string{"message"}})
	if len(got) != 1 {
		t.Fatal(got)
	}
	if strings.Contains(got[0].Text, "hunter2") {
		t.Errorf("part of the credential leaked past the cut: %q", got[0].Text[len(got[0].Text)-50:])
	}
	if !strings.Contains(got[0].Text, "[redacted]") {
		t.Errorf("the credential wasn't masked: %q", got[0].Text)
	}
	if n := utf8.RuneCountInString(got[0].Text); n > MaxText {
		t.Errorf("text has %d characters, want at most %d", n, MaxText)
	}
	if got[0].Key != textKey(text) {
		t.Errorf("key %q, want %q over the whole text as it was", got[0].Key, textKey(text))
	}
}

func TestKeyIs16LowercaseHexCharacters(t *testing.T) {
	got := problems(t, `[{"id":"7","message":"m"}]`, Rules{Text: []string{"message"}, ID: []string{"id"}})
	if len(got) != 1 || !keyPattern.MatchString(got[0].Key) {
		t.Fatal(got)
	}
}

func TestKeyFromTextIsSHA256OfTheText(t *testing.T) {
	// No ID, or an ID that finds nothing: the text before it is cut is the identity.
	for _, rules := range []Rules{
		{Text: []string{"message"}},
		{Text: []string{"message"}, ID: []string{"missing"}},
	} {
		got := problems(t, `[{"message":"disk full"}]`, rules)
		if len(got) != 1 || got[0].Key != textKey("disk full") {
			t.Errorf("%+v: got %+v", rules, got)
		}
	}
}

func TestKeyComesFromTheIDFields(t *testing.T) {
	rules := Rules{Text: []string{"message"}, ID: []string{"id"}}
	a := problems(t, `[{"id":"7","message":"m"}]`, rules)
	b := problems(t, `[{"message":"m","id":"7"}]`, rules) // the order of names in an object changes nothing
	if a[0].Key != b[0].Key {
		t.Fatal("the same problem got two keys")
	}
	if a[0].Key == textKey("m") {
		t.Fatal("the key ignored the ID field")
	}
	c := problems(t, `[{"id":"8","message":"m"}]`, rules)
	if a[0].Key == c[0].Key {
		t.Fatal("different IDs gave the same key")
	}
}

func TestKeyKeepsFieldBoundariesApart(t *testing.T) {
	rules := Rules{Text: []string{"message"}, ID: []string{"a", "b"}}
	one := problems(t, `[{"a":"ab","b":"c","message":"m"}]`, rules)
	two := problems(t, `[{"a":"a","b":"bc","message":"m"}]`, rules)
	if one[0].Key == two[0].Key {
		t.Fatal(`["ab","c"] and ["a","bc"] gave the same key`)
	}
	// The boundary between two fields is not the boundary between two values of one field.
	three := problems(t, `[{"a":["x","y"],"message":"m"}]`, rules)
	four := problems(t, `[{"a":"x","b":"y","message":"m"}]`, rules)
	if three[0].Key == four[0].Key {
		t.Fatal("values of one field and values of two fields gave the same key")
	}
	// A value may hold any character, so lengths, not a separator, keep values apart.
	one = problems(t, `[{"a":"x\u0000y","message":"m"}]`, Rules{Text: []string{"message"}, ID: []string{"a"}})
	two = problems(t, `[{"a":["x","y"],"message":"m"}]`, Rules{Text: []string{"message"}, ID: []string{"a"}})
	if one[0].Key == two[0].Key {
		t.Fatal("a value with a zero byte and two values gave the same key")
	}
}

func TestKeyUsesTheTextBeforeItIsCut(t *testing.T) {
	head := strings.Repeat("x", MaxText)
	answer := fmt.Sprintf(`[{"message":%q},{"message":%q}]`, head+"a", head+"b")
	got := problems(t, answer, Rules{Text: []string{"message"}})
	if len(got) != 2 {
		t.Fatal(got)
	}
	if got[0].Text != got[1].Text {
		t.Fatal("the displayed texts differ")
	}
	if got[0].Key == got[1].Key {
		t.Fatal("the key was taken after the cut")
	}
	if got[0].Key != textKey(head+"a") {
		t.Fatal("the key is not over the whole text")
	}
}

func TestTheSameKeyTwiceIsOneProblem(t *testing.T) {
	rules := Rules{Text: []string{"message"}, ID: []string{"id"}}
	got := problems(t, `[{"id":"a","message":"first"},{"id":"a","message":"second"},{"id":"b","message":"third"}]`, rules)
	if !slices.Equal(textsOf(got), []string{"first", "third"}) {
		t.Fatal(textsOf(got))
	}
}

// manyEntries makes an answer with n entries, each with its own id and message.
func manyEntries(n int) string {
	var b strings.Builder
	b.WriteByte('[')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"message":"problem %d"}`, i, i)
	}
	b.WriteByte(']')
	return b.String()
}

func TestMaxProblems(t *testing.T) {
	rules := Rules{Text: []string{"message"}, ID: []string{"id"}}
	report, err := Read([]byte(manyEntries(MaxProblems+1)), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != MaxProblems || report.LeftOut != 1 {
		t.Fatalf("got %d problems and %d left out", len(report.Problems), report.LeftOut)
	}
	if report.Problems[0].Text != "problem 0" || report.Problems[MaxProblems-1].Text != "problem 49" {
		t.Fatal("the problems are not in the order of the answer")
	}
	// A problem left out is still one problem when it comes again, and so is one already kept.
	more := manyEntries(MaxProblems + 1)
	more = more[:len(more)-1] + `,{"id":0,"message":"again"},{"id":` + strconv.Itoa(MaxProblems) + `,"message":"again"}]`
	report, err = Read([]byte(more), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != MaxProblems || report.LeftOut != 1 {
		t.Fatalf("duplicates changed the count: %d problems, %d left out", len(report.Problems), report.LeftOut)
	}
}

func TestMaxEntries(t *testing.T) {
	rules := Rules{Text: []string{"message"}, ID: []string{"id"}}
	// The entry after MaxEntries is not looked at, so even a broken one causes no error.
	answer := manyEntries(MaxEntries)
	answer = answer[:len(answer)-1] + `,42]`
	report, err := Read([]byte(answer), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Problems) != MaxProblems || report.LeftOut != MaxEntries-MaxProblems {
		t.Fatalf("got %d problems and %d left out", len(report.Problems), report.LeftOut)
	}
	if report.Unread != 1 {
		t.Fatalf("got %d unread, want 1", report.Unread)
	}
	// Exactly MaxEntries entries leave nothing unread.
	report, err = Read([]byte(manyEntries(MaxEntries)), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Unread != 0 {
		t.Fatalf("got %d unread, want 0", report.Unread)
	}
	// Entries beyond MaxEntries do not count into LeftOut either, and are counted as unread.
	report, err = Read([]byte(manyEntries(MaxEntries+100)), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.LeftOut != MaxEntries-MaxProblems {
		t.Fatalf("got %d left out, want %d", report.LeftOut, MaxEntries-MaxProblems)
	}
	if report.Unread != 100 {
		t.Fatalf("got %d unread, want 100", report.Unread)
	}
	// A small answer leaves nothing unread, and never a negative count.
	report, err = Read([]byte(manyEntries(3)), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Unread != 0 {
		t.Fatalf("got %d unread, want 0", report.Unread)
	}
}

// Entries says how many entries of the list were looked at, whether they counted or not,
// so that "no problems" can be told from "only matches nothing".
func TestEntriesLookedAt(t *testing.T) {
	rules := Rules{Text: []string{"message"}, Only: map[string][]string{"type": {"warning"}}}
	report, err := Read([]byte(`[{"type":"warning","message":"a"},{"type":"info","message":"b"},{"message":"c"}]`), rules, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Entries != 3 || len(report.Problems) != 1 || report.LeftOut != 0 || report.Unread != 0 {
		t.Fatalf("got %+v", report)
	}
	// A list that is empty or null looked at nothing.
	for _, answer := range []string{`[]`, `null`} {
		report, err = Read([]byte(answer), Rules{Text: []string{"message"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if report.Entries != 0 || report.Unread != 0 {
			t.Errorf("%s: got %+v", answer, report)
		}
	}
	// Only the first MaxEntries are looked at; the rest are unread, not looked at.
	report, err = Read([]byte(manyEntries(MaxEntries+100)), Rules{Text: []string{"message"}, ID: []string{"id"}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Entries != MaxEntries || report.Unread != 100 {
		t.Fatalf("got %d entries and %d unread", report.Entries, report.Unread)
	}
	// The count crosses as JSON under its own name.
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"entries":500`) {
		t.Errorf("json: %s", raw)
	}
}

func TestLinkIsKeptOnlyForAPlainHTTPAddress(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{`"https://example.com/x"`, "https://example.com/x"},
		{`"http://example.com:8080/a?b=c#d"`, "http://example.com:8080/a?b=c#d"},
		{`"HTTP://Example.COM/x"`, "HTTP://Example.COM/x"},
		{`"https://user@example.com/"`, ""},
		{`"https://user:pw@example.com/"`, ""},
		{`"ftp://example.com/"`, ""},
		{`"/relative"`, ""},
		{`"example.com"`, ""},
		{`"http://"`, ""},
		{`"http://:8080/x"`, ""},
		{`"http:foo"`, ""},
		{`"http://exa mple.com/"`, ""},
		{`42`, ""},
	} {
		answer := fmt.Sprintf(`[{"url":%s,"message":"m"}]`, tc.value)
		got := problems(t, answer, Rules{Text: []string{"message"}, Link: "url"})
		if len(got) != 1 || got[0].Link != tc.want {
			t.Errorf("%s: got %+v, want link %q", tc.value, got, tc.want)
		}
	}
	// Several values: the first is the address.
	got := problems(t, `[{"url":["https://a.com","https://b.com"],"message":"m"}]`, Rules{Text: []string{"message"}, Link: "url"})
	if len(got) != 1 || got[0].Link != "https://a.com" {
		t.Fatal(got)
	}
	// No Link field, or a field that is not there: no link, and never an error.
	got = problems(t, `[{"message":"m"}]`, Rules{Text: []string{"message"}, Link: "url"})
	if got[0].Link != "" {
		t.Fatal(got)
	}
	got = problems(t, `[{"url":"https://example.com","message":"m"}]`, Rules{Text: []string{"message"}})
	if got[0].Link != "" {
		t.Fatal(got)
	}
}

// A link redact.StoredText would change is no link, and neither is one over MaxLink
// characters. The rule is decided here, where the report is read, so that it is the same
// from the server and from a runner.
func TestALinkIsKeptOnlyAsItCanBeStored(t *testing.T) {
	prefix := "https://example.org/"
	exactly := prefix + strings.Repeat("a", MaxLink-len(prefix))
	over := exactly + "a"
	for _, tc := range []struct{ value, want string }{
		{`"https://example.org/plain"`, "https://example.org/plain"},
		{`"https://example.org/?api_key=hunter2"`, ""}, // StoredText would mask the key
		{`"https://example.org/?token=abc123def456"`, ""},
		{strconv.Quote(exactly), exactly}, // MaxLink characters is still a link
		{strconv.Quote(over), ""},         // one more is none
	} {
		answer := fmt.Sprintf(`[{"url":%s,"message":"m"}]`, tc.value)
		got := problems(t, answer, Rules{Text: []string{"message"}, Link: "url"})
		if len(got) != 1 {
			t.Fatalf("%.40s: got %+v", tc.value, got)
		}
		if got[0].Link != tc.want {
			t.Errorf("%.40s: got link %q, want %q", tc.value, got[0].Link, tc.want)
		}
	}
}

func TestValidate(t *testing.T) {
	for _, rules := range []Rules{
		{Text: []string{"message"}},
		{List: "data.issues", Text: []string{"a", "b.c"}, ID: []string{"id"}, Only: map[string][]string{"state": {"down"}}, Link: "url"},
		{List: "", Text: []string{"m"}, Link: ""},
	} {
		if err := rules.Validate(); err != nil {
			t.Errorf("%+v: %v", rules, err)
		}
	}
	for _, tc := range []struct {
		name  string
		rules Rules
		field string
	}{
		{"no text", Rules{}, "text"},
		{"empty name in list", Rules{List: "a..b", Text: []string{"m"}}, "list"},
		{"list starts with a dot", Rules{List: ".a", Text: []string{"m"}}, "list"},
		{"list ends with a dot", Rules{List: "a.", Text: []string{"m"}}, "list"},
		{"empty text path", Rules{Text: []string{""}}, "text"},
		{"empty name in text path", Rules{Text: []string{"a..b"}}, "text"},
		{"empty id path", Rules{Text: []string{"m"}, ID: []string{""}}, "id"},
		{"empty name in id path", Rules{Text: []string{"m"}, ID: []string{".a"}}, "id"},
		{"empty only path", Rules{Text: []string{"m"}, Only: map[string][]string{"": {"x"}}}, "only"},
		{"only without values", Rules{Text: []string{"m"}, Only: map[string][]string{"state": {}}}, "only"},
		{"empty name in only path", Rules{Text: []string{"m"}, Only: map[string][]string{"a.": {"x"}}}, "only"},
		{"empty except path", Rules{Text: []string{"m"}, Except: map[string][]string{"": {"x"}}}, "except"},
		{"except without values", Rules{Text: []string{"m"}, Except: map[string][]string{"state": {}}}, "except"},
		{"empty name in except path", Rules{Text: []string{"m"}, Except: map[string][]string{"a.": {"x"}}}, "except"},
		{"empty name in link", Rules{Text: []string{"m"}, Link: "a..b"}, "link"},
	} {
		err := tc.rules.Validate()
		if err == nil {
			t.Errorf("%s: no error", tc.name)
			continue
		}
		if err.Error() != strings.ToLower(err.Error()) {
			t.Errorf("%s: error not lower case: %q", tc.name, err.Error())
		}
		// The error names the field of Rules it belongs to.
		var ferr *FieldError
		if !errors.As(err, &ferr) {
			t.Errorf("%s: error does not name its field: %v", tc.name, err)
		} else if ferr.Field != tc.field {
			t.Errorf("%s: error names field %q, want %q", tc.name, ferr.Field, tc.field)
		}
		// Read refuses the same rules.
		if _, rerr := Read([]byte(`[]`), tc.rules, nil); rerr == nil || rerr.Error() != err.Error() {
			t.Errorf("%s: Read gave %v, Validate gave %v", tc.name, rerr, err)
		}
	}
}

func TestErrorsArePlainAndNeverContainTheAnswer(t *testing.T) {
	const secret = "topsecret-value"
	for _, answer := range []string{
		`{"issues":[{"message":"` + secret + `"},42]}`,
		`{"issues":"` + secret + `"}`,
		`{"issues":[{"message":"` + secret + `"}`,
		`{"` + secret + `":1} {"x":2}`,
		`{"other":"` + secret + `"}`,
		`not ` + secret,
	} {
		_, err := Read([]byte(answer), Rules{List: "issues", Text: []string{"message"}}, nil)
		if err == nil {
			t.Errorf("%s: no error", answer)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: error %q contains the answer", answer, err.Error())
		}
		if err.Error() != strings.ToLower(err.Error()) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: error %q is not one lower case sentence", answer, err.Error())
		}
	}
}

var keyPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

func FuzzRead(f *testing.F) {
	f.Add([]byte(`{"data":{"issues":[{"id":"1","state":"down","message":"disk full","url":"https://example.com"}]}}`))
	f.Add([]byte(`[{"message":"a"},{"message":"b"}]`))
	f.Add([]byte(`["boom"]`))
	f.Add([]byte(`null`))
	f.Add([]byte(`{"data":{"issues":null}}`))
	rules := Rules{List: "data.issues", Text: []string{"message", "detail"}, ID: []string{"id"}, Only: map[string][]string{"state": {"down"}}, Link: "url"}
	f.Fuzz(func(t *testing.T, answer []byte) {
		report, err := Read(answer, rules, nil)
		if err != nil {
			return
		}
		// Reading the same answer twice gives the same report: nothing may depend on map order.
		again, err := Read(answer, rules, nil)
		if err != nil || !reflect.DeepEqual(report, again) {
			t.Fatalf("reading twice gave %+v and %+v", report, again)
		}
		if len(report.Problems) > MaxProblems {
			t.Fatalf("%d problems", len(report.Problems))
		}
		seen := map[string]struct{}{}
		for _, p := range report.Problems {
			if !keyPattern.MatchString(p.Key) {
				t.Errorf("key %q", p.Key)
			}
			if _, twice := seen[p.Key]; twice {
				t.Errorf("key %q twice", p.Key)
			}
			seen[p.Key] = struct{}{}
			if utf8.RuneCountInString(p.Text) > MaxText {
				t.Errorf("text of %d characters", utf8.RuneCountInString(p.Text))
			}
		}
	})
}
