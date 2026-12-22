package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
)

// A job of Healthchecks goes on reporting to the end of its address.
func TestMovingInFromHealthchecks(t *testing.T) {
	const uuid = "31365bce-8da9-4729-8ff3-aaa71d56b712"
	servers(t, func(s *server) {
		healthchecks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Api-Key") != "a-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"checks":[{"name":"Backup","slug":"backup","tags":"","grace":600,"status":"up","ping_url":"https://hc.example/ping/%s","timeout":86400}]}`, uuid)
		}))
		defer healthchecks.Close()
		settings := map[string]string{"address": healthchecks.URL, "key": "wrong-key"}
		w := s.call("POST", "/api/v1/monitor-imports/healthchecks", map[string]any{"settings": settings}, nil)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"body.settings.key"`) || strings.Contains(w.Body.String(), "wrong-key") {
			s.t.Fatal(w.Code, w.Body)
		}
		settings["key"] = "a-key"
		var found []core.Proposal
		s.call("POST", "/api/v1/monitor-imports/healthchecks", map[string]any{"settings": settings}, &found)
		var made []core.ImportedMonitor
		s.call("POST", "/api/v1/monitors/import", map[string]any{"kind": "healthchecks", "monitors": []any{found[0].Monitor}}, &made)
		if want := s.app.cfg.PublicURL.String() + "/ping/" + uuid; made[0].URL != want {
			s.t.Errorf("%+v", made)
		}
		if w := s.call("GET", "/ping/"+uuid, nil, nil); w.Code != http.StatusOK {
			s.t.Error(w.Code, w.Body)
		}
		var list []core.Comparison
		s.call("GET", "/api/v1/monitors/comparing", nil, &list)
		if len(list) != 1 || list[0].NoReport || list[0].State != "ok" {
			s.t.Errorf("%+v", list)
		}
		var file struct{ Text string }
		s.call("GET", "/api/v1/monitors/config?id="+made[0].Monitor.ID, nil, &file)
		if !strings.Contains(file.Text, "    slug: backup\n") || strings.Contains(file.Text, uuid) {
			s.t.Error(file.Text)
		}
	})
}

// A crash can leave a file behind that has passwords in it.
func TestAnUploadDoesNotOutliveARestart(t *testing.T) {
	cfg := configure(t, nil)
	left := filepath.Join(cfg.DataDir, "monitor-import-123")
	must(t, os.WriteFile(left, []byte("private"), 0o600))
	a, err := New(t.Context(), cfg, quiet)
	must(t, err)
	defer a.Close()
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Error("it's still there:", err)
	}
}
