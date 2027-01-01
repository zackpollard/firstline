package file

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func whole(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/1/whole.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func read(raw string) (*File, string) {
	f, err := Read([]byte(raw), "0.13.0")
	if err != nil {
		return f, err.Error()
	}
	return f, ""
}

func TestRead(t *testing.T) {
	f, problem := read(whole(t))
	if problem != "" {
		t.Fatal(problem)
	}
	if f.ID != "acme" || len(f.Content.Fields) != 3 || len(f.Content.Requests) != 2 || f.Content.Runbooks[0].Slug != "locker-stuck" {
		t.Fatalf("%+v", f)
	}
	if got := f.Content.RequestFields(f.Content.Requests[1]); !slices.Equal(got, []string{"url", "token", "room"}) {
		t.Fatal(got)
	}
}

// Everything that a file could get wrong, or somebody could try with one.
func TestReadRefuses(t *testing.T) {
	good := whole(t)
	replace := func(old, with string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("the test's file has no %s", old)
		}
		return strings.Replace(good, old, with, 1)
	}
	argument := func(allows string) string {
		return replace(`"${url}/lockers",`, `"${url}/lockers/{id}", "args": {"id": {"description": "Which", `+allows+`}},`)
	}
	deep := strings.Repeat(`{"a":`, maxDepth+1) + "1" + strings.Repeat("}", maxDepth+1)
	for name, c := range map[string]struct{ raw, want string }{
		"empty":                {"", "The file is empty"},
		"only spaces":          {" \n", "The file is empty"},
		"yaml":                 {"format: 1\n", "isn't valid JSON"},
		"html":                 {"\n<!doctype html>", "This is a web page and not a plugin's file"},
		"a list":               {"[]", "isn't a plugin"},
		"other JSON":           {`{"name": "web"}`, "doesn't say which format"},
		"cut short":            {good[:len(good)/2], "stops in the middle. Maybe a download broke off"},
		"cut after a comma":    {good[:strings.Index(good, ",")+1], "stops in the middle"},
		"more after it":        {good + "{}", "after the end"},
		"byte order mark":      {"\ufeff" + good, "starts with a byte order mark"},
		"not UTF-8":            {good + "\xff", "UTF-8"},
		"too large":            {good + strings.Repeat(" ", MaxSize), "The file has 2.0 MB. A plugin can have up to 2 MB, and one without code up to 256 KB."},
		"too large for data":   {good + strings.Repeat(" ", MaxContent), "A plugin without code can have up to 256 KB."},
		"another format":       {replace(`"format": 1`, `"format": 2`), `"Acme lockers" has a format that this Firstline doesn't know`},
		"format as text":       {replace(`"format": 1`, `"format": "1"`), "has a format"},
		"too new":              {replace(`"needs": "0.13"`, `"needs": "0.14", "later": true`), `"Acme lockers" needs Firstline 0.14. This is 0.13.0.`},
		"needs nonsense":       {replace(`"needs": "0.13"`, `"needs": "soon"`), "needs: write the oldest version"},
		"a key twice":          {replace(`"format": 1`, `"format": 1, "format": 1`), "format: this is there twice"},
		"a key twice inside":   {replace(`"class": "read"`, `"class": "read", "class": "write"`), "content.requests[0].class: this is there twice"},
		"a typo":               {replace(`"headers"`, `"hedaers"`), "content.requests[0].hedaers: Firstline doesn't know this key"},
		"other capitals":       {replace(`"headers"`, `"Headers"`), "content.requests[0].Headers: Firstline doesn't know this key"},
		"asks for less":        {replace(`"class": "read"`, `"class": "read", "ask": "policy"`), "content.requests[0].ask"},
		"names a runner":       {replace(`"class": "read"`, `"class": "read", "runner": "nas"`), "content.requests[0].runner"},
		"mutes":                {replace(`"impact": "degraded"`, `"impact": "degraded", "muted": true`), "content.checkRules[0].muted"},
		"an enabled server":    {replace(`"slug": "acme"`, `"slug": "acme", "enabled": true`), "content.toolServers[0].enabled"},
		"a login for a server": {replace(`"slug": "acme"`, `"slug": "acme", "headers": {}`), "content.toolServers[0].headers"},
		"a finished runbook":   {replace(`"slug": "locker-stuck"`, `"slug": "locker-stuck", "draft": false`), "content.runbooks[0].draft"},
		"null":                 {replace(`"by": "Acme"`, `"by": null`), "by: leave this out"},
		"text for a list":      {replace(`"checks": ["Acme*"]`, `"checks": "Acme*"`), "content.runbooks[0].checks: this has to be a list"},
		"a number for text":    {replace(`"by": "Acme"`, `"by": 1`), "by: this has to be text, so put it in quotes"},
		"a list for text":      {replace(`"by": "Acme"`, `"by": []`), "by: this has to be text"},
		"half a second":        {replace(`"graceSeconds": 120`, `"graceSeconds": 1.5`), "graceSeconds: this has to be a whole number"},
		"too deep":             {replace(`{ "room": "${room}" }`, deep), "more than 32 levels deep"},
		"hidden in a name":     {replace(`"by": "Acme"`, `"by": "Ac\u200bme"`), `nobody can see, in "Ac\u200bme"`},
		"hidden in a runbook":  {replace(`Then open it`, `\u202eThen open it`), "content.runbooks[0].body: there's a character in line 3"},
		"hidden in a body":     {replace(`"room": "${room}"`, `"room": "${room}\u2066"`), "content.requests[1].body.room: there's a character"},
		"hidden in a key":      {replace(`{ "room":`, `{ "ro\u00adom":`), "nobody can see"},
		"an ID":                {replace(`"id": "acme"`, `"id": "Acme"`), "id: use 2 to 32 lowercase"},
		"Firstline's name":     {replace(`"id": "acme"`, `"id": "firstline-core"`), "looks like a part of Firstline"},
		"a page's name":        {replace(`"id": "acme"`, `"id": "add"`), "looks like a part of Firstline"},
		"no version":           {replace(`"version": "1.0.0"`, `"version": "latest"`), "version: use three numbers"},
		"two versions of one":  {replace(`"version": "1.0.0"`, `"version": "1.0.0-beta.01"`), "version: use three numbers"},
		"half a version":       {replace(`"version": "1.0.0"`, `"version": "1.0.0-beta..1"`), "version: use three numbers"},
		"a long version":       {replace(`"version": "1.0.0"`, `"version": "1.0.0-`+strings.Repeat("b", maxVersion)+`"`), "version: this can have up to 40"},
		"a page over http":     {replace(`https://example.com/acme`, `http://example.com/acme`), "home: use an address"},
		"a script as a page":   {replace(`https://example.com/acme`, `javascript:alert(1)`), "home: use an address"},
		"nothing to add":       {`{"format":1,"id":"acme","name":"A","version":"1.0.0","content":{}}`, "nothing in it that somebody could add"},
		"an unknown field":     {replace(`"${url}/lockers"`, `"${url}/lockers?of=${who}"`), `there's no field called "who"`},
		"a shell variable":     {replace(`Then open it`, `Run echo ${HOME}`), "written without braces here, as $NAME"},
		"no end":               {replace(`Then open it`, `Then ${url`), "a ${ has no end"},
		"a host from a text":   {replace(`"${url}/lockers"`, `"https://${room}.example.com/"`), "content.requests[0].url: start with"},
		"a host after an @":    {replace(`"${url}/lockers"`, `"${url}@evil.example.com/"`), "content.requests[0].url: start with"},
		"a server at home":     {replace(`"${url}/lockers"`, `"https://nas.local/"`), "content.requests[0].url: start with"},
		"a number at home":     {replace(`"${url}/lockers"`, `"https://10.0.0.1/"`), "content.requests[0].url: start with"},
		"the cloud's own":      {replace(`"${url}/lockers"`, `"http://169.254.169.254/latest"`), "content.requests[0].url: start with"},
		"this computer":        {replace(`"${url}/lockers"`, `"https://localhost:2376/"`), "content.requests[0].url: start with"},
		"plain http":           {replace(`"${url}/lockers"`, `"http://api.example.com/"`), "content.requests[0].url: start with"},
		"a text as a host":     {replace(`"${url}/lockers"`, `"${room}/lockers"`), "room isn't a url field"},
		"an address inside":    {replace(`"${url}/lockers"`, `"https://example.com/?to=${url}"`), "can only be at the start"},
		"a secret address":     {replace(`"${url}/lockers"`, `"${url}/{{secret.token}}"`), "a secret can't be part of an address"},
		"a secret as text":     {replace(`Bearer {{secret.token}}`, `Bearer ${token}`), "token is a secret, so write {{secret.token}}"},
		"a text as a secret":   {replace(`Bearer {{secret.token}}`, `Bearer {{secret.room}}`), "room isn't a secret"},
		"somebody's secret":    {replace(`Bearer {{secret.token}}`, `Bearer {{secret.mail_password}}`), `there's no field called "mail_password"`},
		"a readable token":     {strings.ReplaceAll(strings.ReplaceAll(good, `"type": "secret"`, `"type": "text"`), `{{secret.token}}`, `${token}`), "content.fields[1].type: a field called token has to be a secret"},
		"a secret in parts":    {replace(`Bearer {{secret.token}}`, `Bearer {{secret.mail_password${room}}}`), "content.requests[0].headers.Authorization: {{ is only for"},
		"a secret by request":  {replace(`Bearer {{secret.token}}`, `Bearer {{secret.${room}}}`), "content.requests[0].headers.Authorization: {{ is only for"},
		"braces in parts":      {replace(`"room": "${room}"`, `"room": "{${room}{secret.mail_password}}"`), "content.requests[1].body.room: {{ is only for"},
		"a book's in parts":    {replace(`Then open it`, `Then {{secret.mail_password${room}}}`), "content.runbooks[0].body: {{secret. is only for"},
		"a secret in a book":   {replace(`Then open it`, `Then {{secret.token}}`), "a secret can't be part of a runbook"},
		"a filled-in title":    {replace(`"title": "A locker is stuck"`, `"title": "${url} is stuck"`), "can't be filled in here"},
		"a rule for all":       {replace(`"matchName": "Acme*"`, `"matchName": "*"`), "A rule for every check has to be written by hand"},
		"all but a few":        {replace(`"matchName": "Acme*"`, `"matchName": "[^xyz]*"`), "A rule for every check has to be written by hand"},
		"all in a class":       {replace(`"matchName": "Acme*"`, `"matchName": "[a-zA-Z0-9]*"`), "A rule for every check has to be written by hand"},
		"all in a row":         {replace(`"matchName": "Acme*"`, `"matchName": "*a*b*c*"`), "A rule for every check has to be written by hand"},
		"all by a letter":      {replace(`"matchName": "Acme*"`, `"matchName": "*a*"`), "at least 3 letters or digits in a row"},
		"all by a label":       {replace(`"matchName": "Acme*"`, `"matchLabels": {"instance": "*"}`), "A rule for every check has to be written by hand"},
		"a rule without use":   {replace(`"impact": "degraded", "graceSeconds": 120`, `"matchLabels": {"a": "b"}`), "or it does nothing"},
		"a broken pattern":     {replace(`"matchName": "Acme*"`, `"matchName": "Acme["`), "isn't a pattern"},
		"an unused field":      {replace(`"type": "text", "required": true }`, `"type": "text", "required": true }, { "name": "spare", "label": "Spare", "type": "text" }`), "content.fields[3]: nothing uses this field"},
		"a field twice":        {replace(`"name": "room"`, `"name": "TOKEN"`), "content.fields[2].name"},
		"an optional secret":   {replace(`"type": "secret", "required": true`, `"type": "secret"`), "add required: true"},
		"a body as text":       {replace(`{ "room": "${room}" }`, `"{\"room\": \"${room}\"}"`), "write the value itself"},
		"a pattern in parts":   {argument(`"pattern": "x)|(?:.*"`), "content.requests[0].args.id.pattern: this isn't a regular expression"},
		"a pattern that grows": {argument(`"pattern": "` + strings.Repeat("x{1000}", 60) + `"`), "content.requests[0].args.id.pattern: this is too much to check"},
		"one group that grows": {argument(`"pattern": "(` + strings.Repeat("(a|bc)", 20) + `){1000}"`), "args.id.pattern: this is too much to check"},
		"a word that grows":    {argument(`"pattern": "(abcdefghij){1000}"`), "args.id.pattern: this is too much to check"},
		"a long pattern":       {argument(`"pattern": "` + strings.Repeat("x", maxText+1) + `"`), "args.id.pattern: this can have up to 500"},
		"an unused argument":   {replace(`"${url}/lockers",`, `"${url}/lockers", "args": {"url": {"description": "Which", "values": ["a"]}},`), "args.url: nothing in the request uses this argument"},
		"a long argument":      {replace(`"${url}/lockers",`, `"${url}/lockers?of={`+strings.Repeat("a", maxArgument+1)+`}", "args": {"`+strings.Repeat("a", maxArgument+1)+`": {"description": "Which", "values": ["a"]}},`), "this can have up to 64"},
		"many values":          {argument(`"values": [` + strings.Repeat(`"a",`, maxValues) + `"b"]`), "args.id.values: there can be up to 100"},
		"an empty value":       {argument(`"values": [""]`), "args.id.values[0]: this is required"},
		"a long field":         {replace(`"name": "number"`, `"name": "`+strings.Repeat("Resolve it. ", 20)+`"`), "answer.fields[0].name: this can have up to 80"},
		"a limit of nothing":   {replace(`"answer": { "text": true }`, `"answer": { "text": true, "limit": 5 }`), "content.requests[1].answer.limit: this is for the items of fields"},
		"a long address":       {replace(`"${url}/lockers"`, `"${url}/`+strings.Repeat("a", maxAddress)+`"`), "content.requests[0].url: this can have up to 2000"},
		"a long header":        {replace(`Bearer {{secret.token}}`, `{{secret.token}}`+strings.Repeat("a", maxAddress)), "headers.Authorization: this can have up to 2000"},
		"no such port":         {replace(`"${url}/lockers"`, `"https://api.example.com:70000/"`), "content.requests[0].url: start with"},
		"port zero":            {replace(`"${url}/lockers"`, `"https://api.example.com:0/"`), "content.requests[0].url: start with"},
		"no class":             {replace(`"class": "read"`, `"class": "reads"`), "content.requests[0].class: choose read, operate or write"},
		"a gap in a path":      {replace(`"label": "Room", "type": "text", "required": true`, `"label": "Room", "type": "text"`), "content.requests[1].url: room is a part of the path, so add required: true to that field"},
		"a name twice":         {replace(`"name": "open"`, `"name": "lockers"`), "content.requests[1].name: there's another one"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, got := read(c.raw); !strings.Contains(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// What's allowed today has to stay allowed, so these say where the limits are.
func TestReadTakes(t *testing.T) {
	for name, c := range map[string]struct{ old, with string }{
		"a field that's only in the query": {`"${url}/rooms/${room}/open?by=${room}"`, `"${url}/open?by=${room}"`},
		"a port":                           {`"${url}/lockers"`, `"https://api.example.com:65535/lockers"`},
		"a short word in a pattern":        {`"matchName": "Acme*"`, `"matchName": "*nas*"`},
		"a word in another alphabet":       {`"matchName": "Acme*"`, `"matchName": "Почта*"`},
		"a word in a label":                {`"matchName": "Acme*"`, `"matchName": "*", "matchLabels": {"job": "[Aa]cme"}`},
		"a word with an escape":            {`"matchName": "Acme*"`, `"matchName": "*\\[nas\\]*"`},
		"a version before the first":       {`"version": "1.0.0"`, `"version": "1.0.0-beta.1"`},
		"an argument in the body":          {`"room": "${room}"`, `"room": "${room}", "why": ["{why}"]}, "args": {"why": {"description": "Why", "values": ["a"]}`},
		"a pattern that repeats a lot":     {`"${url}/lockers",`, `"${url}/lockers/{id}", "args": {"id": {"description": "Which", "pattern": "[a-z]{1,64}\\.[a-z0-9_]{1,1000}"}},`},
	} {
		good := whole(t)
		if strings.HasPrefix(name, "a field") {
			good = strings.Replace(good, `"type": "text", "required": true`, `"type": "text"`, 1)
		}
		if !strings.Contains(good, c.old) {
			t.Fatal("not in the file:", c.old)
		}
		if _, problem := read(strings.Replace(good, c.old, c.with, 1)); problem != "" {
			t.Errorf("%s: %s", name, problem)
		}
	}
}

func TestAProblemCantHideOrGrow(t *testing.T) {
	_, got := read(`{"format": 1, "` + strings.Repeat("x", 5000) + "\\u202e\\n\": 1}")
	if len(got) > 600 || strings.ContainsRune(got, '\u202e') || strings.Contains(got, "\n\"") {
		t.Fatalf("%d %q", len(got), got)
	}
	_, got = read(`{"format": 1` + strings.Repeat(" ", 10) + func() string {
		var b strings.Builder
		for i := range 500 {
			b.WriteString(`,"k` + strings.Repeat("a", i%50) + string(rune('a'+i%26)) + string(rune('a'+i/26)) + `": 1`)
		}
		return b.String()
	}() + "}")
	if n := strings.Count(got, "\n"); n >= enough {
		t.Fatal(n, "lines")
	}
}

func TestOlder(t *testing.T) {
	for _, c := range []struct {
		have, needs string
		want        bool
	}{
		{"0.13.0", "0.14", true}, {"v0.13.0", "0.13", false}, {"0.13.0", "0.13.1", true}, {"1.0.0", "0.14", false},
		{"0.9.0", "0.13", true}, {"dev", "9.0", false}, {"0.13.0-rc.1", "0.13", false},
	} {
		if got := Older(c.have, c.needs); got != c.want {
			t.Errorf("%s with %s: %v", c.have, c.needs, got)
		}
	}
}

func TestBefore(t *testing.T) {
	inOrder := []string{"0.9.0", "0.10.0-alpha", "0.10.0-alpha.1", "0.10.0-alpha.2", "0.10.0-alpha.10", "0.10.0-alpha.99999999999999999999", "0.10.0-alpha.beta", "0.10.0-beta", "0.10.0", "0.10.1", "1.0.0", "1.2.0", "1.10.0"}
	for i, a := range inOrder {
		for j, b := range inOrder {
			if got := Before(a, b); got != (i < j) {
				t.Errorf("%s before %s: %v", a, b, got)
			}
		}
	}
}

func TestFilling(t *testing.T) {
	f, _ := read(whole(t))
	fill := Filling{Values: map[string]string{"url": "https://acme.example.com/base", "room": `a/b?"&}`}, Secrets: map[string]string{"token": "acme_token"}}
	r, err := fill.Request(f.Content.Requests[1])
	if err != nil {
		t.Fatal(err)
	}
	if r.URL != "https://acme.example.com/base/rooms/a%2Fb%3F%22&%7D/open?by=a%2Fb%3F%22%26%7D" {
		t.Error(r.URL)
	}
	if r.Headers["Authorization"] != "Bearer {{secret.acme_token}}" {
		t.Error(r.Headers)
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil || !reflect.DeepEqual(body, map[string]any{"room": `a/b?"&}`}) {
		t.Error(string(r.Body), err)
	}
	if book := fill.Runbook(f.Content.Runbooks[0]); !strings.Contains(book.Body, "Look at https://acme.example.com/base/lockers first") {
		t.Error(book.Body)
	}
	// A value is never read for fields again.
	fill.Values["room"], fill.Values["url"] = "x", "https://h.example.com/${room}"
	if r, _ := fill.Request(f.Content.Requests[0]); r.URL != "https://h.example.com/${room}/lockers" {
		t.Error(r.URL)
	}
	for _, dots := range []string{"", ".", ".."} {
		fill.Values["room"] = dots
		if _, err := fill.Request(f.Content.Requests[1]); err == nil {
			t.Errorf("%q is a part of an address", dots)
		}
	}
}

func TestFieldValue(t *testing.T) {
	address, text := Field{Name: "url", Type: FieldURL, Required: true}, Field{Name: "room", Type: FieldText}
	for in, want := range map[string]string{
		" https://acme.example.com/ ": "https://acme.example.com", "http://10.0.0.5:8080/base//": "http://10.0.0.5:8080/base",
	} {
		if got, err := address.Value(in); err != nil || got != want {
			t.Error(in, got, err)
		}
	}
	for _, in := range []string{"", "acme.example.com", "ftp://x", "file:///etc/passwd", "https://u:p@x", "https://x?a=b", "https://x#y", "https://{x}", "https://", "https://x/${room}"} {
		if got, err := address.Value(in); err == nil {
			t.Errorf("%q became %q", in, got)
		}
	}
	if got, err := text.Value(""); err != nil || got != "" {
		t.Error(got, err)
	}
	for _, in := range []string{"a{b", "a}b", "a\u202eb", "a\nb", strings.Repeat("x", maxText+1)} {
		if got, err := text.Value(in); err == nil {
			t.Errorf("%q became %q", in, got)
		}
	}
}

func TestMonitor(t *testing.T) {
	raw, err := os.ReadFile("testdata/1/scrutiny-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(raw, "0.23.9"); err == nil || !strings.Contains(err.Error(), "needs Firstline 0.24") {
		t.Fatal(err)
	}
	for _, tc := range []struct{ old, next, why string }{
		{`"needs": "0.24",`, "", "needs Firstline 0.24"},
		{`"0.24"`, `"0.23.5"`, "needs Firstline 0.24"},
		{`"kind": "app",`, "", "kind: use app"},
		{`"kind": "app"`, `"kind":"http"`, "kind: use app"},
		{`"request": "scrutiny-drives"`, `"request":"other"`, "name a request in this file"},
		{`"class": "read"`, `"class":"write"`, "without arguments"},
		{`"class": "read"`, `"args":{"room":{"description":"Room","values":["a"]}},"class":"read"`, "without arguments"},
		{`"device.model_name"`, `"${url}"`, "a field can't be filled in here"},
		{`"kind": "app"`, `"enabled":true,"kind":"app"`, "doesn't know this key"},
	} {
		s := strings.Replace(string(raw), tc.old, tc.next, 1)
		if _, err := Read([]byte(s), "0.24.0"); err == nil || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: %v", tc.old, err)
		}
	}
}

// An older Firstline takes @name for a field and @any for a value that nothing has, and doesn't know except, so the file
// has to say that it's too old.
func TestMonitorWithNewerRules(t *testing.T) {
	raw, err := os.ReadFile("testdata/1/scrutiny-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Read(raw, "0.24.0")
	if err != nil {
		t.Fatal(err)
	}
	usual := f.Content.Monitors[0].Read
	for name, change := range map[string]func(*domain.AppRead){
		"only":   func(r *domain.AppRead) { r.Only = map[string][]string{"@name": {"a"}} },
		"any":    func(r *domain.AppRead) { r.Only = map[string][]string{"device.device_status": {"@any"}} },
		"except": func(r *domain.AppRead) { r.Except = map[string][]string{"device.archived": {"true"}} },
		"id":     func(r *domain.AppRead) { r.ID = []string{"device.serial_number", "@name"} },
		"text":   func(r *domain.AppRead) { r.Text = []string{"@name"} },
		"link":   func(r *domain.AppRead) { r.Link = "@name" },
	} {
		read := usual
		change(&read)
		f.Content.Monitors[0].Read = read
		for _, tc := range []struct{ needs, running, why string }{
			{"0.24", "0.30.0", "needs Firstline 0.27"},
			{"0.27", "0.26.9", "0.27"},
			{"0.27", "0.27.0", ""},
		} {
			f.Needs = tc.needs
			raw, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Read(raw, tc.running); (err == nil) != (tc.why == "") || err != nil && !strings.Contains(err.Error(), tc.why) {
				t.Errorf("%s, needs %s, running %s: %v", name, tc.needs, tc.running, err)
			}
		}
	}
}
