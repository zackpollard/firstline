package ingest

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestFixtures(t *testing.T) {
	for _, tc := range []struct {
		file      string
		kind      domain.SourceKind
		key, name string
		state     domain.CheckState
		delay     time.Duration
	}{
		{"kuma.json", domain.SourceKuma, "17", "Photos", domain.CheckFiring, 321 * time.Millisecond},
		{"kuma.form", domain.SourceKuma, "17", "Photos", domain.CheckFiring, 321 * time.Millisecond},
		{"healthchecks.json", domain.SourceHealthchecks, "4ba44ddd-ef10-4208-a451-4a6a52a74fc1", "Nightly backup", domain.CheckFiring, 0},
		{"healthchecks.form", domain.SourceHealthchecks, "4ba44ddd-ef10-4208-a451-4a6a52a74fc1", "Nightly backup", domain.CheckOK, 10 * time.Second},
		{"netdata.json", domain.SourceNetdata, "atlas/system.ram/ram_available", "ram_available", domain.CheckFiring, 0},
		{"netdata.form", domain.SourceNetdata, "atlas/system.ram/ram_available", "ram_available", domain.CheckFiring, 0},
		{"webhook.json", domain.SourceWebhook, "backup", "Backup", domain.CheckFiring, 0},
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
			if tc.kind != domain.SourceKuma && s.Labels["host"] != "atlas" {
				t.Fatal(s.Labels)
			}
			if tc.file == "netdata.form" && s.Impact != domain.ImpactDegraded {
				t.Fatal(s)
			}
		})
	}
}

func TestGroups(t *testing.T) {
	for _, kind := range []domain.SourceKind{domain.SourceAlertmanager, domain.SourceGrafana} {
		body := fixture(t, string(kind)+".json")
		signals, err := decode(body, nil, domain.Source{Kind: kind})
		if err != nil || len(signals) != 2 {
			t.Fatalf("%v %v", signals, err)
		}
		a, b := signals[0], signals[1]
		if a.State != domain.CheckFiring || a.Impact != domain.ImpactDegraded || a.Summary == "" || !a.OccurredAt.Equal(storetest.Start) || a.Name == b.Name || !strings.Contains(a.Name, a.Labels["instance"]) || !strings.HasPrefix(a.Name, a.Labels["alertname"]) {
			t.Fatal(a)
		}
		if a.ExternalKey == b.ExternalKey || b.State != domain.CheckOK || !b.OccurredAt.Equal(storetest.Start.Add(123*time.Second)) {
			t.Fatal(b)
		}
		if kind == domain.SourceGrafana && !strings.Contains(a.URL, "viewPanel") {
			t.Fatal(a.URL)
		}
	}
}

func TestKumaAndNetdataStates(t *testing.T) {
	for status, state := range map[string]domain.CheckState{"0": domain.CheckFiring, "1": domain.CheckOK, "2": "", "3": domain.CheckOK} {
		signals, err := decode([]byte(`{"monitor":{"id":2},"heartbeat":{"status":`+status+`}}`), nil, domain.Source{Kind: domain.SourceKuma})
		if err != nil || state == "" && len(signals) != 0 || state != "" && (len(signals) != 1 || signals[0].State != state) {
			t.Fatal(status, signals, err)
		}
	}
	for body, n := range map[string]int{`{"heartbeat":null,"monitor":null,"msg":"test"}`: 1, `{"heartbeat":null,"monitor":{"id":17},"msg":"certificate expiry"}`: 0} {
		signals, err := decode([]byte(body), nil, domain.Source{Kind: domain.SourceKuma})
		if err != nil || len(signals) != n || n == 1 && !signals[0].Heartbeat {
			t.Fatal(signals, err)
		}
	}
	for status, state := range map[string]domain.CheckState{"CRITICAL": domain.CheckFiring, "WARNING": domain.CheckFiring, "REMOVED": domain.CheckUnknown, "UNDEFINED": domain.CheckUnknown, "CLEAR": domain.CheckOK} {
		signals, err := decode([]byte(`{"alarm_id":44,"status":"`+status+`"}`), nil, domain.Source{Kind: domain.SourceNetdata})
		if err != nil || len(signals) != 1 || signals[0].ExternalKey != "44" || signals[0].State != state || (signals[0].Impact == domain.ImpactDegraded) != (status == "WARNING") {
			t.Fatal(signals, err)
		}
	}
}

func TestMappedBatch(t *testing.T) {
	src := domain.Source{Kind: domain.SourceWebhook, Config: json.RawMessage(`{"arrayPath":"data.alerts","key":"node.id","name":"node.name","state":"node.state","summary":"extra.summary","url":"extra.url","time":"extra.time","labels":"extra.tags","firing":["BAD"],"ok":["fine"]}`)}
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
		domain.SourceKuma:         `{"heartbeat":{},"monitor":{"id":42}}`,
		domain.SourceNetdata:      `{"status":"CLEAR"}`,
		domain.SourceHealthchecks: "code=abc&status=other",
		domain.SourceGrafana:      `{"alerts":[{"fingerprint":"a","status":"wrong"}]}`,
		domain.SourceAlertmanager: `{"alerts":[{"status":"resolved"}]}`,
		domain.SourceWebhook:      `{"key":"x","status":"ok","labels":[]}`,
	} {
		for _, invalid := range []string{"", "{", body} {
			if _, err := decode([]byte(invalid), nil, domain.Source{Kind: kind}); err == nil {
				t.Error(kind, invalid)
			}
		}
	}
}

func TestBatchPreservesUntimedTransitions(t *testing.T) {
	src := domain.Source{Kind: domain.SourceWebhook, Config: json.RawMessage(`{"arrayPath":"events"}`)}
	signals, err := decode([]byte(`{"events":[{"key":"a","status":"down"},{"key":"a","status":"down"},{"key":"a","status":"up"},{"key":"a","status":"down"}]}`), nil, src)
	if err != nil || len(signals) != 3 || signals[2].State != domain.CheckFiring {
		t.Fatal(signals, err)
	}
}
