package publish

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }
func TestGitHub(t *testing.T) {
	for _, exists := range []bool{false, true} {
		s := New(Deps{})
		files := snapshot{"same": []byte("same"), "new": []byte("binary\x00")}
		old := manifest{"same": digest(files["same"]), "old": digest([]byte("old"))}
		blobs, commits, refs := 0, 0, 0
		s.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Authorization") != "Bearer test" || req.URL.Host != "api.github.com" {
				t.Fatal(req)
			}
			status := 200
			var body map[string]any
			if req.Body != nil {
				json.NewDecoder(req.Body).Decode(&body)
			}
			reply := `{"sha":"new"}`
			switch route := strings.TrimPrefix(req.URL.Path, "/repos/team/pages/git/"); route {
			case "ref/heads/gh-pages":
				if exists {
					reply = `{"object":{"sha":"head"}}`
				} else {
					status = 404
				}
			case "commits/head":
				reply = `{"tree":{"sha":"tree"}}`
			case "trees/tree":
				reply = `{"tree":[{"path":".firstline-manifest.json","sha":"manifest"}]}`
			case "blobs/manifest":
				reply = fmt.Sprintf(`{"content":"%s"}`, base64.StdEncoding.EncodeToString(old.bytes()))
			case "blobs":
				blobs++
			case "trees":
				if exists {
					if body["base_tree"] != "tree" {
						t.Fatal(body)
					}
					entries := body["tree"].([]any)
					if len(entries) != 3 || entries[2].(map[string]any)["path"] != "old" || entries[2].(map[string]any)["sha"] != nil {
						t.Fatal(entries)
					}
				}
			case "commits":
				commits++
			case "refs/heads/gh-pages":
				if !exists || req.Method != "PATCH" || body["force"] != false {
					t.Fatal(body)
				}
				refs++
			case "refs":
				if exists || body["ref"] != "refs/heads/gh-pages" {
					t.Fatal(body)
				}
				refs++
			default:
				t.Fatal(route)
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
		})
		must(t, s.github(t.Context(), domain.PublishTarget{Repository: "team/pages"}, files, "test"))
		if commits != 1 || refs != 1 || blobs != 1 {
			t.Fatal(commits, refs, blobs)
		}
	}
}

func TestS3(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	old := manifest{"same": digest([]byte("same")), "stale": digest([]byte("gone"))}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		key := strings.TrimPrefix(r.URL.Path, "/bucket/site/")
		if r.Header.Get("Authorization") == "" {
			t.Error("unsigned")
		}
		switch r.Method {
		case "GET":
			if key != manifestName {
				t.Error(key)
			}
			w.Header().Set("Last-Modified", "Wed, 05 Jan 2022 12:00:00 GMT")
			w.Write(old.bytes())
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
	cfg := domain.PublishTarget{Endpoint: server.URL, Region: "auto", Bucket: "bucket", Prefix: "site"}
	files := snapshot{"same": []byte("same"), "index.html": []byte("hi"), "status.json": []byte("{}")}
	must(t, New(Deps{}).s3(t.Context(), cfg, files, `{"accessKey":"test","secretKey":"example-secret"}`))
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(writes, []string{manifestName, "status.json", "index.html", "delete stale", manifestName}) {
		t.Fatal(writes)
	}
}

func TestS3ManifestFailureAndRestart(t *testing.T) {
	var mu sync.Mutex
	var effects []string
	current := manifest{}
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
			w.Write(current.bytes())
		case "PUT":
			data, _ := io.ReadAll(r.Body)
			if key == manifestName {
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
	cfg := domain.PublishTarget{Bucket: "bucket", Endpoint: server.URL, Region: "auto"}
	upload := func(files snapshot) error {
		return New(Deps{}).s3(t.Context(), cfg, files, `{"accessKey":"test","secretKey":"test-secret"}`)
	}
	err := upload(snapshot{"partial.css": []byte("partial"), "index.html": []byte("first")})
	if err == nil || strings.Contains(err.Error(), "private detail") {
		t.Fatal(err)
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	must(t, upload(snapshot{"index.html": []byte("last")}))
	must(t, upload(snapshot{"index.html": []byte("last")}))
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(effects, []string{"partial.css", "index.html", "index.html", "delete partial.css"}) {
		t.Fatal(effects)
	}
}

type everySecret struct{ core.Secrets }

func (everySecret) Secret(_ context.Context, name string) (string, error) {
	return "value of " + name, nil
}

func TestGeneratedSecretsStayHere(t *testing.T) {
	sent := 0
	s := New(Deps{Secrets: everySecret{}, Renderer: render(func(context.Context) (fs.FS, error) {
		return fstest.MapFS{"index.html": {Data: []byte("ok")}}, nil
	})})
	s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		sent++
		return nil, errors.New("offline")
	})
	for _, name := range core.GeneratedSecrets {
		if err := s.upload(t.Context(), domain.PublishTarget{Kind: "github", Repository: "team/pages", SecretName: name}); err == nil || sent != 0 {
			t.Errorf("%s was sent to GitHub: %v", name, err)
		}
	}
}
