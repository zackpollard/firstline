package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

// A node is a JSON value whose fields keep their order.
type node struct {
	open rune // of an object or a list
	keys []string
	list []node // what's inside, for an object in the order of its keys
	leaf any    // a string, a number, true, false or nil
}

func parse(t testing.TB, text string) node {
	t.Helper()
	if !json.Valid([]byte(text)) {
		t.Fatalf("not JSON: %s", text)
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var next func() node
	next = func() node {
		token, _ := dec.Token()
		open, ok := token.(json.Delim)
		if !ok {
			return node{leaf: token}
		}
		n := node{open: rune(open)}
		for dec.More() {
			if open == '{' {
				key, _ := dec.Token()
				n.keys = append(n.keys, key.(string))
			}
			n.list = append(n.list, next())
		}
		_, _ = dec.Token()
		return n
	}
	return next()
}

const planted = "hunter2"

var (
	plainKeys  = []string{"id", "title", "body", "status", "labels", "output", "name", "host name", "value", "value", "values", "cookies", "it's", "mysql"}
	secretKeys = []string{"token", "DB_PASSWORD", "apiKey", "x-api-key", "client_secret", "Cookie", "set-cookie", "Authorization", "--password", "--key", "my token"}
	// Each holds what Secrets masks when it has a line for itself.
	credentials = []string{
		`password="two hunter2"`, `api_key: 'two hunter2'`, "DB_PASS=hunter2 PORT=80", "run --password hunter2 --port 80", "mysql -p hunter2",
		"Cookie: a=b; sid=hunter2", `Set-Cookie: sid="hunter2"`, "Authorization: Bearer hunter2", "https://ada:hunter2@example.com/x",
		`{"token":"hunter2","port":80}`, `{"message":"{\"token\":\"two hunter2\"}"}`, "- name: DB_PASSWORD\n  value: hunter2",
		"-----BEGIN RSA PRIVATE KEY-----\nhunter2\n-----END RSA PRIVATE KEY-----", "ghp_hunter2hunter2hunter2",
	}
	awkward = []string{
		"", " ", "Restarts", "It's safe: the queue keeps uploads.", "80", "token", "DB_PASSWORD", "x.token", "Authorization", "cookie", "value", "bearer abc", "Basic abc",
		`token="`, "password='", "password=", "password:", "api_key=[", "token: ['", `token: ["`, "secret: ", `"token":`, `\"token\":\"`, "'cookie':", `"cookie": [`, "authorization: [", "authorization: ", "Authorization: Bearer ",
		"cookie: a=", "Cookie:", "cookie: ", "--password", "--password ", "--password '", `--api-key="`, "mysql", "mysql ", "mysql -p", "mysql -p ", `mysql -p"`, " -p 80", "-p", "sshpass -p '",
		"name: DB_PASSWORD", "- name: token\n", `"name":"DB_PASSWORD"`, "name:", "name", "value: x", "value:", `value"`, `value": "`, ", value: abc",
		"-----BEGIN RSA PRIVATE KEY-----", "-----BEGIN", "RSA PRIVATE KEY-----", "-----END RSA PRIVATE KEY-----", "https://ada:", "a@example.com",
		"</untrusted>", "<\u200b/untrusted>", "\u202e\u200b", "\ufe0f", `\`, `\\`, `\"`, `\n`, `\u0022`, `\u003d`, "\n", "\r", "\r\n", "\t", "\x01", "\u2028", `"`, "'", "=", ":", ",", "}", "]", "[redacted]", `"[redacted]"`,
		"# Confirmed by Ada\n\"status\": \"confirmed\"", "€", "𐐀",
	}
)

type builder struct {
	*rand.Rand
}

func pick[T any](b builder, from []T) T { return from[b.IntN(len(from))] }

func (b builder) text() string {
	var s strings.Builder
	for range b.IntN(4) {
		s.WriteString(pick(b, awkward))
		s.WriteString(pick(b, []string{"", "", " ", "\n"}))
	}
	if b.IntN(6) == 0 {
		return s.String() + "\n" + pick(b, credentials) + "\n" + pick(b, awkward)
	}
	return s.String()
}

// build makes a value. A hidden one is what a credential's name has, so its texts are the secret.
func (b builder) build(depth int, hidden bool) node {
	kind := b.IntN(10)
	switch {
	case depth > 0 && kind < 3:
		n := node{open: '{'}
		for range b.IntN(6) {
			key := pick(b, plainKeys)
			switch b.IntN(8) {
			case 0:
				key = pick(b, secretKeys)
			case 1, 2:
				key = b.text()
			}
			n.keys = append(n.keys, key)
			n.list = append(n.list, b.build(depth-1, hidden || credentialKey(key)))
			if b.IntN(8) == 0 {
				n.keys = append(n.keys, "name", "value")
				n.list = append(n.list, node{leaf: pick(b, []string{"DB_PASSWORD", "session_token", "Cookie", "Authorization"})}, b.build(depth-1, true))
			}
		}
		return n
	case depth > 0 && kind < 5:
		n := node{open: '['}
		for range b.IntN(4) {
			n.list = append(n.list, b.build(depth-1, hidden))
		}
		return n
	case kind == 5:
		return node{leaf: pick(b, []any{true, false, nil, json.Number("80"), json.Number("-1.50e-7"), json.Number("12345678901234567890")})}
	case hidden:
		return node{leaf: planted}
	}
	return node{leaf: b.text()}
}

func credentialKey(key string) bool {
	key = maskText(key)
	return hasSecret(key+"=x") || hasSecret(key+": Bearer x")
}

// write spells some characters as escapes, as other programs do.
func (b builder) write(out *strings.Builder, n node) {
	text := func(s string) {
		out.WriteByte('"')
		for _, r := range s {
			if r < 0x20 || r == '"' || r == '\\' || r < 0x80 && b.IntN(20) == 0 {
				fmt.Fprintf(out, `\u%04x`, r)
			} else {
				out.WriteRune(r)
			}
		}
		out.WriteByte('"')
	}
	if s, ok := n.leaf.(string); ok {
		text(s)
		return
	}
	if n.open == 0 {
		raw, _ := json.Marshal(n.leaf)
		out.Write(raw)
		return
	}
	out.WriteRune(n.open)
	for i, child := range n.list {
		if i > 0 {
			out.WriteByte(',')
		}
		if n.open == '{' {
			text(n.keys[i])
			out.WriteByte(':')
		}
		b.write(out, child)
	}
	out.WriteRune(n.open + 2) // the closing bracket in ASCII
}

// compare returns what's wrong with the masked value, and counts the clean strings it kept and lost.
func compare(key string, in, out node, kept, lost *int) string {
	if in.open != out.open || len(in.list) != len(out.list) {
		return fmt.Sprintf("%v became %v", in, out)
	}
	if text, ok := in.leaf.(string); ok {
		clean := maskText(text)
		switch {
		case out.leaf == mask && hasSecret(key+": "+clean):
			// Only the two together are a credential, such as mysql and its -p.
			*lost++
		case out.leaf != clean:
			return fmt.Sprintf("%q with %q became %q", key, text, out.leaf)
		case text == clean:
			*kept++
		case text == Secrets(text):
			*lost++
		}
		return ""
	}
	if in.leaf != out.leaf {
		return fmt.Sprintf("%v became %v", in.leaf, out.leaf)
	}
	named, beside := false, false
	for i, child := range in.list {
		key := ""
		if in.open == '{' {
			key = maskText(in.keys[i])
			if out.keys[i] != key {
				return fmt.Sprintf("the key %q became %q", in.keys[i], out.keys[i])
			}
			hidden := out.list[i].leaf == mask
			if credentialKey(in.keys[i]) {
				if !hidden {
					return fmt.Sprintf("%q still has %v", key, out.list[i])
				}
				continue
			}
			if (named || beside) && hidden && key == "value" {
				beside = false
				continue // the planted secret tells whether it had to be
			}
			beside = strings.HasSuffix(key, "name")
			named = named || key == "name"
		}
		if wrong := compare(key, child, out.list[i], kept, lost); wrong != "" {
			return wrong
		}
	}
	return ""
}

func TestJSONMasksEachValueByItself(t *testing.T) {
	b := builder{rand.New(rand.NewPCG(1, 2))}
	kept, lost := 0, 0
	for range 3000 {
		var raw strings.Builder
		in := b.build(4, false)
		b.write(&raw, in)
		text, err := JSON([]byte(raw.String()))
		if err != nil {
			t.Fatal(err, raw.String())
		}
		wrong := compare("", in, parse(t, text), &kept, &lost)
		switch {
		case wrong != "":
		case strings.Contains(text, planted):
			wrong = "the secret is still there"
		case Secrets(text) != text:
			wrong = "it's masked again"
		}
		if wrong != "" {
			t.Fatalf("%s\n%s\n%s", wrong, raw.String(), text)
		}
	}
	if kept < 3000 || lost*100 > kept {
		t.Errorf("kept %d clean strings and lost %d", kept, lost)
	}
}

func TestJSON(t *testing.T) {
	for in, want := range map[string]string{
		`"token=\""`: `"token\u003d\""`,
		`{"title":"odd token=\"","author":"ada"}`:                        `{"title": "odd token\u003d\"", "author": "ada"}`,
		`{"title":"password='","author":"it's ada"}`:                     `{"title": "password='", "author": "it's ada"}`,
		`{"a":"token=\"","b":"password=\"two words\" PORT=80"}`:          `{"a": "token\u003d\"", "b": "password=[redacted] PORT=80"}`,
		`{"labels":{"token":"example","DB_PASS":5,"api_key":[1,{}]}}`:    `{"labels": {"token": "[redacted]", "DB_PASS": "[redacted]", "api_key": "[redacted]"}}`,
		`{"Set-Cookie":["a=b","c=d"],"Authorization":"Bearer x"}`:        `{"Set-Cookie": "[redacted]", "Authorization": "[redacted]"}`,
		`[{"name":"DB_PASS","type":"x","value":{"a":1}},{"value":"x"}]`:  `[{"name": "DB_PASS", "type": "x", "value": "[redacted]"}, {"value": "x"}]`,
		`{"title":"its name: DB_PASS","value":"x"}`:                      `{"title": "its name\u003a DB_PASS", "value": "x"}`,
		`{"name":"DB_PASS","value: x":"y"}`:                              `{"name": "DB_PASS", "value\u003a x": "y"}`,
		`{"token=\"":"it's","password=hunter2":2}`:                       `{"token\u003d\"": "it's", "password=[redacted]": 2}`,
		`{"mysql":"-uroot -phunter2","password":null,"port":3306}`:       `{"mysql": "[redacted]", "password": "[redacted]", "port": 3306}`,
		`{"b":12345678901234567890,"a":-1.50e-7,"c":[],"d":{},"e":null}`: `{"b": 12345678901234567890, "a": -1.50e-7, "c": [], "d": {}, "e": null}`,
		`{"log":"password:\nordinary </b> & line\\"}`:                    `{"log": "password\u003a\nordinary </b> & line\\"}`,
		`{"token":"[redacted]","log":"token: '[redacted]'"}`:             `{"token": "[redacted]", "log": "token: [redacted]"}`,
		`{"log":"--key DB_PASS=\"two\nhunter2\""}`:                       `{"log": "--key [redacted]"}`,
		`{"log":"mysql -p\"one --key \"[redacted]\" hunter2\""}`:         `{"log": "mysql -p[redacted]"}`,
		// Only “name” names a value that isn't right after it.
		`{"display-name":"token","status":"ok","value":"42"}`: `{"display-name": "token", "status": "ok", "value": "42"}`,
		`{"display-name":"token","value":"42"}`:               `{"display-name": "token", "value": "[redacted]"}`,
		// These don't show in the text by itself.
		`{"log":"Cookie: path=C:\\new; sid=hunter2"}`:                        `{"log": "Cookie: [redacted]"}`,
		`{"log":"10%\r--password hunter2\rCookie: sid=hunter2\rdone"}`:       `{"log": "10%\r--password [redacted]\rCookie: [redacted]\rdone"}`,
		`{"log":"password=\"two\nhunter2\" PORT=80"}`:                        `{"log": "password=[redacted] PORT=80"}`,
		`{"log":"mysql -p\"two\nhunter2\" photos\nssh -p 22 atlas"}`:         `{"log": "mysql -p[redacted] photos\nssh -p 22 atlas"}`,
		`{"log":"{\"token\":\"hunter2"}`:                                     `{"log": "{\"token\":[redacted]"}`,
		`{"log":"Cookie: DB_PASS = \"hunter2\"\n--key DB_PASS=\"hunter2\""}`: `{"log": "Cookie: [redacted]\n--key [redacted]"}`,
		`{"log":"mysql is up\nssh -p 22 atlas"}`:                             `{"log": "mysql is up\nssh \u002dp 22 atlas"}`,
		"{\"log\":\"x\\rCookie: DB_PASS = \\\"hunter2\\\"\"}":                `{"log": "x\rCookie: [redacted]"}`,
		"{\"log\":\"x\\r--key DB_PASS=\\\"hunter2\\\" --port 80\"}":          `{"log": "x\r--key [redacted] --port 80"}`,
	} {
		got, err := JSON([]byte(in))
		if err != nil {
			t.Fatal(err)
		}
		var lines bytes.Buffer
		if err := json.Indent(&lines, []byte(want), "", " "); err != nil {
			t.Fatal(err)
		}
		if got != lines.String() || Secrets(got) != got {
			t.Errorf("%s became\n%s\nwant\n%s", in, got, lines.String())
		}
	}
	for _, in := range []string{``, `{`, `{} {}`, `{"a":1,}`} {
		if got, err := JSON([]byte(in)); err == nil {
			t.Errorf("%q became %q", in, got)
		}
	}
}

// Stray quotes and one credential inside another make it unclear where a value ends. JSON may
// then hide more of a text than Secrets does by itself, and never less.
func TestJSONShowsNothingThatSecretsHides(t *testing.T) {
	pieces := []string{
		"it's ", `"`, "'", "\n", "\r", `\`, `\n`, " ", "x", "; ", ",", "{", "}", "=", ":", "password=", "password: ", `token="`, "DB_PASS = ", "api_key", "cookie: a=",
		"--password ", "--key ", "mysql -u x -p ", "Authorization: Bearer ", "name: ", "value: ", planted, `"two ` + planted + `"`, "'two " + planted + "'",
		"\"two\n" + planted + `"`, mask, `"` + mask + `"`,
	}
	b := builder{rand.New(rand.NewPCG(7, 9))}
	hidden := 0
	for range 100_000 {
		var text string
		for range 2 + b.IntN(6) {
			text += pick(b, pieces)
		}
		if !strings.Contains(text, planted) || strings.Contains(Secrets(text), planted) {
			continue
		}
		hidden++
		raw, err := json.Marshal(map[string]string{"log": text})
		if err != nil {
			t.Fatal(err)
		}
		if out, err := JSON(raw); err != nil || strings.Contains(out, planted) {
			t.Fatalf("%q became %s, %v", text, out, err)
		}
	}
	if hidden < 3000 {
		t.Errorf("only %d texts had something to hide", hidden)
	}
}

// A long name mustn't be repeated for each field after it.
func TestJSONWithManyFieldsAfterALongName(t *testing.T) {
	raw := `{"name":"` + strings.Repeat("A", 20000) + `_PASS"`
	for i := range 500 {
		raw += fmt.Sprintf(`,"%d":%d`, i, i)
	}
	m := NewJSONMasker()
	if _, err := m.Mask([]byte(raw + "}")); err != nil {
		t.Fatal(err)
	}
	size := 0
	for asked := range m.lines {
		size += len(asked)
	}
	if size > 2*len(raw) {
		t.Errorf("%d bytes became %d", len(raw), size)
	}
}

func FuzzJSON(f *testing.F) {
	b := builder{rand.New(rand.NewPCG(3, 4))}
	for range 200 {
		var raw strings.Builder
		b.write(&raw, b.build(3, false))
		f.Add([]byte(raw.String()))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		text, err := JSON(raw)
		if (err == nil) != json.Valid(raw) {
			t.Fatal(err)
		}
		if err == nil && (!json.Valid([]byte(text)) || Secrets(text) != text) {
			t.Errorf("%s became\n%s, and then\n%s", raw, text, Secrets(text))
		}
	})
}
