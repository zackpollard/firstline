package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// The console sends the whole catalog back, so an edit mustn't touch what it isn't about.
func TestRequestsGoRoundUnchanged(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		box, _ := secretbox.New(strings.Repeat("x", 32))
		c.Requests = &requests.Service{DB: db, Box: box}
		const body = `{ "account": 9007199254740993, "name": "a&b" }`
		_, err := c.Requests.Save(t.Context(), domain.System, requests.Settings{}, requests.Catalog{
			Requests: []requests.Request{{Name: "ours", Description: "Read", Method: "POST", URL: "https://app.example/", Class: "read", Body: body}},
			Managed:  map[string]bool{"request/ours": true},
		})
		must(t, err)
		const root = "/requests"
		c.request(t, domain.RoleResponder, "GET", root, "", 403, nil)
		var raw json.RawMessage
		tag := c.requestVersion(t, domain.RoleAdmin, "GET", root, "", "", 200, &raw)
		// Any JSON reader may write the same text with other escapes.
		sent := strings.Replace(string(raw), `\u0026`, "&", 1)
		sent = strings.Replace(sent, `"secrets":[]`, `"secrets":[{"name":"spare","hosts":[]}]`, 1)
		if sent == string(raw) {
			t.Fatal(sent)
		}
		var saved requests.Catalog
		c.requestVersion(t, domain.RoleAdmin, "PUT", root, tag, sent, 200, &raw)
		must(t, json.Unmarshal(raw, &saved))
		if saved.Requests[0].Body != body || len(saved.Secrets) != 1 {
			t.Fatal(saved)
		}
		c.requestVersion(t, domain.RoleAdmin, "PUT", root, "*", strings.Replace(sent, "740993", "740994", 1), 409, nil)
		c.requestVersion(t, domain.RoleAdmin, "PUT", root, tag, sent, 409, nil)
	})
}
