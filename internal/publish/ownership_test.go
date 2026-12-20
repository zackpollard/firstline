package publish

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// A container that mounts the directory holds on to the directory itself, not its name.
func TestDirectoryStaysTheSameDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site")
	must(t, directory(t.Context(), dir, snapshot{"index.html": []byte("one")}))
	mounted, err := os.OpenRoot(dir)
	must(t, err)
	defer mounted.Close()
	must(t, directory(t.Context(), dir, snapshot{"index.html": []byte("two")}))
	data, err := mounted.ReadFile("index.html")
	if err != nil || string(data) != "two" {
		t.Fatalf("a web server with the directory mounted sees %q, %v", data, err)
	}
}

func TestDirectoryIsReadableByAWebServer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site")
	must(t, directory(t.Context(), dir, snapshot{"index.html": []byte("one"), "history/index.html": []byte("two")}))
	for name, want := range map[string]fs.FileMode{".": 0o005, "index.html": 0o004, "history": 0o005, "history/index.html": 0o004} {
		info, err := os.Stat(filepath.Join(dir, name))
		must(t, err)
		if info.Mode().Perm()&want != want {
			t.Errorf("%s is %v, so a web server running as someone else can't read it", name, info.Mode())
		}
	}
}

func TestDirectoryLeavesOtherPeoplesFilesAlone(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "index.html")
	must(t, os.WriteFile(own, []byte("my own site"), 0600))
	files := snapshot{"index.html": []byte("status"), "style.css": []byte("css")}
	// Even the same bytes are theirs, and a later publish mustn't remove them.
	for _, first := range []snapshot{files, {"index.html": []byte("my own site")}} {
		if err := directory(t.Context(), dir, first); err == nil || !strings.Contains(err.Error(), "index.html") {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(own)
	must(t, err)
	entries, err := os.ReadDir(dir)
	must(t, err)
	if string(data) != "my own site" || len(entries) != 1 {
		t.Fatalf("%q %v", data, entries)
	}
	must(t, os.Remove(own))
	must(t, directory(t.Context(), dir, files))
	// The same goes for a file someone adds later.
	must(t, os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("mine"), 0600))
	files["robots.txt"] = []byte("ours")
	if err := directory(t.Context(), dir, files); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Fatal(err)
	}
}

func TestDirectoryKeepsAStaleFileSomeoneRewrote(t *testing.T) {
	dir := t.TempDir()
	must(t, directory(t.Context(), dir, snapshot{"index.html": []byte("one"), "robots.txt": []byte("ours"), "old.html": []byte("ours")}))
	must(t, directory(t.Context(), dir, snapshot{"index.html": []byte("one"), "robots.txt": []byte("ours")}))
	must(t, os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("mine"), 0600))
	must(t, directory(t.Context(), dir, snapshot{"index.html": []byte("one")}))
	if data, err := os.ReadFile(filepath.Join(dir, "robots.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old.html")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := directory(t.Context(), dir, snapshot{"index.html": []byte("one"), "robots.txt": []byte("ours")}); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Fatal("took it back", err)
	}
}

func TestDamagedManifestSaysWhatToDo(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, manifestName), nil, 0600))
	err := directory(t.Context(), dir, snapshot{"index.html": []byte("one")})
	if err == nil || !strings.Contains(err.Error(), manifestName) {
		t.Fatal(err)
	}
}

// GitHub refuses more than 80 requests a minute that create something.
func TestGitHubManyPages(t *testing.T) {
	s := New(Deps{})
	requests := 0
	s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		status, reply := 200, `{"sha":"new"}`
		if req.Method == "GET" {
			status = 404
		} else if requests++; requests > 80 {
			status = 403
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})
	files := snapshot{}
	for i := range 200 {
		files[fmt.Sprintf("incidents/%d/index.html", i)] = []byte("<p>Incident")
	}
	must(t, s.github(t.Context(), domain.PublishTarget{Repository: "team/pages"}, files, "test"))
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
	files := snapshot{}
	for i := range 20 {
		files[fmt.Sprintf("a%d/index.html", i)] = []byte("page")
		files[fmt.Sprintf("z%d.css", i)] = []byte("style")
	}
	must(t, New(Deps{}).s3(t.Context(), domain.PublishTarget{Bucket: "bucket", Endpoint: server.URL, Region: "auto"}, files, `{"accessKey":"test","secretKey":"test-secret"}`))
	if most < 2 {
		t.Error("a few hundred pages one at a time don't fit in the time a publish gets")
	}
	if len(order) != 42 || !strings.HasSuffix(order[0], manifestName) || !strings.HasSuffix(order[41], manifestName) {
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
