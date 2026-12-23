package healthchecks

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/monitor/importers"
)

const uuid = "31365bce-8da9-4729-8ff3-aaa71d56b712"

// one is a check the way the API's documentation has it, with some of it changed.
func one(changes string) string {
	return `{"name":"Backup","slug":"backup","tags":"host=atlas nightly","desc":"","grace":600,"n_pings":1,"status":"up","started":false,
		"last_ping":"2026-12-20T13:01:22+00:00","next_ping":"2026-12-21T13:01:22+00:00","manual_resume":false,"methods":"","subject":"","subject_fail":"",
		"start_kw":"","success_kw":"","failure_kw":"","filter_subject":false,"filter_body":false,"filter_http_body":false,"filter_default_fail":false,
		"badge_url":"https://hc.example/b/2/c.svg","uuid":"` + uuid + `","ping_url":"https://hc.example/ping/` + uuid + `",
		"update_url":"https://hc.example/api/v1/checks/` + uuid + `","channels":"","timeout":86400` + changes + `}`
}

func ask(t *testing.T, answer http.HandlerFunc, path string) ([]importers.Proposal, error) {
	t.Helper()
	server := httptest.NewServer(answer)
	defer server.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return read(t.Context(), importers.Request{
		Runtime:  integration.NewRuntime(client, clock.System, nil),
		Settings: map[string]string{"address": server.URL + path, "key": "private-value"},
	})
}

func give(text string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/hc/api/v1/checks/" || r.Header.Get("X-Api-Key") != "private-value" {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		fmt.Fprint(w, text)
	}
}

func TestChecks(t *testing.T) {
	backup := importers.Monitor{Kind: importers.Heartbeat, Name: "Backup", Slug: "backup", IntervalSeconds: 86400, FailuresToFire: 1, Enabled: true, Config: importers.Config{HeartbeatGrace: 600}}
	with := func(change func(*importers.Monitor)) importers.Monitor {
		m := backup
		change(&m)
		return m
	}
	unnamed := sources.ByHash(sources.Signal{ExternalKey: uuid}, nil).Name
	scheduled := `,"timeout":0,"schedule":"30 3 * * MON-FRI","tz":"Europe/London"`
	for _, tc := range []struct {
		name, changes string
		want          importers.Monitor
		changed       []string // how each begins
	}{
		{"every day", "", backup, nil},
		{"a schedule", scheduled, with(func(m *importers.Monitor) {
			m.IntervalSeconds, m.Config.Schedule, m.Config.Timezone = 0, "30 3 * * MON-FRI", "Europe/London"
		}), nil},
		{"without a name", `,"name":""`, with(func(m *importers.Monitor) { m.Name = unnamed }), nil},
		{"without a name and a slug", `,"name":"","slug":""`, with(func(m *importers.Monitor) { m.Name, m.Slug = unnamed, "" }), nil},
		{"paused", `,"status":"paused"`, with(func(m *importers.Monitor) { m.Enabled = false }), []string{"It's paused there"}},
		{"down", `,"status":"down"`, backup, nil},
		{"particular", `,"methods":"POST","filter_http_body":true,"failure_kw":"ERROR"`, backup, []string{"There, only a POST", "There, words in what the job sends"}},
		{"by email", `,"filter_subject":true,"subject":"SUCCESS"`, backup, []string{"It reads reports from emails"}},
		{"by email in an older version", `,"subject":"SUCCESS"`, backup, []string{"It reads reports from emails"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ask(t, give(`{"checks":[`+one(tc.changes)+`]}`), "/hc/")
			if err != nil || len(got) != 1 {
				t.Fatal(got, err)
			}
			if got[0].Key != uuid || got[0].Address != uuid || got[0].Refused != "" || !reflect.DeepEqual(got[0].Monitor, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got[0], tc.want)
			}
			if want := map[string]string{"tags": "host=atlas nightly", "host": "atlas"}; !reflect.DeepEqual(got[0].Labels, want) {
				t.Error(got[0].Labels)
			}
			if len(got[0].Changed) != len(tc.changed) {
				t.Fatalf("%q", got[0].Changed)
			}
			for i, begin := range tc.changed {
				if !strings.HasPrefix(got[0].Changed[i], begin) {
					t.Errorf("%q", got[0].Changed[i])
				}
			}
		})
	}
	for changes, want := range map[string]string{
		`,"timeout":7776000`:                               "longer than 31 days",
		`,"schedule":"*-*-* 03:00:00","tz":"UTC"`:          "systemd",
		`,"schedule":"Mon *-*-* 03:00\nFri 18:00","tz":""`: "systemd",
	} {
		got, err := ask(t, give(`{"checks":[`+one(changes)+`]}`), "/hc")
		if err != nil || len(got) != 1 || !strings.Contains(got[0].Refused, want) {
			t.Error(want, got, err)
		}
	}
	if got, err := ask(t, give(`{"checks":[]}`), "/hc"); err != nil || len(got) != 0 {
		t.Error(got, err)
	}
}

func TestAnswers(t *testing.T) {
	status := func(code int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Location", "https://hc.example/")
			w.WriteHeader(code)
		}
	}
	readOnly := strings.NewReplacer(`"uuid":"`+uuid+`","ping_url":"https://hc.example/ping/`+uuid+`"`, `"unique_key":"a6c7b0a8a66bed0df66abfdab3c77736861703ee"`).Replace(one(""))
	for want, answer := range map[string]http.HandlerFunc{
		"key: can only read":                              give(`{"checks":[` + readOnly + `]}`),
		"key: Healthchecks doesn't accept it":             status(401),
		"address: leads to another address":               status(301),
		"address: answered with status 404":               status(404),
		"address: gave an answer that isn't a list":       give(`<html>`),
		"address: gave an answer that isn't a list of c":  give(`{"error":"private-value"}`),
		"address: didn't finish its answer":               give(`{"checks":[`),
		"address: didn't finish its answer ":              give(`{"checks":[` + one("")[:200]),
		"address: gave an answer that isn't a list of ch": give(`{"checks":"private-value"}`),
	} {
		_, err := ask(t, answer, "/hc")
		if err == nil || !strings.HasPrefix(err.Error(), strings.TrimSpace(want)) || strings.Contains(err.Error(), "private-value") {
			t.Errorf("want %s: %v", want, err)
		}
	}
}

// An answer can come from anybody, and a short one can stand for far more.
func TestAnswersWithoutAnEnd(t *testing.T) {
	forever := func(begin, more string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, begin)
			for {
				if _, err := fmt.Fprint(w, strings.Repeat(more, 1000)); err != nil {
					return
				}
			}
		}
	}
	for name, answer := range map[string]http.HandlerFunc{
		"checks":         forever(`{"checks":[{}`, `,{}`),
		"a name":         forever(`{"checks":[{"name":"`, "long "),
		"something else": forever(`{"other":[1`, `,1`),
		"one too many":   give(`{"checks":[{}` + strings.Repeat(",{}", importers.MostEntries) + `]}`),
	} {
		if _, err := ask(t, answer, "/hc"); err == nil || !strings.HasPrefix(err.Error(), "address: has more than 2000 checks, or far too much text") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if list, err := ask(t, give(`{"next":null,"checks":[{}`+strings.Repeat(",{}", importers.MostEntries-1)+`]}`), "/hc"); err != nil || len(list) != importers.MostEntries {
		t.Error(len(list), err)
	}
}
