package runner

import (
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func clusterHost(t *testing.T, config string, handler http.HandlerFunc) host {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	h := testHost(t, config)
	addr, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(h.root, "ca.crt"), string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	put(t, filepath.Join(h.root, "token"), "pod-token\n")
	h.cluster = inCluster(addr, port, h.root)
	if h.cluster == nil {
		t.Fatal("missing cluster client")
	}
	return h
}

func TestKubeAvailabilityAndScope(t *testing.T) {
	h := clusterHost(t, "namespaces: [photos]", func(_ http.ResponseWriter, r *http.Request) { t.Error("unexpected Kubernetes call", r.URL) })
	caps, err := h.capabilities(false)
	if err != nil || !slices.Contains(caps.Tools, "kube_get") || slices.Contains(caps.Tools, "kube_delete_pod") || slices.Contains(caps.Tools, "kube_rollout_restart") {
		t.Fatal(caps, err)
	}
	for _, tc := range []struct{ tool, args string }{
		{"kube_get", `{"kind":"secrets"}`},
		{"kube_get", `{"kind":"nodes"}`},
		{"kube_get", `{"kind":"pods","namespace":"private"}`},
		{"kube_describe", `{"kind":"pods","name":"p"}`},
		{"kube_describe", `{"kind":"secrets","namespace":"photos","name":"p"}`},
		{"kube_logs", `{"pod":"../secrets","namespace":"photos"}`},
		{"kube_logs", `{"pod":"p","namespace":"photos","previous":"yes"}`},
		{"kube_logs", `{"pod":"p","namespace":"photos","tail":5001}`},
		{"kube_logs", `{"pod":"p","namespace":"photos","since":"later"}`},
		{"kube_delete_pod", `{"pod":"p","namespace":"photos"}`},
	} {
		execute(t, h, tc.tool, tc.args, true)
	}
	put(t, h.configFile, "namespaces: [photos]\ntools: {enable: ['kube_*']}")
	execute(t, h, "kube_delete_pod", `{"pod":"p","namespace":"private"}`, true)
	execute(t, h, "kube_rollout_restart", `{"name":"p","namespace":"photos","kind":"jobs"}`, true)
	execute(t, h, "kube_rollout_restart", `{"name":"p","kind":"daemonsets"}`, true)
	put(t, h.configFile, "namespaces: ['../secrets']")
	if _, err := loadConfig(h.configFile); err == nil {
		t.Fatal("invalid namespace accepted")
	}
	for _, config := range []string{"", "namespaces: [photos]"} {
		put(t, h.configFile, config)
		if config != "" {
			h.cluster = nil
		}
		caps, err := h.capabilities(false)
		if err != nil || slices.Contains(caps.Tools, "kube_get") {
			t.Fatal(caps, err)
		}
	}
}

const podJSON = `{"metadata":{"name":"web","namespace":"photos","uid":"one","annotations":{"last-applied":"hidden"}},"spec":{"containers":[{"name":"app","image":"app:1","env":[{"name":"NAME","value":"hidden"}],"args":["hidden"]}],"volumes":[{"secret":{"secretName":"hidden"}}]},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"False","reason":"ContainersNotReady"}],"containerStatuses":[{"name":"app","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`

func TestKubeListsAndDescribes(t *testing.T) {
	h := clusterHost(t, "namespaces: [photos, mail]", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer pod-token" {
			t.Error(r.Method, r.URL)
		}
		switch r.URL.Path {
		case "/api/v1/namespaces/photos/pods":
			fmt.Fprintf(w, `{"items":[%s]}`, podJSON)
		case "/api/v1/namespaces/mail/pods":
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"smtp","namespace":"mail"}}]}`)
		case "/api/v1/namespaces/photos/pods/web":
			fmt.Fprint(w, podJSON)
		case "/api/v1/namespaces/photos/events":
			if r.URL.Query().Get("fieldSelector") != "involvedObject.uid=one" {
				t.Error(r.URL)
			}
			fmt.Fprint(w, `{"items":[{"lastTimestamp":"2026-01-01T00:00:00Z","reason":"Scheduled"},{"lastTimestamp":"2026-01-01T00:01:00Z","reason":"BackOff","message":"Restarting container"}]}`)
		default:
			t.Error(r.URL)
		}
	})
	all := execute(t, h, "kube_get", `{"kind":"pods"}`, false)
	one := execute(t, h, "kube_get", `{"kind":"pods","namespace":"photos"}`, false)
	if !strings.Contains(all, "mail\tsmtp") || strings.Contains(one, "smtp") || !strings.Contains(one, "photos\tweb") {
		t.Fatal(one, all)
	}
	desc := execute(t, h, "kube_describe", `{"kind":"pods","name":"web","namespace":"photos"}`, false)
	for _, out := range []string{one, all, desc} {
		if strings.Contains(out, "hidden") || !strings.Contains(out, "Ready=False") || !strings.Contains(out, "CrashLoopBackOff") {
			t.Fatal(out)
		}
	}
	if !strings.Contains(desc, "app:1") || !strings.Contains(desc, "Restarting container") || strings.Index(desc, "Restarting container") > strings.Index(desc, "Scheduled") {
		t.Fatal(desc)
	}
}

func TestKubeResources(t *testing.T) {
	for kind, prefix := range map[string]string{"pods": "/api/v1", "services": "/api/v1", "events": "/api/v1", "nodes": "/api/v1", "deployments": "/apis/apps/v1", "daemonsets": "/apis/apps/v1", "statefulsets": "/apis/apps/v1", "jobs": "/apis/batch/v1", "ingresses": "/apis/networking.k8s.io/v1"} {
		t.Run(kind, func(t *testing.T) {
			h := clusterHost(t, "namespaces: ['*']", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != prefix+"/"+kind || r.Method != "GET" {
					t.Error(r.URL)
				}
				fmt.Fprint(w, `{"items":[{"metadata":{"name":"test"}}]}`)
			})
			out := execute(t, h, "kube_get", `{"kind":"`+kind+`"}`, false)
			if !strings.Contains(out, "test") {
				t.Fatal(out)
			}
		})
	}
}

func TestKubeLogsAndOperations(t *testing.T) {
	h := clusterHost(t, "namespaces: [photos]\ntools: {enable: [kube_rollout_restart, kube_delete_pod]}", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rotated" {
			t.Error("stale token")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/namespaces/photos/pods/web/log":
			q := r.URL.Query()
			if q.Get("container") != "app" || q.Get("previous") != "true" || q.Get("tailLines") != "20" || q.Get("sinceTime") != "1970-01-01T00:15:40Z" || q.Has("grep") {
				t.Error(q)
			}
			fmt.Fprint(w, "skip\nkeep password=hidden\n")
		case "PATCH /apis/apps/v1/namespaces/photos/deployments/web":
			data, _ := io.ReadAll(r.Body)
			if r.Header.Get("Content-Type") != "application/merge-patch+json" || string(data) != `{"spec":{"template":{"metadata":{"annotations":{"kubectl.kubernetes.io/restartedAt":"1970-01-01T00:16:40Z"}}}}}` {
				t.Error(string(data))
			}
			fmt.Fprint(w, podJSON)
		case "DELETE /api/v1/namespaces/photos/pods/web":
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Error(r.Method, r.URL)
		}
	})
	put(t, h.cluster.tokenFile, "rotated")
	for _, since := range []string{"1m", "1970-01-01T00:15:40Z"} {
		out := execute(t, h, "kube_logs", `{"pod":"web","namespace":"photos","container":"app","tail":20,"previous":true,"grep":"keep","since":"`+since+`"}`, false)
		if out != "keep password=[redacted]\n" {
			t.Fatal(out)
		}
	}
	out := execute(t, h, "kube_rollout_restart", `{"kind":"deployments","namespace":"photos","name":"web"}`, false)
	if !strings.Contains(out, "Restart requested") || strings.Contains(out, "hidden") {
		t.Fatal(out)
	}
	out = execute(t, h, "kube_delete_pod", `{"pod":"web","namespace":"photos"}`, false)
	if !strings.Contains(out, "Deletion requested") {
		t.Fatal(out)
	}
}

func TestKubeDoesNotFollowRedirectsOrPrintErrorBodies(t *testing.T) {
	h := clusterHost(t, "namespaces: [photos]", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/photos/pods" {
			t.Error(r.URL)
		}
		w.Header().Set("Location", "/api/v1/secrets")
		http.Error(w, "hidden", http.StatusTemporaryRedirect)
	})
	if out := execute(t, h, "kube_get", `{"kind":"pods"}`, true); !strings.Contains(out, "307") || strings.Contains(out, "hidden") {
		t.Fatal(out)
	}
}

func TestKubeSaysWhenAChangeMayHaveHappened(t *testing.T) {
	for name, tc := range map[string]struct {
		answer  http.HandlerFunc
		mayHave bool
	}{
		"gateway timeout": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) }, true},
		"lost answer":     {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, true},
		"forbidden":       {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := clusterHost(t, "namespaces: [photos]\ntools: {enable: ['kube_*']}", tc.answer)
			for tool, args := range map[string]string{
				"kube_rollout_restart": `{"kind":"deployments","namespace":"photos","name":"web"}`,
				"kube_delete_pod":      `{"pod":"web","namespace":"photos"}`,
			} {
				if out := execute(t, h, tool, args, true); strings.Contains(out, "may have taken effect") != tc.mayHave {
					t.Errorf("%s: %s", tool, out)
				}
			}
		})
	}
}
