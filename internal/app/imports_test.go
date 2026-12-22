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

// A job of Healthchecks goes on reporting to the end of its address, which nobody can look up here.
// It opens that address, also for those who may only look.
func TestMovingInFromHealthchecks(t *testing.T) {
	const uuid, unnamed = "31365bce-8da9-4729-8ff3-aaa71d56b712", "4ba44ddd-ef10-4208-a451-4a6a52a74fc1"
	servers(t, func(s *server) {
		var source struct{ URL string }
		s.call("POST", "/api/v1/sources", map[string]any{"kind": "healthchecks", "name": "Jobs"}, &source)
		for code, name := range map[string]string{uuid: "Backup", unnamed: ""} {
			w := s.as(caller{}, "POST", strings.TrimPrefix(source.URL, s.app.cfg.PublicURL.String()), fmt.Sprintf(`{"code":%q,"name":%q,"slug":"","status":"down","now":"2026-12-20T12:00:00+00:00","tags":""}`, code, name))
			if w.Code != http.StatusAccepted {
				s.t.Fatal(w.Code, w.Body)
			}
		}
		healthchecks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Api-Key") != "a-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			fmt.Fprintf(w, `{"checks":[{"name":"Backup","slug":"backup","tags":"","grace":600,"status":"up","ping_url":"https://hc.example/ping/%s","timeout":86400},
				{"name":"","slug":"","tags":"","grace":600,"status":"down","ping_url":"https://hc.example/ping/%s","timeout":86400}]}`, uuid, unnamed)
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
		s.call("POST", "/api/v1/monitors/import", map[string]any{"kind": "healthchecks", "monitors": []any{found[0].Monitor, found[1].Monitor}}, &made)
		if want := s.app.cfg.PublicURL.String() + "/ping/" + uuid; made[0].URL != want {
			s.t.Errorf("%+v", made)
		}
		if w := s.call("GET", "/ping/"+uuid, nil, nil); w.Code != http.StatusOK {
			s.t.Error(w.Code, w.Body)
		}
		var list []core.Comparison
		s.call("GET", "/api/v1/monitors/comparing", nil, &list)
		if len(list) != 2 || list[0].NoReport || list[0].State != "ok" || list[0].Other == nil || list[0].Other.Name != "Backup" || list[1].Other == nil || !strings.HasPrefix(list[1].Other.Name, "Job without a name (") {
			s.t.Errorf("%+v", list)
		}
		var file struct{ Text string }
		s.call("GET", "/api/v1/monitors/config?id="+made[0].Monitor.ID, nil, &file)
		if !strings.Contains(file.Text, "    slug: backup\n") || strings.Contains(file.Text, uuid) {
			s.t.Error(file.Text)
		}
		for table, rows := range s.dump() {
			if strings.Contains(rows, uuid) || strings.Contains(rows, unnamed) {
				s.t.Errorf("%s has the end of a job's address: %s", table, rows)
			}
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
