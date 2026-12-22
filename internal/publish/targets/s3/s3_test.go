package s3

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestS3(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	old := targets.Manifest{"same": targets.Digest([]byte("same")), "stale": targets.Digest([]byte("gone"))}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := strings.TrimPrefix(r.URL.Path, "/bucket/site/")
		if r.Header.Get("Authorization") == "" {
			t.Error("unsigned")
		}
		switch r.Method {
		case "GET":
			if key != targets.ManifestName {
				t.Error(key)
			}
			w.Header().Set("Last-Modified", "Wed, 05 Jan 2022 12:00:00 GMT")
			w.Write(old.Bytes())
		case "PUT":
			writes = append(writes, key)
			if r.Header.Get("Cache-Control") == "" || key == "index.html" && !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") || key == "status.json" && !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				t.Error(r.Header)
			}
			io.Copy(io.Discard, r.Body)
		case "DELETE":
			writes = append(writes, "delete "+key)
			w.WriteHeader(204)
		default:
			t.Error(r.Method)
		}
	}))
	defer server.Close()
	cfg := targets.Target{Endpoint: server.URL, Region: "auto", Bucket: "bucket", Prefix: "site"}
	files := targets.Files{"same": []byte("same"), "index.html": []byte("hi"), "status.json": []byte("{}")}
	must(t, upload(t.Context(), integration.NewRuntime(outbound.Client(outbound.Options{}), nil, nil), cfg, files, `{"accessKey":"test","secretKey":"example-secret"}`))
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(writes, []string{targets.ManifestName, "status.json", "index.html", "delete stale", targets.ManifestName}) {
		t.Fatal(writes)
	}
}

func TestS3ManifestFailureAndRestart(t *testing.T) {
	var mu sync.Mutex
	var effects []string
	current := targets.Manifest{}
	fail := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := strings.TrimPrefix(r.URL.Path, "/bucket/")
		switch r.Method {
		case "GET":
			if len(current) == 0 {
				w.WriteHeader(404)
				io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
				return
			}
			w.Header().Set("Last-Modified", "Wed, 05 Jan 2022 12:00:00 GMT")
			w.Write(current.Bytes())
		case "PUT":
			data, _ := io.ReadAll(r.Body)
			if key == targets.ManifestName {
				start, end := strings.IndexByte(string(data), '{'), strings.LastIndexByte(string(data), '}')
				if start < 0 || end < start {
					t.Errorf("manifest not found in upload")
					return
				}
				current = nil
				if err := json.Unmarshal(data[start:end+1], &current); err != nil {
					t.Error(err)
				}
				return
			}
			effects = append(effects, key)
			if key == "index.html" && fail {
				w.WriteHeader(403)
				io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>private detail</Message></Error>`)
			}
		case "DELETE":
			effects = append(effects, "delete "+key)
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	cfg := targets.Target{Bucket: "bucket", Endpoint: server.URL, Region: "auto"}
	publish := func(files targets.Files) error {
		return upload(t.Context(), integration.NewRuntime(outbound.Client(outbound.Options{}), nil, nil), cfg, files, `{"accessKey":"test","secretKey":"test-secret"}`)
	}
	err := publish(targets.Files{"partial.css": []byte("partial"), "index.html": []byte("first")})
	if err == nil || strings.Contains(err.Error(), "private detail") {
		t.Fatal(err)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	must(t, publish(targets.Files{"index.html": []byte("last")}))
	must(t, publish(targets.Files{"index.html": []byte("last")}))
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(effects, []string{"partial.css", "index.html", "index.html", "delete partial.css"}) {
		t.Fatal(effects)
	}
}

func TestS3UploadsInParallelWithPagesLast(t *testing.T) {
	var mu sync.Mutex
	busy, most := 0, 0
	var order []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			w.WriteHeader(404)
			return
		}
		mu.Lock()
		busy++
		most = max(most, busy)
		order = append(order, r.URL.Path)
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
		mu.Lock()
		busy--
		mu.Unlock()
	}))
	defer server.Close()
	files := targets.Files{}
	for i := range 20 {
		files[fmt.Sprintf("a%d/index.html", i)] = []byte("page")
		files[fmt.Sprintf("z%d.css", i)] = []byte("style")
	}
	must(t, upload(t.Context(), integration.NewRuntime(outbound.Client(outbound.Options{}), nil, nil), targets.Target{Bucket: "bucket", Endpoint: server.URL, Region: "auto"}, files, `{"accessKey":"test","secretKey":"test-secret"}`))
	if most < 2 {
		t.Error("a few hundred pages one at a time don't fit in the time a publish gets")
	}
	if len(order) != 42 || !strings.HasSuffix(order[0], targets.ManifestName) || !strings.HasSuffix(order[41], targets.ManifestName) {
		t.Fatal(order)
	}
	for i, name := range order[1:41] {
		if strings.HasSuffix(name, ".html") != (i >= 20) {
			t.Fatal("a page went up before the files it needs", order)
		}
	}
}

func TestContentTypes(t *testing.T) {
	// Browsers download a feed and refuse a font when the type is wrong, and the
	// container image has no /etc/mime.types to learn these from.
	for name, want := range map[string]string{
		"index.html": "text/html; charset=utf-8", "feed.rss": "application/rss+xml", "feed.atom": "application/atom+xml",
		"signal.woff2": "font/woff2", "status.json": "application/json", "unknown": "application/octet-stream",
	} {
		if got := contentType(name); got != want {
			t.Errorf("%s is %s", name, got)
		}
	}
}
