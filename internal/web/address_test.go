package web

import (
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/redact"
)

func TestNormal(t *testing.T) {
	for given, want := range map[string]string{
		"https://docs.example.com":                                "https://docs.example.com/",
		"  HTTPS://Docs.Example.COM:443/Restart ":                 "https://docs.example.com/Restart",
		"http://docs.example.com:80":                              "http://docs.example.com/",
		"https://docs.example.com:0443/":                          "https://docs.example.com/",
		"http://docs.example.com:443/":                            "http://docs.example.com:443/",
		"https://docs.example.com:/a":                             "https://docs.example.com/a",
		"https://docs.example.com./a":                             "https://docs.example.com/a",
		"https://docs.example.com/%7Eteam/%72estart":              "https://docs.example.com/~team/restart",
		"https://docs.example.com/%40team/a%2fb%3Fc":              "https://docs.example.com/@team/a%2Fb%3Fc",
		"https://docs.example.com/a/..%2fb":                       "https://docs.example.com/b",
		"https://docs.example.com/a%2f/b":                         "https://docs.example.com/a/b",
		"https://docs.example.com/a%252fb":                        "https://docs.example.com/a%252fb",
		"https://docs.example.com/a/./b/../c":                     "https://docs.example.com/a/c",
		"https://docs.example.com/a/%2e%2e/%2E%2e/../c/":          "https://docs.example.com/c/",
		"https://docs.example.com/a/..":                           "https://docs.example.com/",
		"https://docs.example.com//a///b//":                       "https://docs.example.com/a/b/",
		"https://docs.example.com/web/https://example.net/a":      "https://docs.example.com/web/https://example.net/a",
		"https://docs.example.com/a b/c\\d/é":                     "https://docs.example.com/a%20b/c%5Cd/%C3%A9",
		"https://docs.example.com/C%2B%2B/a+b;c=1":                "https://docs.example.com/C%2B%2B/a+b;c=1",
		"https://docs.example.com/?":                              "https://docs.example.com/",
		"https://docs.example.com/a?q=a%2Fb%20c&r=%c3%a9&s=%zz#x": "https://docs.example.com/a?q=a/b%20c&r=%C3%A9&s=%25zz",
		"https://bücher.example.com/":                             "https://xn--bcher-kva.example.com/",
		"https://ｄｏｃｓ。example.com/":                               "https://docs.example.com/",
		"https://my_docs.example.com/":                            "https://my_docs.example.com/",
		"https://r3---a.example.com/":                             "https://r3---a.example.com/",
		"https://1.1.1.1/":                                        "https://1.1.1.1/",
		"https://[2606:4700:0::1111]:443/":                        "https://[2606:4700::1111]/",
		"https://[::ffff:8.8.8.8]/":                               "https://8.8.8.8/",
	} {
		got, err := Normal(given)
		if err != nil || got != want {
			t.Errorf("%s: got %s, %v", given, got, err)
			continue
		}
		if again, err := Normal(got); err != nil || again != got {
			t.Errorf("%s isn't its own normal form: %s, %v", got, again, err)
		}
	}
}

func refusal(t *testing.T, err error) string {
	t.Helper()
	if _, ok := errors.AsType[Refused](err); err != nil && !ok {
		t.Errorf("not a refusal: %v", err)
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestAddressesThatAreRefused(t *testing.T) {
	for address, why := range map[string]string{
		"":                                      "starts with https://",
		"docs.example.com/restart":              "starts with https://",
		"//docs.example.com/restart":            "starts with https://",
		"https:docs.example.com":                "starts with https://",
		"https:///restart":                      "starts with https://",
		"file:///etc/passwd":                    "starts with https://",
		"ftp://docs.example.com/":               "starts with https://",
		"javascript:alert(1)":                   "starts with https://",
		"https://docs example.com/":             "isn't a web address",
		"https://ex%61mple.com/":                "isn't a web address",
		"https://docs.example.com\\@evil.test/": "isn't a web address",
		"https://docs.example.com:http/":        "isn't a web address",
		"https://docs.example.com:0/":           "a port that doesn't exist",
		"https://docs.example.com:65536/":       "a port that doesn't exist",
		"https://docs..example.com/":            "host that can exist",
		"https://docs.example.com../":           "host that can exist",
		"https://ex!mple.com/":                  "host that can exist",
		"https://xn--a.example.com/":            "host that can exist",
		"https://\x88.example.com/":             "host that can exist",
		"https://例え.0%80/":                      "host that can exist",
		"https://docs.example.com/\u200bshop":   "can't be seen",
		"https://docs.example.com/a\tb":         "can't be seen",

		"https://harbour:tides@docs.example.com/": "before the @",
		"https://harbour@docs.example.com/":       "before the @",
		"https://@docs.example.com/":              "before the @",

		"http://10.0.0.5/":                             "private address",
		"http://192.168.1.1:8080/":                     "private address",
		"http://127.0.0.1/":                            "private address",
		"http://169.254.169.254/latest/meta-data/":     "private address",
		"http://100.100.100.100/":                      "private address",
		"http://0.0.0.0/":                              "private address",
		"http://[::1]/":                                "private address",
		"http://[fd00::5]/":                            "private address",
		"http://[fe80::1%25eth0]/":                     "private address",
		"http://[::ffff:10.0.0.5]/":                    "private address",
		"http://１０.0.0.5/":                             "private address",
		"http://localhost:3000/":                       "private address",
		"http://LOCALHOST./":                           "private address",
		"http://nas/":                                  "private address",
		"http://nas.lan/":                              "private address",
		"http://nas.LOCAL./":                           "private address",
		"http://box.home.arpa/":                        "private address",
		"http://metadata.google.internal/":             "private address",
		"http://2130706433/":                           "host that can exist",
		"http://127.1/":                                "host that can exist",
		"http://0x7f.0.0.1/":                           "host that can exist",
		"http://0177.0.0.1/":                           "host that can exist",
		"http://10.0.0.5.6/":                           "host that can exist",
		"https://docs.example.com/" + long(MaxAddress): "1000 is the most",
		"https://docs.example.com/" + strings.Repeat("é", 400): "1000 is the most",
		"https://docs.example.com/?q=" + long(MaxQuery):        "200 is the most",
	} {
		if _, err := Normal(address); err == nil || !strings.Contains(refusal(t, err), why) {
			t.Errorf("%.60s: %v", address, err)
		}
	}
	for _, address := range []string{"http://10.0.0.5/", "http://nas/"} {
		if _, err := Normal(address); !strings.Contains(err.Error(), "http_check or a command on a runner") {
			t.Error("it doesn't say what to use instead:", err)
		}
	}
}

func long(n int) string { return strings.Repeat("a", n) }

func TestCredentialsStayHere(t *testing.T) {
	const password, stored = "wh3n-the-t1de-turns", "correct/horse+battery"
	inBase64 := base64.StdEncoding.EncodeToString
	guard := Guard{Secrets: redact.Spellings(stored)}
	for _, part := range []string{
		"?password=" + password,
		"?q=" + url.QueryEscape("password="+password),
		"?q=" + url.QueryEscape(url.QueryEscape("password="+password)),
		"?q=" + inBase64([]byte("password="+password)),
		"?q=x-" + url.QueryEscape(inBase64([]byte("the api_key="+password))),
		"notes/ghp_abcdefghijklmnopqrst",
		"#token=" + password,
		"?q=" + url.QueryEscape("mysql -u root -p"+password),
		"?q=" + url.QueryEscape(stored),
		"?q=" + url.QueryEscape(url.QueryEscape(stored)),
		"?q=" + url.QueryEscape(inBase64([]byte("root:"+stored))),
		"?q=" + base64.RawURLEncoding.EncodeToString([]byte("a"+stored)),
		"?token=" + password + "&q=" + url.QueryEscape("password="+password),
	} {
		_, err := guard.Address("https://docs.example.com/" + part)
		why := refusal(t, err)
		if err == nil || !strings.Contains(why, "password or key") {
			t.Errorf("%s: %v", part, err)
		}
		for _, secret := range []string{password, stored, "abcdefghijklmnopqrst", inBase64([]byte(stored))} {
			if strings.Contains(why, secret) || strings.Contains(why, url.QueryEscape(secret)) {
				t.Errorf("%s: the refusal repeats it: %s", part, why)
			}
		}
	}
	if err := guard.Check("restart harbour token=" + password); !strings.Contains(refusal(t, err), "Take out") {
		t.Error("it doesn't say what to take out:", err)
	}
	// What's masked already gives nothing away.
	if _, err := guard.Address("https://docs.example.com/?token=[redacted]"); err != nil {
		t.Error(err)
	}
}

func TestNamesFromInsideStayHere(t *testing.T) {
	guard := Guard{Names: []string{"Harbour-1", "web", ""}}
	for _, text := range []string{
		"why is 192.168.1.20 down", "10.0.0.5:8080 refused the connection", "ping fd12:3456::7 fails", "100.101.102.103",
		"host.docker.internal", "nas.lan", "NAS.local.", "grafana.svc.cluster.local", "http://printer:8080/", "https://box/", "http://jail.local/", "mount //nas.local/films", "connection refused on backup.home:8443", "box.internal(down)",
		"HARBOUR-1 doesn't answer", "harbour%2D1", "the web container", "https://harbour-1.example.com/",
		"connect ECONNREFUSED 127.0.0.1:5432", "listen on [::1]:80", "curl http://169.254.169.254/latest/meta-data",
	} {
		if why := refusal(t, guard.Check(text)); !strings.HasPrefix(why, "Take out ") {
			t.Errorf("%s: %q", text, why)
		}
	}
	for _, address := range []string{
		"https://harbour-1.example.com/", "https://docs.example.com/?host=harbour-1", "https://docs.example.com/10.0.0.5",
		"https://docs.example.com/%31%30.0.0.5", "https://docs.example.com/a#nas.lan",
	} {
		if _, err := guard.Address(address); !strings.HasPrefix(refusal(t, err), "Take out ") {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func TestOrdinaryWordsMayLeave(t *testing.T) {
	guard := Guard{Names: []string{"harbour", "web"}, Secrets: redact.Spellings("wh3n-the-t1de-turns")}
	for _, text := range []string{
		"postgres docker compose healthcheck",
		"connect ECONNREFUSED on port 5432",
		"Error: invalid token: expected a string",
		"password authentication failed for user",
		"/etc/fail2ban/jail.local and .env.local",
		"/var/lib/docker/overlay2 no space left on device",
		"java user.home os.path.home",
		"python pathlib.Path.home() RuntimeError",
		"org.gradle.java.home is invalid",
		"werkzeug.local() isn't bound",
		"/etc/fail2ban/jail.d/sshd.local",
		"version 10.11.6 and v10.0.1.2",
		"std::fd::AsFd 12:30:45 a::b",
		"web-server webhook harbour_master",
		"C++ 100% cpu %zz",
		"netmask 255.255.255.0",
		"dc2f3f4a-1d2c-4b5a-9e8f-0123456789ab",
	} {
		if err := guard.Check(text); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	for _, address := range []string{
		"https://docs.harbour-hosting.example/how-to-restart-a-program",
		"https://www.example.com/docs/getting-started/authentication-tokens-and-passwords",
		"https://docs.example.com/search?q=is%3Aissue+crash+loop&page=2",
		"https://docs.example.com/library/pathlib.html#pathlib.Path.home",
	} {
		if _, err := guard.Address(address); err != nil {
			t.Errorf("%s: %v", address, err)
		}
	}
}

func FuzzNormal(f *testing.F) {
	for _, s := range []string{"https://docs.example.com/a/../b//c?q=%2f#d", "http://[::1]:80/", "https://例え.example.com:443/%e3%81%82?+&;=", "https://a.example.com/x://%2e./y"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		once, err := Normal(s)
		if err != nil {
			refusal(t, err)
			return
		}
		if twice, err := Normal(once); err != nil || twice != once {
			t.Fatalf("%q became %q and then %q, %v", s, once, twice, err)
		}
	})
}
