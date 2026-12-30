package ingest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/ingest/sources/healthchecks"
	"github.com/zackpollard/firstline/internal/ingest/sources/netdata"
	"github.com/zackpollard/firstline/internal/integration"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	kind, _, _ := strings.Cut(name, ".")
	body, err := os.ReadFile("sources/" + kind + "/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// jobID is the one in the fixtures of Healthchecks.
const jobID = "4ba44ddd-ef10-4208-a451-4a6a52a74fc1"

func TestFixtures(t *testing.T) {
	for _, tc := range []struct {
		file      string
		kind      domain.SourceKind
		key, name string
		state     domain.CheckState
		delay     time.Duration
	}{
		{"kuma.json", "kuma", "17", "Photos", domain.CheckFiring, 321 * time.Millisecond},
		{"kuma.form", "kuma", "17", "Photos", domain.CheckFiring, 321 * time.Millisecond},
		{"healthchecks.json", "healthchecks", id.Hash(jobID), "Nightly backup", domain.CheckFiring, 0},
		{"healthchecks.form", "healthchecks", id.Hash(jobID), "Nightly backup", domain.CheckOK, 10 * time.Second},
		{"netdata.json", "netdata", "atlas/system.ram/ram_available", "ram_available", domain.CheckFiring, 0},
		{"netdata.form", "netdata", "atlas/system.ram/ram_available", "ram_available", domain.CheckFiring, 0},
		{"webhook.json", "webhook", "backup", "Backup", domain.CheckFiring, 0},
	} {
		t.Run(tc.file, func(t *testing.T) {
			h := http.Header{}
			if tc.file == "kuma.form" {
				h.Set("Content-Type", "multipart/form-data; boundary=KumaForm")
			}
			signals, err := decode(fixture(t, tc.file), h, domain.Source{Kind: tc.kind})
			if err != nil || len(signals) != 1 {
				t.Fatalf("%v %v", signals, err)
			}
			s := signals[0]
			if s.ExternalKey != tc.key || s.Name != tc.name || s.State != tc.state || !s.OccurredAt.Equal(storetest.Start.Add(tc.delay)) || s.IdempotencyKey == "" {
				t.Fatal(s)
			}
			if strings.Contains(fmt.Sprint(s), jobID) || tc.kind == "healthchecks" && !strings.Contains(s.Payload, "status") {
				t.Error("the ID of a job opens its address, and this has it:", s)
			}
			if tc.kind != "kuma" && s.Labels["host"] != "atlas" {
				t.Fatal(s.Labels)
			}
			if tc.file == "netdata.form" && s.Impact != domain.ImpactDegraded {
				t.Fatal(s)
			}
		})
	}
}

func TestGroups(t *testing.T) {
	for _, kind := range []domain.SourceKind{"alertmanager", "grafana"} {
		body := fixture(t, string(kind)+".json")
		signals, err := decode(body, nil, domain.Source{Kind: kind})
		if err != nil || len(signals) != 2 {
			t.Fatalf("%v %v", signals, err)
		}
		a, b := signals[0], signals[1]
		if a.State != domain.CheckFiring || a.Impact != domain.ImpactDegraded || !strings.HasSuffix(a.Summary, " (started 2026-12-20T12:00:00Z)") || !a.OccurredAt.IsZero() || a.IdempotencyKey != "" || a.Name == b.Name || !strings.Contains(a.Name, a.Labels["instance"]) || !strings.HasPrefix(a.Name, a.Labels["alertname"]) {
			t.Fatal(a)
		}
		if a.ExternalKey == b.ExternalKey || b.State != domain.CheckOK || !b.OccurredAt.IsZero() || b.IdempotencyKey != "" {
			t.Fatal(b)
		}
		if kind == "grafana" && !strings.Contains(a.URL, "viewPanel") {
			t.Fatal(a.URL)
		}
	}
}

func TestKumaAndNetdataStates(t *testing.T) {
	for status, state := range map[string]domain.CheckState{"0": domain.CheckFiring, "1": domain.CheckOK, "2": "", "3": domain.CheckOK} {
		signals, err := decode([]byte(`{"monitor":{"id":2},"heartbeat":{"status":`+status+`}}`), nil, domain.Source{Kind: "kuma"})
		if err != nil || state == "" && len(signals) != 0 || state != "" && (len(signals) != 1 || signals[0].State != state) {
			t.Fatal(status, signals, err)
		}
	}
	for body, n := range map[string]int{`{"heartbeat":null,"monitor":null,"msg":"test"}`: 1, `{"heartbeat":null,"monitor":{"id":17},"msg":"certificate expiry"}`: 0} {
		signals, err := decode([]byte(body), nil, domain.Source{Kind: "kuma"})
		if err != nil || len(signals) != n || n == 1 && !signals[0].Heartbeat {
			t.Fatal(signals, err)
		}
	}
	for status, state := range map[string]domain.CheckState{"CRITICAL": domain.CheckFiring, "WARNING": domain.CheckFiring, "REMOVED": domain.CheckUnknown, "UNDEFINED": domain.CheckUnknown, "CLEAR": domain.CheckOK} {
		signals, err := decode([]byte(`{"alarm_id":44,"status":"`+status+`"}`), nil, domain.Source{Kind: "netdata"})
		if err != nil || len(signals) != 1 || signals[0].ExternalKey != "44" || signals[0].State != state || (signals[0].Impact == domain.ImpactDegraded) != (status == "WARNING") {
			t.Fatal(signals, err)
		}
	}
}

func TestMappedBatch(t *testing.T) {
	src := domain.Source{Kind: "webhook", Config: json.RawMessage(`{"arrayPath":"data.alerts","key":"node.id","name":"node.name","state":"node.state","summary":"extra.summary","url":"extra.url","time":"extra.time","labels":"extra.tags","firing":["BAD"],"ok":["fine"]}`)}
	event := `{"node":{"id":9007199254740993,"name":"Host","state":"bad"},"extra":{"summary":"Broken","url":"https://host","time":1797768000000,"tags":{"count":12}}}`
	body := `{"data":{"alerts":[` + event + "," + event + "," + strings.Replace(event, "bad", "fine", 1) + `]}}`
	signals, err := decode([]byte(body), nil, src)
	if err != nil || len(signals) != 2 {
		t.Fatal(err, signals)
	}
	a, b := signals[0], signals[1]
	if a.ExternalKey != "9007199254740993" || a.Name != "Host" || a.Labels["count"] != "12" || a.Summary != "Broken" || a.URL != "https://host" || !a.OccurredAt.Equal(storetest.Start) || a.State != domain.CheckFiring || b.State != domain.CheckOK || a.IdempotencyKey == b.IdempotencyKey {
		t.Fatal(signals)
	}
	for _, body := range []string{`{}`, `{"data":{"alerts":42}}`, strings.Replace(body, "fine", "invalid", 1), strings.Replace(body, "1797768000000", "{}", 1)} {
		if _, err := decode([]byte(body), nil, src); err == nil {
			t.Error("accepted invalid batch", body)
		}
	}
}

func TestBadPayload(t *testing.T) {
	for kind, body := range map[domain.SourceKind]string{
		"kuma":         `{"heartbeat":{},"monitor":{"id":42}}`,
		"netdata":      `{"status":"CLEAR"}`,
		"healthchecks": "code=abc&status=other",
		"grafana":      `{"alerts":[{"fingerprint":"a","status":"wrong"}]}`,
		"alertmanager": `{"alerts":[{"status":"resolved"}]}`,
		"webhook":      `{"key":"x","status":"ok","labels":[]}`,
	} {
		for _, invalid := range []string{"", "{", body} {
			if _, err := decode([]byte(invalid), nil, domain.Source{Kind: kind}); err == nil {
				t.Error(kind, invalid)
			}
		}
	}
}

func TestBatchPreservesUntimedTransitions(t *testing.T) {
	src := domain.Source{Kind: "webhook", Config: json.RawMessage(`{"arrayPath":"events"}`)}
	signals, err := decode([]byte(`{"events":[{"key":"a","status":"down"},{"key":"a","status":"down"},{"key":"a","status":"up"},{"key":"a","status":"down"}]}`), nil, src)
	if err != nil || len(signals) != 3 || signals[2].State != domain.CheckFiring {
		t.Fatal(signals, err)
	}
}

// The test buttons of these tools send a failure that nothing ever takes back.
func TestTestNotifications(t *testing.T) {
	for _, tc := range []struct {
		kind domain.SourceKind
		body string
		real bool
	}{
		{"kuma", `{"heartbeat":null,"monitor":null,"msg":"My Webhook Testing"}`, false},
		{"healthchecks", `{"code":"0c8983c9-9d73-446f-adb5-0641fdacc9d4","name":"TEST","slug":"","status":"down","now":"2026-12-20T12:00:00+00:00","tags":""}`, false},
		{"healthchecks", `{"code":"0c8983c9-9d73-446f-adb5-0641fdacc9d4","name":"TEST","slug":"test","status":"down","now":"2026-12-20T12:00:00+00:00","tags":""}`, true},
		{"healthchecks", `{"code":"0c8983c9-9d73-446f-adb5-0641fdacc9d4","name":"TEST","status":"down"}`, true},
		{"grafana", `{"alerts":[{"status":"firing","labels":{"alertname":"TestAlert","instance":"Grafana"},"annotations":{"summary":"Notification test"},"startsAt":"2026-12-20T12:00:00Z","endsAt":"0001-01-01T00:00:00Z","fingerprint":"57c6d9296de2ad39"}]}`, false},
		{"grafana", `{"alerts":[{"status":"firing","labels":{"alertname":"TestAlert","instance":"Grafana","team":"a"},"fingerprint":"57c6d9296de2ad39"}]}`, true},
		{"alertmanager", `{"alerts":[{"status":"firing","labels":{"alertname":"TestAlert","instance":"Grafana"},"fingerprint":"57c6d9296de2ad39"}]}`, true},
	} {
		signals, err := decode([]byte(tc.body), nil, domain.Source{Kind: tc.kind})
		if err != nil || len(signals) != 1 || signals[0].Heartbeat == tc.real {
			t.Errorf("%s %s: %+v %v", tc.kind, tc.body, signals, err)
		}
	}
}

// Healthchecks puts values into a body as they are, apart from $NAME_JSON. In a URL it
// encodes them.
func TestHealthchecksTemplate(t *testing.T) {
	name := `Anna's "offsite" backup, 50% & rising`
	quoted, err := json.Marshal(name)
	must(t, err)
	body := strings.NewReplacer("$NAME_JSON", string(quoted), "$NAME", name, "$CODE", "4ba44ddd", "$SLUG", "offsite", "$STATUS", "down",
		"$NOW", "2026-12-20T12:00:00+00:00", "$TAGS", "production host=atlas").Replace(healthchecks.Body)
	signals, err := decode([]byte(body), nil, domain.Source{Kind: "healthchecks"})
	if err != nil || len(signals) != 1 || signals[0].Name != name || signals[0].Labels["host"] != "atlas" || !signals[0].OccurredAt.Equal(storetest.Start) {
		t.Fatal(body, signals, err)
	}
}

// Without a name, a check would be called what it goes by.
func TestJobsWithoutAName(t *testing.T) {
	for code, want := range map[string]domain.Signal{
		jobID:     {ExternalKey: id.Hash(jobID), Name: "Job without a name (" + id.Hash(jobID)[:8] + ")"},
		"nightly": {ExternalKey: "nightly"}, // from a script
	} {
		for _, name := range []string{"", code} {
			signals, err := decode([]byte(`{"code":"`+code+`","name":"`+name+`","status":"down"}`), nil, domain.Source{Kind: "healthchecks"})
			if err != nil || len(signals) != 1 || signals[0].ExternalKey != want.ExternalKey || signals[0].Name != cmp.Or(want.Name, name) {
				t.Error(signals, err)
			}
		}
	}
}

// Operators paste from the README, so it has to show what the code was tested with.
func TestReadmeShowsTheTemplates(t *testing.T) {
	raw, err := os.ReadFile("README.md")
	must(t, err)
	for _, want := range []string{healthchecks.Body, strings.Replace(netdata.Sender, "{{address|shell}}", "'https://firstline.example/ingest/TOKEN'", 1)} {
		if !strings.Contains(string(raw), "\n"+want+"\n```") {
			t.Errorf("the README lacks:\n%s", want)
		}
	}
	_, example, _ := strings.Cut(string(raw), "source configuration like this")
	_, example, _ = strings.Cut(example, "```json\n")
	config, _, _ := strings.Cut(example, "```")
	src := domain.Source{Name: "batch", Kind: "webhook", Config: json.RawMessage(config)}
	must(t, validateSource(src))
	signals, err := decode([]byte(`{"data":{"alerts":[{"result":"timeout","target":{"id":7,"title":"Backup","labels":{"host":"atlas"}},"details":{"message":"Too slow","link":"https://jobs.example.org/7","at":1797768000}}]}}`), nil, src)
	if err != nil || len(signals) != 1 || signals[0].Name != "Backup" || signals[0].Summary != "Too slow" || signals[0].URL == "" || signals[0].Labels["host"] != "atlas" || !signals[0].OccurredAt.Equal(storetest.Start) {
		t.Fatal(signals, err)
	}
}

// The script is sourced by Netdata's alarm-notify.sh, which then calls the function once.
func TestNetdataSender(t *testing.T) {
	for _, tool := range []string{"bash", "curl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	var got []domain.Signal
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls++; calls == 1 {
			w.WriteHeader(http.StatusServiceUnavailable) // Firstline is restarting
			return
		}
		body, err := io.ReadAll(r.Body)
		if err == nil {
			got, err = decode(body, r.Header, domain.Source{Kind: "netdata"})
		}
		if err != nil || r.URL.Path != "/ingest/TOKEN" {
			t.Error(r.URL, err)
		}
	}))
	defer server.Close()
	script := strings.Replace(netdata.Sender, "{{address|shell}}", "'"+server.URL+"/ingest/TOKEN'", 1) + `
host=atlas chart=disk_space._ name=disk_space_usage status=CRITICAL when=1797768000 alarm_id=12
info='Total space utilization of disk / & "more" 98%' goto_url='https://registry.my-netdata.io/registry-alert-redirect.html?a=1&b=2'
[ "$SEND_CUSTOM" = YES ] && custom_sender "$DEFAULT_RECIPIENT_CUSTOM"`
	if out, err := exec.CommandContext(t.Context(), "bash", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(got) != 1 || got[0].ExternalKey != "atlas/disk_space._/disk_space_usage" || got[0].State != domain.CheckFiring || !strings.Contains(got[0].Summary, `/ & "more" 98%`) || !strings.HasSuffix(got[0].URL, "a=1&b=2") || !got[0].OccurredAt.Equal(storetest.Start) {
		t.Fatalf("%+v", got)
	}
}

// Kuma fills in https:// for monitors that have no address of their own.
func TestKumaPlaceholderURL(t *testing.T) {
	signals, err := decode([]byte(`{"monitor":{"id":2,"name":"NAS ping","type":"ping","hostname":"nas","url":"https://"},"heartbeat":{"status":0}}`), nil, domain.Source{Kind: "kuma"})
	if err != nil || signals[0].URL != "" {
		t.Fatal(signals, err)
	}
}

// kube-prometheus ships a Watchdog alert that always fires, to show that alerting works.
func TestSeverityNoneHasNoImpact(t *testing.T) {
	signals, err := decode([]byte(`{"alerts":[{"status":"firing","labels":{"alertname":"Watchdog","severity":"none"},"fingerprint":"a"}]}`), nil, domain.Source{Kind: "alertmanager"})
	if err != nil || signals[0].Impact != domain.ImpactNone {
		t.Fatal(signals, err)
	}
}

func TestWebhookErrorsNameThePath(t *testing.T) {
	src := domain.Source{Kind: "webhook", Config: json.RawMessage(`{"key":"node.id","state":"node.state"}`)}
	for body, path := range map[string]string{`{"node":{"state":"down"}}`: "node.id", `{"node":{"id":"a","state":"pending"}}`: "node.state"} {
		if _, err := decode([]byte(body), nil, src); err == nil || !strings.Contains(err.Error(), path) {
			t.Error(err)
		}
	}
}

func decode(body []byte, h http.Header, src domain.Source) ([]domain.Signal, error) {
	return decodeRequest(context.Background(), body, h, src)
}

func TestMessagesAreChecked(t *testing.T) {
	src := domain.Source{Kind: "webhook"}
	good := fixture(t, "webhook.json")
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancel()
	if _, err := decodeRequest(ctx, good, nil, src); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
	for name, bad := range map[string][]byte{"a null byte": append([]byte{0}, good...), "too long": append(make([]byte, maxBody), good...), "not text": {0xff}} {
		if _, err := decode(bad, nil, src); err == nil {
			t.Error("accepted", name)
		}
	}
	src.Kind = "gone"
	if _, err := decode(good, nil, src); err == nil || err.Error() != `this version of Firstline has no alert source called "gone"` {
		t.Error(err)
	}
}

// A parser mustn't get at headers it didn't ask for, at the body that's kept or at anything that
// came along with the context. What it says about a message ends up in the log.
func TestParsersSeeOnlyTheMessage(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(t.Context(), key{}, "private-value")
	body := []byte(" ring ")
	var got sources.Request
	fail := errors.New("no such bell: private-value")
	d := sources.Definition{Headers: []string{"X-Bell"}, Parse: func(ctx context.Context, r sources.Request) ([]sources.Signal, error) {
		if ctx.Value(key{}) != nil {
			t.Error("the parser got what's in the context")
		}
		got = r
		got.Body[0] = 'R'
		return nil, fail
	}}
	header := http.Header{"X-Bell": {"1"}, "Authorization": {"Bearer private-value"}, "Cookie": {"private-value"}}
	_, err := parse(ctx, d, body, header, nil)
	if string(got.Body) != "Ring" || string(body) != " ring " || len(got.Header) != 1 || got.Header.Get("X-Bell") != "1" {
		t.Error(string(got.Body), string(body), got.Header)
	}
	if err == nil || err.Error() != "body: this kind of source couldn't read the message" {
		t.Error(err)
	}
	fail = integration.Invalid("body", "expected ring, with Authorization: Bearer %s", "c2VjcmV0LXZhbHVlLTEyMzQ1Njc4OTA")
	if _, err = parse(ctx, d, body, header, nil); err == nil || !strings.HasPrefix(err.Error(), "body: expected ring") || strings.Contains(err.Error(), "c2VjcmV0") {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := parse(ctx, d, body, header, nil); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}
