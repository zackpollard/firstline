package file

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
)

// lockers is a file with code, after some replacements.
func lockers(t *testing.T, replace ...string) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/1/code/lockers-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for i := 0; i < len(replace); i += 2 {
		if !strings.Contains(text, replace[i]) {
			t.Fatalf("the test's file has no %s", replace[i])
		}
		text = strings.Replace(text, replace[i], replace[i+1], 1)
	}
	return text
}

// edited is the file after somebody changed its JSON.
func edited(t *testing.T, change func(file, provider object)) string {
	t.Helper()
	var all object
	if err := json.Unmarshal([]byte(lockers(t)), &all); err != nil {
		t.Fatal(err)
	}
	change(all, all["provides"].([]any)[0].(object))
	raw, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type object = map[string]any

func readCode(raw string) (*File, string) {
	f, err := Read([]byte(raw), "0.23.0")
	if err != nil {
		return nil, err.Error()
	}
	return f, ""
}

func TestReadCode(t *testing.T) {
	f, problem := readCode(lockers(t))
	if problem != "" {
		t.Fatal(problem)
	}
	i := f.Info(f.Provides[0])
	if err := integration.Check(i); err != nil || i.Kind != "acme.lockers" || i.Docs != "https://example.com/acme" || *i.Plugin != (integration.PluginRef{ID: "acme", Name: "Acme lockers", By: "Acme", Version: "1.0.0"}) {
		t.Fatalf("%v %+v", err, i)
	}
	if !i.Fields[1].Secret || i.Fields[0].Secret || i.Display.Key.Name != "key" || i.Display.Key.Label != "Number" {
		t.Fatalf("%+v", i)
	}
	// What's written from it is the same plugin, without the content that it doesn't have.
	raw, err := json.Marshal(f)
	if err != nil || strings.Contains(string(raw), `"content"`) {
		t.Fatal(err, string(raw))
	}
	if _, problem := readCode(string(raw)); problem != "" {
		t.Fatal(problem)
	}
	// An older one says that it needs a newer Firstline, whatever else it doesn't know about the file.
	if _, got := read(lockers(t, `"format": 1`, `"format": 1, "later": true`)); got != `"Acme lockers" needs Firstline 0.23. This is 0.13.0.` {
		t.Fatal(got)
	}
}

const (
	network = `"setting": "address",`
	fields  = `"fields": [`
)

func TestReadRefusesCode(t *testing.T) {
	with := func(field string) string { return lockers(t, fields, fields+field+",") }
	host := func(host string) string { return lockers(t, network, `"host": "`+host+`",`) }
	header := func(more string) string { return lockers(t, `"headers": {`, `"headers": {`+more+`,`) }
	region := `{"name": "region", "label": "Region", "type": "text", "required": true}`
	for name, c := range map[string]struct{ raw, want string }{
		"a module":                  {lockers(t, `"format": 1`, `"format": 1, "module": "H4sI"`), `"Acme lockers" brings a WebAssembly module, and this Firstline can't run those. It needs a newer one.`},
		"a module's source":         {lockers(t, `"format": 1`, `"format": 1, "source": "https://example.com"`), "source: this says what a WebAssembly module was made from"},
		"another family":            {lockers(t, `"secretStore"`, `"channel", "longest": {}`), `"Acme lockers" adds something that this Firstline doesn't know: "channel". It may need a newer one.`},
		"no family":                 {lockers(t, `"family": "secretStore",`, ``), "provides[0].family: choose secretStore"},
		"nothing to add":            {edited(t, func(f, _ object) { f["provides"] = []any{} }), "provides: say what the code adds"},
		"only code":                 {`{"format": 1, "id": "acme", "name": "A", "version": "1.0.0", "code": "x"}`, "provides: say what the code adds"},
		"no code":                   {edited(t, func(f, _ object) { delete(f, "code") }), "code: this has to be there"},
		"empty code":                {edited(t, func(f, _ object) { f["code"] = "" }), "code: this has to be there"},
		"a lot of code":             {lockers(t, `"code": "`, `"code": "`+strings.Repeat("x", MaxCode)), "code: this has 1.0 MB. Code can have up to 1 MB"},
		"hidden in the code":        {lockers(t, `(settings, \"/me\")`, `(settings, \"/me\u202e\")`), `code: there's a character in line 6 that nobody can see, in "{ ask(settings, "/me\u202e")`},
		"nobody who made it":        {lockers(t, `"by": "Acme",`, ``), "by: this is required"},
		"no page":                   {lockers(t, `"home": "https://example.com/acme",`, ``), "home: this is required"},
		"a kind with a dot":         {lockers(t, `"kind": "lockers"`, `"kind": "acme.lockers"`), "provides[0].kind: use up to 32"},
		"no name":                   {edited(t, func(_, v object) { delete(v, "name") }), "provides[0].name: this is required"},
		"no description":            {lockers(t, `"Secrets in lockers with a number."`, `" "`), "provides[0].description: this is required"},
		"no network":                {edited(t, func(_, v object) { delete(v, "network") }), "provides[0].fields[1]: nothing uses this secret"},
		"nowhere to go":             {edited(t, func(_, v object) { delete(v, "network"); v["fields"].([]any)[1].(object)["read"] = true }), "provides[0].network: say where the secrets are"},
		"a setting and a host":      {lockers(t, network, network+`"host": "api.example.com",`), "provides[0].network[0]: give it either setting"},
		"neither of them":           {lockers(t, network, ``), "provides[0].network[0]: give it either setting"},
		"an unknown address":        {lockers(t, network, `"setting": "server",`), `network[0].setting: there's no field called "server"`},
		"a secret as an address":    {lockers(t, network, `"setting": "token",`), "network[0].setting: token isn't a url field"},
		"a server at home":          {host("nas.local"), "network[0].host: write the name of a public server"},
		"an address in numbers":     {host("10.0.0.1"), "network[0].host: write the name of a public server"},
		"one name":                  {host("localhost"), "network[0].host: write the name of a public server"},
		"every server":              {host("*"), "network[0].host: write the name of a public server"},
		"a whole ending":            {host("*.com"), "network[0].host: write the name of a public server"},
		"a star inside":             {host("api.*.example.com"), "network[0].host: write the name of a public server"},
		"a whole address":           {host("https://api.example.com"), "network[0].host: write the name of a public server"},
		"a path":                    {host("api.example.com/v1"), "network[0].host: write the name of a public server"},
		"a login in a host":         {host("me@api.example.com"), "network[0].host: write the name of a public server"},
		"capitals in a host":        {host("API.example.com"), "network[0].host: write the name of a public server"},
		"other letters in a host":   {host("schließfach.example.com"), "network[0].host: write the name of a public server"},
		"no port":                   {host("api.example.com:"), "network[0].host: write the name of a public server"},
		"a large port":              {host("api.example.com:70000"), "network[0].host: write the name of a public server"},
		"an unknown region":         {host("{region}.example.com"), `network[0].host: there's no field called "region"`},
		"a secret in a host":        {host("{token}.example.com"), "network[0].host: token has to be a text or select field"},
		"an address in a host":      {host("{address}.example.com"), "network[0].host: address has to be a text or select field"},
		"whose server is it":        {lockers(t, network, `"host": "{region}.com",`, fields, fields+region+","), "network[0].host: end it with a name that's always the same"},
		"whose server is it, below": {lockers(t, network, `"host": "api.{region}.com",`, fields, fields+region+","), "network[0].host: end it with a name that's always the same"},
		"two in one part":           {lockers(t, network, `"host": "{region}{region}.example.com",`, fields, fields+region+","), "network[0].host: write the name of a public server"},
		"a region left out":         {lockers(t, network, `"host": "{region}.example.com",`, fields, fields+strings.Replace(region, `, "required": true`, "", 1)+","), "network[0].host: add required: true or a default to region"},
		"the same place twice":      {lockers(t, `"network": [`, `"network": [{"setting": "address"},`), `network[1]: the one for "address" comes first, so this one never counts`},
		"below an earlier one":      {lockers(t, `"network": [`, `"network": [{"host": "*.example.com"}, {"host": "api.example.com"},`), `network[1]: the one for "*.example.com" comes first`},
		"an unknown name":           {lockers(t, `Bearer {token}`, `Bearer {tokn}`), `headers.Authorization: there's no field called "tokn"`},
		"half a brace":              {lockers(t, `Bearer {token}`, `Bearer {token} {`), "headers.Authorization: braces are only for the name of a field"},
		"content's braces":          {lockers(t, `Bearer {token}`, `{{secret.token}}`), "headers.Authorization: braces are only for the name of a field"},
		"another host by a header":  {header(`"host": "evil.example.com"`), "headers.host: Firstline sets this header itself"},
		"packed answers":            {header(`"accept-encoding": "br"`), "headers.accept-encoding: Firstline sets this header itself"},
		"a header that isn't one":   {header(`"X Y": "a"`), `headers."X Y": a header can't have this name`},
		"a header twice":            {header(`"authorization": "a"`), "this header is there twice"},
		"two logins":                {lockers(t, network, network+`"basic": "a:{token}",`), "headers.Authorization: basic makes this header already"},
		"half a login":              {lockers(t, network, network+`"basic": "{token}",`), "network[0].basic: write it as"},
		"an unused secret":          {lockers(t, `Bearer {token}`, `Bearer me`), "provides[0].fields[1]: nothing uses this secret"},
		"a field twice":             {with(`{"name": "Token", "label": "Token", "type": "text"}`), "fields[0].name: use up to 30 letters"},
		"a field in capitals":       {with(`{"name": "tokeN", "label": "Token", "type": "number"}`), "fields[2].name: there's another field with this name"},
		"a readable password":       {with(`{"name": "password", "label": "Password", "type": "text"}`), "fields[0].type: a field called password has to be a secret"},
		"a type":                    {with(`{"name": "a", "label": "A", "type": "strings"}`), "fields[0].type: choose one of text, secret"},
		"to read what's given":      {with(`{"name": "a", "label": "A", "type": "text", "read": true}`), "fields[0].read: this is for a secret"},
		"a choice of nothing":       {with(`{"name": "a", "label": "A", "type": "select"}`), "fields[0].options: a field of the type select needs these"},
		"a choice twice":            {with(`{"name": "a", "label": "A", "type": "select", "options": ["x", "x"]}`), "fields[0].options[1]: this is there twice"},
		"a choice with a pattern":   {with(`{"name": "a", "label": "A", "type": "select", "options": ["x"], "pattern": "x"}`), "fields[0].pattern: a field of the type select can't have one"},
		"a pattern in parts":        {with(`{"name": "a", "label": "A", "type": "text", "pattern": "x)|(?:.*"}`), "fields[0].pattern: this isn't a regular expression"},
		"a default secret":          {with(`{"name": "a", "label": "A", "type": "secret", "read": true, "default": "x"}`), "fields[0].default: a secret can't have one"},
		"a default address":         {with(`{"name": "a", "label": "A", "type": "url", "default": "https://example.com"}`), "fields[0].default: a url can't have one, because only the person who enters a login says where it goes"},
		"a default that's wrong":    {with(`{"name": "a", "label": "A", "type": "number", "default": "x"}`), "provides[0]: invalid default: a"},
		"no key":                    {edited(t, func(_, v object) { delete(v, "key") }), "provides[0].key: say what a key looks like"},
		"no pattern":                {lockers(t, `"pattern": "[1-9][0-9]*"`, `"pattern": ""`), "provides[0].key.pattern: this is required"},
		"a key in parts":            {lockers(t, `"pattern": "[1-9][0-9]*"`, `"pattern": "x)|(?:.*"`), "provides[0].key.pattern: this isn't a regular expression"},
		"a key that grows":          {lockers(t, `"pattern": "[1-9][0-9]*"`, `"pattern": "(abcdefghij){1000}"`), "provides[0].key.pattern: this is too much to check"},
		"a key that isn't one":      {lockers(t, `"exampleKey": "12"`, `"exampleKey": "twelve"`), "provides[0].exampleKey: write a key that fits the pattern"},
		"a key after all":           {lockers(t, `"queue"`, `"13"`), "provides[0].notKeys[2]: the pattern takes this one"},
		"half an example":           {lockers(t, `"address": "https://lockers.example.invalid",`, ``), "provides[0].example.address: is required"},
		"an example too many":       {lockers(t, `"example": {`, `"example": {"room": "1",`), "provides[0].example.room: there's no field with this name"},
		"an example with a query":   {lockers(t, `https://lockers.example.invalid`, `https://lockers.example.invalid/?a=b`), "provides[0].example: address: leave out the question mark"},
		"an example without a mark": {lockers(t, `"private-value"`, `"hunter2"`), "provides[0].example.token: write private-value here"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := readCode(c.raw); !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
	// The same kind or name twice, and also one that people would take for it.
	two := func(kind, name string) string {
		_, problem := readCode(edited(t, func(f, v object) {
			second := maps.Clone(v)
			second["kind"], second["name"] = kind, name
			f["provides"] = append(f["provides"].([]any), second)
		}))
		return problem
	}
	for _, c := range [][3]string{
		{"lockers", "Other", "provides[1].kind: there's another one of this kind"}, {"other", "acme  LOCKERS", "provides[1].name: there's another one with this name"}, {"other", "Other", ""},
	} {
		if got := two(c[0], c[1]); got != c[2] {
			t.Errorf("%s: %q", c, got)
		}
	}
}

// What's allowed today has to stay allowed.
func TestReadTakesCode(t *testing.T) {
	region := `{"name": "region", "label": "Region", "type": "select", "options": ["eu", "us"], "default": "eu"}`
	for name, raw := range map[string]string{
		"a host":               lockers(t, network, `"host": "api.example.com:8443",`),
		"every name below one": lockers(t, network, `"host": "*.example.com",`),
		"a region":             lockers(t, network, `"host": "store-{region}.example.com",`, fields, fields+region+","),
		"one, and then all":    lockers(t, `"network": [`, `"network": [{"host": "api.example.com"}, {"host": "*.example.com"},`),
		"a user and a password": edited(t, func(_, v object) {
			v["network"] = []any{object{"setting": "address", "basic": "me:{token}"}}
		}),
		"a secret that the code gets": lockers(t, `Bearer {token}`, `Bearer me`, `"type": "secret",`, `"type": "secret", "read": true,`),
		"content beside it":           lockers(t, `"code"`, `"content": {"checkRules": [{"name": "a", "matchName": "Acme*", "impact": "none"}]}, "code"`),
		"a lot of code":               lockers(t, `"code": "`, `"code": "`+strings.Repeat("// x\\n", MaxContent/4)),
	} {
		if _, problem := readCode(raw); problem != "" {
			t.Errorf("%s: %s", name, problem)
		}
	}
}

// A pattern has to fit the whole value, or "../12" would be a number.
func TestPatternsFitTheWholeValue(t *testing.T) {
	f, _ := readCode(lockers(t, fields, fields+`{"name": "room", "label": "Room", "type": "text", "pattern": "a|b"},`))
	i := f.Info(f.Provides[0])
	i.Fields = append(i.Fields[:1], *i.Display.Key)
	for value, good := range map[string]bool{"a": true, "b": true, "ab": false, "xb": false, "ax": false} {
		if _, why := i.Check(map[string]string{"room": value, "key": "12"}); (why == "") != good {
			t.Errorf("%s: %q", value, why)
		}
	}
	for _, key := range []string{"../12", "12/", "012", " 12", "12 ", "12?a"} {
		if _, why := i.Check(map[string]string{"key": key}); why == "" {
			t.Errorf("it takes %q", key)
		}
	}
}

func TestSettle(t *testing.T) {
	f, problem := readCode(lockers(t, `"network": [`, `"network": [{"host": "{region}.example.com"}, {"host": "*.example.org"},`, `"example": {`, `"example": {"region": "eu",`, fields, fields+`{"name": "region", "label": "Region", "type": "text", "required": true}, {"name": "room", "label": "Room", "type": "text"},`))
	if problem != "" {
		t.Fatal(problem)
	}
	v := f.Provides[0]
	for in, want := range map[string]string{
		"https://lockers.example.invalid":           "https://lockers.example.invalid",
		"https://lockers.example.invalid/base//":    "https://lockers.example.invalid/base",
		"http://10.0.0.5:8080/":                     "http://10.0.0.5:8080",
		"http://[fd00::1]:8080/a":                   "http://[fd00::1]:8080/a",
		"https://Schließfächer.example.invalid/ä b": "https://xn--schliefcher-06a0e.example.invalid/%C3%A4%20b",
		"https://ä.example.invalid:8443":            "https://xn--4ca.example.invalid:8443",
	} {
		got, err := v.Settle(map[string]string{"address": in, "region": "eu-1", "room": "any thing"})
		if err != nil || got["address"] != want || got["room"] != "any thing" {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	for in, field := range map[string]string{
		"https://x.example.invalid/?a=b": "address", "https://x.example.invalid?": "address", "https://x.example.invalid/#": "address",
		"https://x.example.invalid/a/../b": "address", "https://x.example.invalid/%2e%2e/b": "address", "https://x.example.invalid/..;a/b": "address", "https://\u0301x.example.invalid": "address",
		"evil.example.net/": "region", "a.b": "region", "-a": "region", "a b": "region",
	} {
		settings := map[string]string{"address": "https://x.example.invalid", "region": "eu"}
		settings[field] = in
		_, err := v.Settle(settings)
		if invalid, ok := errors.AsType[*domain.InvalidError](err); !ok || invalid.Field != field || strings.Contains(err.Error(), in) {
			t.Errorf("%s: %v", in, err)
		}
	}
	// A login may go to any name below example.org, and the code can make that from any of these.
	if got := v.Leads(); !slices.Equal(got, []string{"address", "region", "room"}) {
		t.Error(got)
	}
	v.Network = v.Network[:1]
	if got := v.Leads(); !slices.Equal(got, []string{"region"}) {
		t.Error(got)
	}
}
