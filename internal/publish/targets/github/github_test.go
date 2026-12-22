package github

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/publish/targets"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestGitHub(t *testing.T) {
	for _, exists := range []bool{false, true} {
		files := targets.Files{"same": []byte("same"), "new": []byte("binary\x00")}
		old := targets.Manifest{"same": targets.Digest(files["same"]), "old": targets.Digest([]byte("old"))}
		blobs, commits, refs := 0, 0, 0
		client := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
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
				reply = fmt.Sprintf(`{"content":"%s"}`, base64.StdEncoding.EncodeToString(old.Bytes()))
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
		})}
		must(t, upload(t.Context(), integration.NewRuntime(client, nil, nil), targets.Target{Repository: "team/pages"}, files, "test"))
		if commits != 1 || refs != 1 || blobs != 1 {
			t.Fatal(commits, refs, blobs)
		}
	}
}

// GitHub refuses more than 80 requests a minute that create something.
func TestGitHubManyPages(t *testing.T) {
	requests := 0
	client := &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		status, reply := 200, `{"sha":"new"}`
		if req.Method == "GET" {
			status = 404
		} else if requests++; requests > 80 {
			status = 403
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}
	files := targets.Files{}
	for i := range 200 {
		files[fmt.Sprintf("incidents/%d/index.html", i)] = []byte("<p>Incident")
	}
	must(t, upload(t.Context(), integration.NewRuntime(client, nil, nil), targets.Target{Repository: "team/pages"}, files, "test"))
}
