package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zackpollard/firstline/internal/config"
)

// A proxy may pass on any spelling of the name it matched, and people put only this host
// in front of the internet.
func TestStatusHostServesOnlyPublicPages(t *testing.T) {
	named := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(name)) })
	}
	private := named("private")
	s := &Surface{
		Config: &config.Config{StatusHost: "status.example.com"}, Middleware: func(h http.Handler) http.Handler { return h },
		Status: named("status"), Subscribe: named("status"), Console: private, OIDC: private, Ingest: private, Heartbeat: private,
		Ack: private, Hooks: private, Device: private, Runner: private, MCP: private, Metrics: private,
	}
	h := s.Mount(http.NewServeMux())
	s.Config.StatusHost = "status.example.com:8443"
	for _, host := range []string{"status.example.com:8443", "status.example.com", "Status.Example.com", "status.example.com:443", "status.example.com.", "status.example.com.:443"} {
		for _, path := range []string{"/", "/app/", "/api/v1/me", "/api/v1/auth/oidc/start", "/ingest/x", "/hb/x", "/ping/x", "/ack/x", "/hooks/x", "/device/server", "/runner/ws", "/mcp", "/metrics"} {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Host = host
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Body.String() != "status" {
				t.Errorf("%s%s: %d %s", host, path, w.Code, w.Body)
			}
		}
	}
}
