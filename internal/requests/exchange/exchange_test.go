package exchange

import (
	"strings"
	"testing"
)

func TestLimitCountsWholeMatches(t *testing.T) {
	a := Answer{Limit: 2, Fields: []AnswerField{{"state", "workers.*.state"}, {"deep", "queues.*.jobs.*.id"}, {"none", "workers.*.age"}, {"second", "workers.1.state"}}}
	out, missing := a.pick(`{"workers":[{},{"state":"up"},{"state":"down"},{"state":"late"}],"queues":[{"jobs":[]},{"jobs":[{},{"id":1}]},{"jobs":[{"id":2},{"id":3}]}]}`, nil)
	if !strings.HasPrefix(out, `{"deep":[1,2],"second":"up","state":["up","down"]}`) || strings.Join(missing, ",") != "none" {
		t.Fatal(out, missing)
	}
}

func TestOrigin(t *testing.T) {
	for address, want := range map[string]string{
		"http://app:8080":                 "http://app:8080",
		"http://App:8080/jobs/{id}?q=a b": "http://app:8080",
		"https://status.internal:443/":    "https://status.internal",
		"http://status.internal:80":       "http://status.internal",
		"https://status.internal:80":      "https://status.internal:80",
		"http://app:08080":                "http://app:8080",
		"http://10.0.0.1:8080":            "http://10.0.0.1:8080",
		"http://[FD00::0:1]:8080":         "http://[fd00::1]:8080",
		"http://app_1":                    "http://app_1",
		"http://*.internal":               "",
		"http://user@app":                 "",
		"http://[fe80::1%25eth0]":         "",
		"http://app:0":                    "",
		"http://app:99999":                "",
		"ftp://app":                       "",
		"http://":                         "",
		"app:8080":                        "",
	} {
		if got, err := Origin(address); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", address, got, err)
		}
	}
}

// An argument is text, whatever it looks like. It must never bring in a secret, which would then
// go somewhere nobody approved.
func TestArgumentThatLooksLikeAPlaceholder(t *testing.T) {
	r := Request{Method: "POST", URL: "http://app/{a}", Body: `{"a":"{a}","k":"{{secret.key}}"}`, Headers: map[string]string{"X-Key": "{{secret.key}}"}, Args: map[string]string{"a": "{{secret.key}}{a}"}}
	p, err := r.Fill(map[string]string{"key": "pencil-cactus-934"})
	if err != nil || p.Address != "http://app/%7B%7Bsecret.key%7D%7D%7Ba%7D" || p.Body != `{"a":"{{secret.key}}{a}","k":"pencil-cactus-934"}` || p.Headers["X-Key"] != "pencil-cactus-934" {
		t.Fatal(p, err)
	}
	if _, err := r.Fill(map[string]string{}); err == nil {
		t.Fatal("left out a secret without a word")
	}
}
