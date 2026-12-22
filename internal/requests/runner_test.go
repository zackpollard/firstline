package requests

import (
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// What was stored and approved before requests could name a runner stays as it was. The hash is
// the one that version of Firstline made.
func TestARequestFromBeforeRunnersKeepsItsVersion(t *testing.T) {
	v := Settings{Catalog: Catalog{
		Stores:  []SecretStore{{Name: "keys", Kind: "infisical", Config: map[string]string{"projectId": "p"}}},
		Secrets: []RequestSecret{{Name: "queue", Store: "keys", Key: "QUEUE", Hosts: []string{"app.example"}}},
	}}
	r := Request{
		Name: "jobs", Description: "Jobs", Method: "POST", URL: "https://app.example/{job}", Headers: map[string]string{"X-Key": "{{secret.queue}}"}, Body: `{"job":"{job}"}`,
		Args: map[string]Argument{"job": {Description: "Job", Pattern: ".+"}}, Answer: Answer{Fields: []AnswerField{{Name: "size", Path: "items.*.size"}}, Limit: 3}, Class: domain.ClassOperate, Ask: "policy",
	}
	const before = "9a54cf6bf22b749c0b842bf8f9a94b562e5fc39cc3f321ed3157c92c16654ab1"
	if got, err := v.hash(r, []string{"queue"}); err != nil || got != before {
		t.Fatal("every approval of it would end:", got, err)
	}
	args := map[string]string{"job": "a/b"}
	want := `POST https://app.example/a%2Fb
Header X-Key: [secret queue]
Send secret queue to app.example.
Body: {"job":"a/b"}
Return status and duration, size (items.*.size), up to 3 items.`
	if got, err := v.Preview(r, args); err != nil || got != want {
		t.Fatal(got, err)
	}
	r.Runner = "web-1"
	v.Secrets[0].Runners = []string{"web-1"}
	if got, err := v.hash(r, []string{"queue"}); err != nil || got == before {
		t.Fatal("the runner isn't part of the version", err)
	}
	if got, err := v.Preview(r, args); err != nil || got != strings.Replace(want, "\n", "\nSent from web-1.\n", 1) {
		t.Fatal(got, err)
	}
}

// A server from before runners, such as the other replica during an upgrade, doesn't see who should
// send a request and would send it itself. It looks a version up by the request's name, and sends
// nothing without one.
func TestAnOlderServerFindsNoVersionForARunner(t *testing.T) {
	db, _ := storetest.New(t)
	s := Service{DB: db}
	save := func(runner string) Settings {
		t.Helper()
		old, err := s.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Save(t.Context(), domain.System, old, Catalog{Requests: []Request{{Name: "jobs", Method: "GET", Class: "read", Description: "Jobs", URL: "http://app:8080/", Runner: runner}}}); err != nil {
			t.Fatal(err)
		}
		v, err := s.Load(t.Context())
		if err != nil || v.Version("jobs") == "" || len(v.Versions) != 1 {
			t.Fatal(v.Versions, err)
		}
		return v
	}
	here := save("")
	if here.Versions["jobs"] != here.Version("jobs") {
		t.Fatal("an older server can't send its own requests")
	}
	there := save("web-1")
	if there.Versions["jobs"] != "" || there.Version("jobs") == here.Version("jobs") {
		t.Fatal(there.Versions)
	}
	if again := save("web-1"); again.Version("jobs") != there.Version("jobs") {
		t.Fatal("saving it unchanged ended its approvals")
	}
	if back := save(""); back.Version("jobs") == here.Version("jobs") {
		t.Fatal("there and back kept its approvals")
	}
}

func TestSecretThroughARunner(t *testing.T) {
	db, _ := storetest.New(t)
	s := Service{DB: db}
	for _, tc := range []struct {
		runner  string
		runners []string
		host    string
		want    string
	}{
		{"web-1", []string{"db-1", "web-1"}, "app:8080", ""},
		{"", nil, "app:8080", ""},
		{"web-1", nil, "app:8080", "secret key isn't allowed on the runner web-1"},
		{"web-1", []string{"web-10", "db-1"}, "app:8080", "secret key isn't allowed on the runner web-1"},
		{"web-1", []string{"web-1"}, "app", "secret key isn't allowed on app:8080"},
		{"web 1", []string{"web-1"}, "app:8080", "exact runner name"},
	} {
		_, err := s.Save(t.Context(), domain.System, Settings{}, Catalog{
			Secrets:  []RequestSecret{{Name: "key", Hosts: []string{tc.host}, Runners: tc.runners}},
			Requests: []Request{{Name: "jobs", Method: "GET", Class: "read", Description: "Jobs", URL: "http://app:8080/", Runner: tc.runner, Headers: map[string]string{"X-Key": "{{secret.key}}"}}},
		})
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("from %q, allowed on %v and %s: %v", tc.runner, tc.runners, tc.host, err)
		}
	}
	_, err := s.Save(t.Context(), domain.System, Settings{}, Catalog{Requests: []Request{{Name: "jobs", Method: "GET", Class: "read", Description: "Jobs", URL: "http://[fe80::1%25eth0]/", Runner: "web-1"}}})
	if err == nil {
		t.Error("saved an address that no runner can list")
	}
}
