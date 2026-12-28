package policy

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestWhatFitsInABlank(t *testing.T) {
	for text, tc := range map[string]struct{ fits, not []string }{
		"zpool status {name}": {
			[]string{"zpool status tank", "zpool status tank-2", "zpool status a_b.c:d@e+f"},
			[]string{"zpool status", "zpool status ", "zpool status -x", "zpool status tank -v", "zpool status tank\n", "zpool status tank;reboot", "zpool status $(id)", "zpool status `id`", "zpool status a|b", "zpool status a&b",
				"zpool status a>b", "zpool status 'a'", "zpool status .", "zpool status ../x", "zpool status a/b", "zpool status tank\nreboot", "x zpool status tank", "zpool status tänk", "zpool status *", "zpool status ~"},
		},
		"tail -n {number} /var/log{path}": {
			[]string{"tail -n 50 /var/log/syslog", "tail -n 1 /var/log/app/error.log"},
			[]string{"tail -n -5 /var/log/a", "tail -n 5 /var/log", "tail -n 5 /var/log/", "tail -n 5 /var/log/../../etc/shadow", "tail -n 5 /var/log//a", "tail -n 5 /var/log/.ssh/id", "tail -n 5 /var/log/a/.env", "tail -n ५ /var/log/a", "tail -n 5 /var/log/a /etc/shadow", "tail -n 5 /var/logs"},
		},
		"/etc/{name}": {[]string{"/etc/exports", "/etc/fstab"}, []string{"/etc/", "/etc/a/b", "/etc/.pwd.lock", "/etc/..", "/etcexports"}},
	} {
		pattern, err := Expand("command", []string{text})
		if strings.HasPrefix(text, "/") {
			pattern, err = Expand("path", []string{text})
		}
		if err != nil {
			t.Fatal(text, err)
		}
		for _, v := range tc.fits {
			if !wholeMatch(pattern, v) {
				t.Errorf("%s doesn't match %q", text, v)
			}
		}
		for _, v := range tc.not {
			if wholeMatch(pattern, v) {
				t.Errorf("%s matches %q", text, v)
			}
		}
	}
}

func TestWhichCommandsCanHaveABlank(t *testing.T) {
	for _, good := range []string{
		"zpool status {name}", "systemctl status {name}", // the second word is fixed
		"ls /srv/{name}", "cat /var/log{path}", "tail -n{number} /var/log{path}", "tail --lines={number} /a", "smartctl --device={name} /dev/sda", "/usr/sbin/zpool list {name}",
		// Without a blank a command only matches itself.
		"docker ps | grep 'a b' > /tmp/x; reboot", "sudo zpool clear tank", "awk '{print $1}' /etc/hosts", "echo {} {a,b} ${HOME}",
	} {
		pattern, err := Expand("command", []string{good})
		if err != nil {
			t.Errorf("%s: %v", good, err)
		} else if back, ok := Templates(pattern); !ok || back[0] != good {
			t.Errorf("%s came back as %q", good, back)
		}
	}
	for bad, why := range map[string]string{
		"{name} status": "start with the program", "/opt/{name} a": "start with the program", "A={name} zpool status": "start with the program", "A=1 zpool status {name}": "start with the program",
		"zpool {name} tank": "can't be {name}", "zpool s{name} tank": "can't be {name}", "cat {name}": "can't be {name}", "restic -q --no-lock {name}": "can't be {name}",
		"sudo zpool status {name}": "sudo runs what", "/bin/sh -c {path}": "sh runs what", "env zpool status {name}": "env runs what", "timeout 5 {name}": "timeout runs what", "python3.12 -u {path}": "python3.12 runs what",
		"docker logs --tail 5 {name}": "docker runs what", "xargs -n {number} rm": "xargs runs what", "nice -n 5 {name}": "nice runs what", "find /srv -name {name}": "find runs what", "bash /a {name}": "bash runs what",
		"zpool status {name}; reboot": "one plain command", "zpool status '{name}'": "one plain command", "zpool status \"{name}\"": "one plain command", "zpool status {name} | wc": "one plain command", "zpool status $X {name}": "one plain command",
		"zpool status {name} > a": "one plain command", "zpool  status {name}": "one plain command", " zpool status {name}": "one plain command", "zpool status {name}\nreboot": "one plain command", "ls /srv/* {name}": "one plain command", "ls ~/{name}": "one plain command",
		"zpool status `{name}`": "one plain command", "zpool status {name} \\": "one plain command", "zpool status {name} #": "one plain command", "a b {name} & c": "one plain command", "a b (c) {name}": "one plain command", "a b !{name}": "one plain command",
		"zpool status -{name}": "comes after =", "smartctl -d{path} a": "comes after =", "zpool status {host}": "no blank {host}", "zpool status {name}{number}": "between two blanks", "tail -n {number}{path}": "between two blanks", "": "can't be empty",
	} {
		if _, err := Expand("command", []string{bad}); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%q: %v, want %q", bad, err, why)
		}
	}
	if _, err := Expand("container", nil); err == nil {
		t.Error("took no value")
	}
	if _, err := Expand("container", make([]string, mostValues+1)); err == nil {
		t.Error("took too many values")
	}
	if p, err := Expand("container", []string{"photos-{name}", "a|b"}); err != nil || !wholeMatch(p, "photos-web") || !wholeMatch(p, "a|b") || wholeMatch(p, "a") {
		t.Error(p, err)
	}
}

// The console reads patterns by the same examples.
func TestPatternsAsPeopleReadThem(t *testing.T) {
	var examples struct {
		Blanks   []Blank
		Patterns []struct {
			Pattern string
			Values  []string
		}
	}
	raw, err := os.ReadFile("testdata/blanks.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &examples); err != nil {
		t.Fatal(err)
	}
	if !slices.EqualFunc(examples.Blanks, Blanks, func(a, b Blank) bool { return a.Name == b.Name && a.Pattern == b.Pattern }) {
		t.Error("the examples have other blanks")
	}
	for _, tc := range examples.Patterns {
		values, ok := Templates(tc.Pattern)
		if ok != (tc.Values != nil) || !slices.Equal(values, tc.Values) {
			t.Errorf("%s: %q, want %q", tc.Pattern, values, tc.Values)
		}
	}
}

func FuzzTemplates(f *testing.F) {
	for _, seed := range []string{"photos", `(?:a|b\|c)`, Blanks[0].Pattern, Blanks[2].Pattern, `\`, `(?:|a)`, "a{name}b", "\x00"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, pattern string) {
		if values, ok := Templates(pattern); ok && compileAll(values) != pattern {
			t.Errorf("%q reads as %q, which is another rule", pattern, values)
		}
	})
}
