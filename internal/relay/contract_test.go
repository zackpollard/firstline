package relay

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/paging/channels/webpush/pushtest"
)

// The iPhone app tests against the same file, so what's checked here is that the relay keeps to it.
func TestContract(t *testing.T) {
	raw, err := os.ReadFile("../../apps/contract/relay.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Answers []struct {
			Name, Request string
			Sends         json.RawMessage
			Status        int
			Body          map[string]any
		}
		Notifications []struct {
			Name, Private, Auth string
			Critical            bool
			Payload             json.RawMessage
			Text                *string
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	for _, tc := range file.Answers {
		if strings.HasPrefix(tc.Name, "not from ") {
			continue
		}
		r := start(t, nil)
		if tc.Status == http.StatusTooManyRequests {
			for r.relay.asked.Allow(r.clk.Now(), r.relay.client(httptest.NewRequest("GET", "/", nil)), registrations) { //nolint:revive // only counts
			}
		}
		got := r.register(string(tc.Sends), tc.Status)
		if address, _ := got["endpoint"].(string); address != "" {
			if !strings.HasPrefix(address, origin+"/p/v1.") {
				t.Error(tc.Name, address)
			}
			got["endpoint"] = tc.Body["endpoint"]
		}
		if !reflect.DeepEqual(got, tc.Body) {
			t.Errorf("%s: %v", tc.Name, got)
		}
	}
	for _, tc := range file.Notifications {
		var payload aps
		var want, made any
		if json.Unmarshal(tc.Payload, &payload) != nil || json.Unmarshal(tc.Payload, &want) != nil {
			t.Fatal(tc.Name)
		}
		sealed, err := base64.RawURLEncoding.DecodeString(payload.Firstline.Sealed)
		if err != nil {
			t.Fatal(tc.Name, err)
		}
		if json.Unmarshal(wrap(sealed, tc.Critical), &made) != nil || !reflect.DeepEqual(made, want) {
			t.Error("the relay sends something else to Apple for", tc.Name)
		}
		p, err := pushtest.With(tc.Private, tc.Auth)
		if err != nil {
			t.Fatal(tc.Name, err)
		}
		text, err := p.Open(sealed)
		if (err == nil) != (tc.Text != nil) || err == nil && string(text) != *tc.Text {
			t.Errorf("%s: %s %v", tc.Name, text, err)
		}
	}
}
