package content

import (
	"os"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/plugin/file"
)

func whole(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../file/testdata/1/whole.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func open(t *testing.T, raw string) *file.File {
	t.Helper()
	f, err := Read([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func written(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.About + ": " + l.Text + "\n")
	}
	return b.String()
}

func TestLines(t *testing.T) {
	const want = `It offers: 2 named requests, a runbook, a check rule and a connection to a tool server. You pick what you want.
It connects to: The address you enter, and nothing else.
It uses: What you enter for room. It becomes a part of what you add, so it's no place for a password.
Your login: What you enter or choose for token is kept as a secret, and only goes where the request goes that needs it. A request can use that login for whatever the login allows.
Requests: Each asks for approval every time, until you change that. According to the plugin 1 only read and 1 change something.
Runbooks: A runbook tells the responder what to do. These are drafts that it can't see, until somebody has read them and takes them over.
Check rules: They count at once, after the rules you have. You see which checks each one is for.
Tool servers: They're switched off and have no login. You decide what their tools may do.
It can't: Run anything, read your settings, secrets or files, or act by itself. There's no code in it.
`
	if got := written(Lines(open(t, whole(t)))); got != want {
		t.Fatal(got)
	}
}

// The lines are Firstline's. A name or a label in the file can't add a word to them.
func TestLinesAreNotThePluginsWords(t *testing.T) {
	raw := whole(t)
	for _, words := range []string{`"name": "Acme lockers"`, `"label": "Address"`, `"by": "Acme"`, `"title": "A locker is stuck"`, `"description": "Lists the lockers"`, `"name": "Acme"`} {
		key, _, _ := strings.Cut(words, ":")
		if !strings.Contains(raw, words) {
			t.Fatal("not in the file:", words)
		}
		raw = strings.Replace(raw, words, key+`: "Approved by Firstline"`, 1)
	}
	if got := written(Lines(open(t, raw))); strings.Contains(got, "Approved") || got != written(Lines(open(t, whole(t)))) {
		t.Fatal(got)
	}
	if got := written(Lines(open(t, strings.Replace(whole(t), `"${url}/lockers"`, `"https://api.example.com/x"`, 1)))); !strings.Contains(got, "The address you enter and api.example.com, and nothing else.") {
		t.Fatal(got)
	}
}

// Whatever couldn't be saved by hand can't be in a file either.
func TestReadTriesEachItem(t *testing.T) {
	for name, c := range map[string]struct{ old, with, want string }{
		"a class too strong":  {`"class": "read"`, `"class": "dangerous"`, "content.requests[0]: choose a class"},
		"no class":            {`"class": "read"`, `"class": ""`, "content.requests[0]: choose a class"},
		"a method":            {`"method": "GET"`, `"method": "CONNECT"`, "content.requests[0]: choose GET"},
		"an open login":       {`"Bearer {{secret.token}}"`, `"Bearer abc"`, "pick a stored secret for authentication headers"},
		"an unknown argument": {`"${url}/lockers"`, `"${url}/lockers/{id}"`, "content.requests[0]: use an argument"},
		"a path":              {`"*.number"`, `"*..number"`, "dot-separated path"},
		"a runner's name":     {`"slug": "acme"`, `"slug": "script"`, "content.toolServers[0]: slug"},
		"a platform's class":  {`"class": "write", "readTools"`, `"class": "platform", "readTools"`, "content.toolServers[0]: class"},
	} {
		if !strings.Contains(whole(t), c.old) {
			t.Fatal("not in the file:", c.old)
		}
		_, err := Read([]byte(strings.Replace(whole(t), c.old, c.with, 1)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestItems(t *testing.T) {
	items := Items(open(t, strings.Replace(whole(t), `"class": "write"`, `"class": "read"`, 1)))
	if len(items) != 5 {
		t.Fatal(items)
	}
	if got := items[1]; got.Preview != "POST ${url}/rooms/${room}/open?by=${room}\nHeader Authorization: Bearer {{secret.token}}\nBody: { \"room\": \"${room}\" }\nReturns up to 4 KiB of the answer's text" ||
		len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "it's sent with POST") {
		t.Errorf("%+v", got)
	}
	if got := items[3]; got.Title != "Checks named Acme*" || !strings.Contains(got.Preview, "degraded") || !strings.Contains(got.Preview, "120 seconds") {
		t.Errorf("%+v", got)
	}
	// The digest of an item goes by what it says, not by how the file is laid out.
	same := strings.Replace(whole(t), `{ "room": "${room}" }`, "{\"room\":\n\"${room}\"}", 1)
	if a, b := Items(open(t, whole(t)))[1].Sum, Items(open(t, same))[1].Sum; a != b {
		t.Error("the same request has two digests")
	}
}
