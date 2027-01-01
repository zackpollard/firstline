package content

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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

func open(t testing.TB, raw string) *file.File {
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
		if l.Warn {
			b.WriteString("! ")
		}
		b.WriteString(l.About + ": " + l.Text + "\n")
	}
	return b.String()
}

func TestLines(t *testing.T) {
	const want = `It offers: 2 named requests, a runbook, a check rule and a connection to a tool server. You pick what you want.
It connects to: The address you enter, and nothing else.
It uses: What you enter for "room". It becomes a part of what you add, so it's no place for a password.
Your login: What you enter or choose for "token" is kept as a secret. The requests send it only to their own address, and one that you choose keeps what it's allowed elsewhere. A request can use that login for whatever the login allows.
Requests: Each asks for approval every time, until you change that. According to the plugin, 1 only reads and 1 changes something.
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
		"a class too strong":  {`"class": "read"`, `"class": "dangerous"`, "content.requests[0].class: choose read, operate or write"},
		"no class":            {`"class": "read"`, `"class": ""`, "content.requests[0].class: choose read, operate or write"},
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

// Looking at a file must not cost much, whoever wrote it, because alerts and pages go through the same process.
// A few letters of a pattern can stand for a lot.
func TestLookingAtPatternsIsCheap(t *testing.T) {
	patterns := func(requests, args int, pattern string) string {
		f := open(t, whole(t))
		first := f.Content.Requests[0]
		for i := range requests {
			r := first
			r.Name, r.Args = fmt.Sprintf("r%d", i), map[string]file.Argument{}
			for j := range args {
				name := fmt.Sprintf("a%d", j)
				r.URL += "/{" + name + "}"
				r.Args[name] = file.Argument{Description: "x", Pattern: pattern}
			}
			f.Content.Requests = append(f.Content.Requests, r)
		}
		raw, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for name, c := range map[string]struct {
		raw   string
		taken bool
		most  uint64 // MB
	}{
		"as large as it goes": {patterns(48, 10, "[a-z]{1000}[a-z]{1000}"), true, 600},
		"far too large":       {patterns(1, 1, strings.Repeat("x{1000}", 30_000)), false, 30},
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := Read([]byte(c.raw))
		runtime.ReadMemStats(&after)
		if got := (after.TotalAlloc - before.TotalAlloc) >> 20; (err == nil) != c.taken || got > c.most {
			t.Errorf("%s: %d MB, %v", name, got, err)
		}
	}
}

func TestItems(t *testing.T) {
	items := Items(open(t, strings.Replace(whole(t), `"class": "write"`, `"class": "read"`, 1)))
	if len(items) != 5 {
		t.Fatal(items)
	}
	if got := items[1]; got.Preview != "POST ${url}/rooms/${room}/open?by=${room}\nHeader Authorization: Bearer {{secret.token}}\nBody: {\"room\":\"${room}\"}\nReturns up to 4 KiB of the answer's text\nThe plugin says that it only reads" ||
		len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "it's sent with POST") {
		t.Errorf("%+v", got)
	}
	if got := items[3]; got.Title != "Checks named Acme*" || !strings.Contains(got.Preview, "degraded") || !strings.Contains(got.Preview, "after 2 minutes") {
		t.Errorf("%+v", got)
	}
	// Whatever makes two versions of a request different can be seen.
	more := strings.Replace(whole(t), `"limit": 50`, `"limit": 100`, 1)
	if a, b := Items(open(t, whole(t)))[0], Items(open(t, more))[0]; !strings.Contains(a.Preview, "Returns number (*.number) of the answer, up to 50 items") || !strings.Contains(b.Preview, "up to 100 items") || a.Sum == b.Sum {
		t.Errorf("%+v\n%+v", a, b)
	}
	usual, said := strings.Replace(whole(t), `, "limit": 50`, "", 1), strings.Replace(whole(t), `"limit": 50`, `"limit": 20`, 1)
	if a, b := Items(open(t, usual))[0], Items(open(t, said))[0]; a.Preview != b.Preview || a.Sum != b.Sum {
		t.Errorf("%+v\n%+v", a, b)
	}
	// An escape in the file can't hide what's sent, and where it goes has a field of its own.
	odd := open(t, strings.Replace(whole(t), `{ "room": "${room}" }`, `{"room": "${room}", "\u0061ction": "\u0064elete", "k": "\u007b\u007bsecret.token}}"}`, 1))
	if got := Items(odd)[1]; !strings.Contains(got.Preview, `Body: {"action":"delete","k":"{{secret.token}}","room":"${room}"}`) || got.Goes != "${url}" {
		t.Errorf("%+v", got)
	}
	if got := Items(open(t, strings.Replace(whole(t), `"${url}/lockers"`, `"https://api.example.com/x?y=1"`, 1)))[0]; got.Goes != "api.example.com" {
		t.Errorf("%+v", got)
	}
	// The digest of an item goes by what it says, not by how the file is laid out.
	same := strings.Replace(whole(t), `{ "room": "${room}" }`, "{\"room\":\n\"${room}\"}", 1)
	if a, b := Items(open(t, whole(t)))[1].Sum, Items(open(t, same))[1].Sum; a != b {
		t.Error("the same request has two digests")
	}
}

// An update asks about whatever has another digest, so each difference has to be there to read.
func TestADifferenceCanBeSeen(t *testing.T) {
	good := strings.Replace(whole(t), `"${url}/lockers",`, `"${url}/lockers/{id}", "args": {"id": {"description": "Which", "values": ["1", "2"]}},`, 1)
	for _, c := range []struct{ old, with string }{
		{"Lists the lockers", "Lists lockers"}, {`"method": "GET"`, `"method": "HEAD"`}, {`"${url}/lockers/{id}"`, `"${url}/v2/lockers/{id}"`},
		{`"Bearer {{secret.token}}"`, `"Token {{secret.token}}"`}, {`"name": "number"`, `"name": "Number"`}, {`"*.number"`, `"*.id"`}, {`"limit": 50`, `"limit": 51`},
		{`"class": "read"`, `"class": "operate"`}, {`"description": "Which"`, `"description": "Which one"`}, {`["1", "2"]`, `["1"]`}, {`"values": ["1", "2"]`, `"pattern": "[12]"`},
		{`{ "room": "${room}" }`, `{ "room": 1.0 }`}, {`{ "text": true }`, `{}`}, {"A locker is stuck", "One is stuck"}, {`["Acme*"]`, `["Acme"]`}, {"by hand", "slowly"},
		{`"matchName": "Acme*"`, `"matchName": "Acme"`}, {`"matchName": "Acme*"`, `"matchName": "Acme*", "matchLabels": {"a": "b"}`}, {`"impact": "degraded"`, `"impact": "outage"`}, {`"graceSeconds": 120`, `"graceSeconds": 121`},
		{`"name": "Acme",`, `"name": "Lockers",`}, {`"${url}/mcp"`, `"${url}/mcp/"`}, {`"class": "write", "readTools"`, `"class": "read", "readTools"`}, {`["list_*"]`, `["list"]`},
	} {
		if !strings.Contains(good, c.old) {
			t.Fatal("not in the file:", c.old)
		}
		differ := 0
		old, now := Items(open(t, good)), Items(open(t, strings.Replace(good, c.old, c.with, 1)))
		for i, a := range old {
			b := now[i]
			if a.Sum != b.Sum {
				differ++
			}
			if (a.Sum != b.Sum) != (a.Title+a.Preview != b.Title+b.Preview) {
				t.Errorf("%s: %+v\n%+v", c.with, a, b)
			}
		}
		if differ != 1 {
			t.Errorf("%s changed %d items", c.with, differ)
		}
	}
}

// Whoever has one of these files can go on using it. A file is never taken out of that folder, and
// what somebody could pick from it stays the same.
func TestOldFilesStayGood(t *testing.T) {
	files, err := filepath.Glob("../file/testdata/1/*.json")
	if err != nil || len(files) < 3 {
		t.Fatal(files, err)
	}
	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := Read(raw)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var keys []string
		for _, item := range Items(f) {
			keys = append(keys, item.Kind+" "+item.Name)
		}
		want := map[string]string{
			"scrutiny-1.0.0.json":       "request scrutiny-drives, runbook scrutiny-drive, monitor Drives in Scrutiny",
			"unifi-1.0.0.json":          "request unifi-lines, request unifi-line-log, request unifi-outages, request unifi-devices, request unifi-device-log, runbook unifi-device-offline, runbook unifi-line-down, monitor Internet lines in UniFi, monitor Devices in UniFi",
			"whole.json":                "request lockers, request open, runbook locker-stuck, checkRule lockers, toolServer acme",
			"immich-1.0.0.json":         "request immich-queues, request immich-storage, request immich-version, request immich-resume-queue, runbook immich-disk-full, runbook immich-down, runbook immich-photos-not-processed, checkRule machine-learning",
			"home-assistant-1.0.0.json": "request home-assistant-status, request home-assistant-entity, request home-assistant-check-config, request home-assistant-reload-integration, request home-assistant-restart, runbook home-assistant-devices-unavailable, runbook home-assistant-down, checkRule restarts, toolServer home_assistant",
		}[filepath.Base(name)]
		if got := strings.Join(keys, ", "); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// lockers is the example with code, with its provides and content replaced if they're given.
func lockers(t testing.TB, provides, content string) *file.File {
	t.Helper()
	raw, err := os.ReadFile("../file/testdata/1/code/lockers-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	if provides != "" {
		all["provides"] = json.RawMessage(provides)
	}
	if content != "" {
		all["content"] = json.RawMessage(content)
	}
	if raw, err = json.Marshal(all); err != nil {
		t.Fatal(err)
	}
	return open(t, string(raw))
}

// An app report that's on asks by itself, so a file with one can't promise that it doesn't.
func TestLinesOfAppReport(t *testing.T) {
	raw, err := os.ReadFile("../../../plugins/scrutiny-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	f := open(t, string(raw))
	code := lockers(t, "", "")
	code.Content = f.Content
	for _, f := range []*file.File{f, code} {
		got := written(Lines(f))
		if !strings.Contains(got, "App reports: They start turned off. Once you turn one on, it sends its request on a schedule without asking.\n") || strings.Contains(got, "by itself") {
			t.Error(got)
		}
	}
}

func TestLinesOfCode(t *testing.T) {
	want := `It adds: A secret store, "Acme lockers".
It connects to: The address you enter, and nothing else.
It's told: The key of each secret that's wanted and what you enter for "address".
It gives back: The names of the keys that your login sees, and the secrets that your requests and scripts ask for. Those are masked in answers, like any other. If it gives back the wrong one, Firstline can't tell.
It uses your login: Firstline adds what you enter for "token" to its requests to the address you enter, and doesn't give it to the code.
Your login: It can use that for whatever the login allows, so use one that can only read what's needed.
It can't: Read other settings, secrets or files, act by itself or approve anything. Its code only runs when somebody tests the login, or when a search, a request or a script needs it.
`
	f := lockers(t, "", "")
	if got := written(Lines(f)); got != want {
		t.Error(got)
	}
	if got := Allows(f); len(got) != 0 {
		t.Error(got)
	}

	// The same with a request to pick. What's said about that isn't about the code.
	got := written(Lines(lockers(t, "", `{"requests": [{"name": "count", "description": "Counts", "method": "GET", "url": "https://api.example.com/count", "class": "read"}]}`)))
	if !strings.Contains(got, "\nIt also offers: A named request. You pick what you want.\nThose connect to: Api.example.com, and nothing else.\n") ||
		strings.Contains(got, "no code in it") || !strings.HasSuffix(got, "needs it.\n") {
		t.Error(got)
	}
}

// Whatever lets a plugin's code pass something on to another server is said, and has to be written down by whoever pins it.
func TestWarningLines(t *testing.T) {
	const example = `"key": {"label": "Key", "pattern": "[a-z]+"}, "exampleKey": "a", "description": "Secrets.", "family": "secretStore"`
	f := lockers(t, `[
		{"kind": "vault", "name": "Vault", `+example+`, "example": {"address": "https://a.example.invalid", "backup": "https://b.example.invalid", "region": "eu", "token": "private-value", "seed": "private-value"},
		 "fields": [{"name": "address", "label": "A", "type": "url", "required": true}, {"name": "backup", "label": "B", "type": "url", "required": true}, {"name": "region", "label": "R", "type": "text", "required": true},
		            {"name": "token", "label": "T", "type": "secret", "required": true}, {"name": "seed", "label": "S", "type": "secret", "read": true}],
		 "network": [{"setting": "address", "headers": {"Authorization": "Bearer {token}"}}, {"setting": "backup"}, {"host": "store.{region}.example.com", "basic": "{region}:{token}"}, {"host": "*.example.net"}]},
		{"kind": "cloud", "name": "Cloud", `+example+`, "example": {"seed": "private-value"}, "fields": [{"name": "seed", "label": "S", "type": "secret", "required": true, "read": true}], "network": [{"host": "api.example.org"}]},
		{"kind": "open", "name": "Open", `+example+`, "network": [{"host": "*.example.org"}]}]`, "")
	want := `It adds: 3 secret stores, "Vault", "Cloud" and "Open".
"Vault" connects to: The address you enter for "address", the address you enter for "backup", store.{region}.example.com and any address under example.net, and nothing else.
"Vault" is told: The key of each secret that's wanted and what you enter for "address", "backup" and "region". It could send all of that, and the secrets it gets, to any address that it connects to.
! "Vault" reads your login: Its code gets what you enter for "seed", and could show it in a message or send it to any address that it connects to.
"Vault" uses your login: Firstline adds what you enter for "token" to its requests to the address you enter for "address" and store.{region}.example.com, and doesn't give it to the code.
"Cloud" connects to: api.example.org, and nothing else.
"Cloud" is told: The key of each secret that's wanted.
! "Cloud" reads your login: Its code gets what you enter for "seed", and could show it in a message or send it to api.example.org.
"Open" is told: The key of each secret that's wanted. It could send all of that, and the secrets it gets, to any address that it connects to.
`
	got := written(Lines(f))
	for line := range strings.Lines(want) {
		if !strings.Contains("\n"+got, "\n"+line) {
			t.Errorf("no %s in\n%s", line, got)
		}
	}
	if got := strings.Join(Allows(f), ", "); got != "store.{region}.example.com, *.example.net, read acme.vault.seed, api.example.org, read acme.cloud.seed, *.example.org" {
		t.Error(got)
	}
}

func TestAppReportSettings(t *testing.T) {
	raw, err := os.ReadFile("../file/testdata/1/scrutiny-1.0.0.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ old, next, why string }{
		{"1800", "299", "intervalSeconds"},
		{`"timeoutSeconds": 20`, `"timeoutSeconds": 301`, "timeoutSeconds"},
		{"200-299", "invalid", "expectStatus"},
		{`"list": "data.summary"`, `"list": "data..summary"`, "read.list"},
		{"device.model_name", "", "read.text"},
	} {
		if _, err := Read([]byte(strings.Replace(string(raw), tc.old, tc.next, 1))); err == nil || !strings.Contains(err.Error(), tc.why) {
			t.Errorf("%s: %v", tc.old, err)
		}
	}
}
