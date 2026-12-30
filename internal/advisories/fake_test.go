package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A project is an engine with a history. Every commit has a name of one letter, and "main" is the last.
type project struct {
	engine  engine
	parents map[string]string // of each commit
	tags    map[string]string
	head    string
	needsGo map[string]string // the version, if a commit needs another than the rest
	notInGo string            // a commit that Go doesn't take
}

func (p project) hash(name string) string { return strings.Repeat(fmt.Sprintf("%02x", name[0]), 20) }

// version is what Go makes of a commit. The later letter is the later day.
func (p project) version(name string) string {
	for tag, at := range p.tags {
		if at == name {
			return tag
		}
	}
	return fmt.Sprintf("v0.0.0-202601%02d000000-%s", name[0]-'a'+1, p.hash(name)[:12])
}

func (p project) find(ref string) string {
	if at := p.tags[ref]; at != "" {
		return at
	}
	for name := range p.parents {
		if len(ref) >= 7 && strings.HasPrefix(p.hash(name), ref) {
			return name
		}
	}
	return ""
}

var (
	// goja has a line of commits and no releases. Nobody has the Go that f needs, and s needs one that's
	// newer than the one in our go.mod.
	gojaNow = project{
		engine: engines[0], head: "f", needsGo: map[string]string{"f": "9.99", "s": "1.26.1"},
		parents: map[string]string{"a": "", "b": "a", "c": "b", "d": "c", "e": "d", "f": "e", "s": "a"},
	}
	// wazero still looks after 1.11, so 1.11.2 came after 1.12.0 and isn't in it. Go wants a module to have
	// /v2 in its name before it's at 2.0.0.
	wazeroNow = project{
		engine: engines[1], head: "h", parents: map[string]string{"a": "", "b": "a", "c": "b", "d": "b", "e": "d", "g": "e", "h": "g", "i": "h"},
		tags:    map[string]string{"v1.11.0": "a", "v1.11.1": "b", "v1.11.2": "c", "v1.12.0": "d", "v1.12.1": "e", "v1.13.0": "h", "v2.0.0": "i"},
		notInGo: "i",
	}
)

// A hub is a GitHub with those two, and with a repository of ours.
type hub struct {
	*httptest.Server
	sync.Mutex
	t          *testing.T
	origin     string
	projects   map[string]project
	advisories map[string][]map[string]any
	broken     *regexp.Regexp // what it can't answer, as "GET someone/firstline"
	noModule   *regexp.Regexp // what Go doesn't get
	failures   int            // how many of its next requests go wrong
	noPulls    bool
	onlyOurs   bool   // the token is only good for our repository
	tests      string // how they end
	otherRun   bool   // the run is about another commit
	release    string
	posts      []*fakePost
	runs       []string
	statuses   []string
	writes     []string
}

type fakePost struct {
	Number   int            `json:"number"`
	State    string         `json:"state"`
	Title    string         `json:"title"`
	Body     string         `json:"body"`
	User     map[string]any `json:"user"`
	Pull     map[string]any `json:"pull_request,omitempty"`
	ours     bool           // a pull request from the branch in our repository
	merged   string         // the last commit of the branch at that time
	comments []string
	assigned bool
}

func (h *hub) post(title, body, login string, pull bool) *fakePost {
	it := &fakePost{Number: len(h.posts) + 1, State: "open", Title: title, Body: body, User: map[string]any{"login": login}}
	if pull {
		it.Pull = map[string]any{"merged_at": nil}
	}
	h.posts = append(h.posts, it)
	return it
}

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Lock()
	defer h.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/repos/")
	if h.broken != nil && h.broken.MatchString(r.Method+" "+path) {
		http.Error(w, "@everybody", http.StatusBadGateway)
		return
	}
	answer := func(code int, it any) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(it)
	}
	var body struct {
		Ref, Title, Body, Head, State, Context string
		TargetURL                              string `json:"target_url"`
	}
	if r.Method != http.MethodGet {
		if r.Header.Get("Authorization") != "Bearer token" {
			answer(401, nil)
			return
		}
		h.writes = append(h.writes, r.Method+" "+path)
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			h.t.Errorf("%s %s has no JSON", r.Method, path)
		}
	}
	for repo, p := range h.projects {
		rest, ok := strings.CutPrefix(path, repo+"/")
		if !ok {
			continue
		}
		if h.onlyOurs && r.Header.Get("Authorization") != "" {
			answer(403, nil)
			return
		}
		if r.Method != http.MethodGet {
			h.t.Errorf("wrote to somebody else's repository: %s", path)
		}
		switch {
		case rest == "security-advisories":
			list := h.advisories[repo]
			if list == nil {
				list = []map[string]any{}
			}
			answer(200, list)
		case rest == "commits":
			answer(200, []map[string]any{{"sha": p.hash(p.head)}})
		case strings.HasPrefix(rest, "compare/"):
			from, to, _ := strings.Cut(strings.TrimPrefix(rest, "compare/"), "...")
			base, tip := p.find(from), p.find(to)
			if base == "" || tip == "" {
				answer(404, nil)
				return
			}
			behind := 1
			for at := tip; at != ""; at = p.parents[at] {
				if at == base {
					behind = 0
				}
			}
			answer(200, map[string]any{"behind_by": behind})
		default:
			answer(404, nil)
		}
		return
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(path, "someone/firstline"), "/")
	word := strings.Split(rest+"//", "/")
	var it *fakePost
	if n, _ := strconv.Atoi(word[1]); (word[0] == "issues" || word[0] == "pulls") && n > 0 && n <= len(h.posts) {
		it = h.posts[n-1]
	}
	switch {
	case rest == "":
		answer(200, map[string]any{"default_branch": "main"})
	case rest == "releases/latest" && h.release != "":
		answer(200, map[string]any{"tag_name": h.release})
	case rest == "issues" && r.Method == http.MethodGet:
		var newest []*fakePost
		for _, it := range slices.Backward(h.posts) {
			if it.User["login"] == r.URL.Query().Get("creator") {
				newest = append(newest, it)
			}
		}
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from := min((page-1)*size, len(newest))
		answer(200, append([]*fakePost{}, newest[from:min(from+size, len(newest))]...))
	case rest == "issues":
		answer(201, h.post(body.Title, body.Body, bot, false))
	case rest == "pulls" && r.Method == http.MethodGet:
		open := []*fakePost{}
		for _, it := range h.posts {
			if it.ours && it.State == "open" && r.URL.Query().Get("head") == "someone:"+branch {
				open = append(open, it)
			}
		}
		answer(200, open)
	case rest == "pulls" && h.noPulls:
		answer(403, nil)
	case rest == "pulls":
		for _, other := range h.posts {
			if other.ours && other.State == "open" {
				answer(422, nil) // GitHub allows one for a branch
				return
			}
		}
		if git(h.t, h.origin, "rev-parse", "--verify", body.Head) == "" {
			answer(422, nil)
			return
		}
		it := h.post(body.Title, body.Body, bot, true)
		it.ours = true
		answer(201, it)
	case rest == "contents/go.mod":
		n, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(r.URL.Query().Get("ref"), "refs/pull/"), "/head"))
		text := base64.StdEncoding.EncodeToString([]byte(git(h.t, h.origin, "show", h.posts[n-1].merged+":go.mod") + "\n"))
		answer(200, map[string]any{"content": text[:60] + "\n" + text[60:] + "\n", "encoding": "base64"})
	case it != nil && word[2] == "comments":
		it.comments = append(it.comments, body.Body)
		answer(201, nil)
	case it != nil && word[2] == "assignees":
		it.assigned = true
		answer(201, nil)
	case it != nil:
		if body.Title != "" {
			it.Title = body.Title
		}
		if body.Body != "" {
			it.Body = body.Body
		}
		if body.State != "" {
			it.State = body.State
		}
		answer(200, it)
	case rest == "actions/workflows/ci.yml/dispatches":
		h.runs = append(h.runs, git(h.t, h.origin, "rev-parse", body.Ref))
		answer(200, map[string]any{"workflow_run_id": len(h.runs)})
	case strings.HasPrefix(rest, "actions/runs/"):
		n, _ := strconv.Atoi(word[2])
		sha := h.runs[n-1]
		if h.otherRun {
			sha = strings.Repeat("0", 40)
		}
		answer(200, map[string]any{"head_sha": sha, "status": map[bool]string{true: "in_progress", false: "completed"}[h.tests == ""], "conclusion": h.tests})
	case strings.HasPrefix(rest, "statuses/"):
		git(h.t, h.origin, "cat-file", "-e", word[1])
		h.statuses = append(h.statuses, word[1]+" "+body.State)
		answer(201, nil)
	default:
		answer(404, nil)
	}
}

// says adds an advisory of an engine. A fix is a version, and none is an advisory that names none.
func (h *hub) says(p project, id string, fixes ...string) {
	list := []map[string]any{}
	for _, fix := range fixes {
		list = append(list, map[string]any{"patched_versions": fix})
	}
	h.advisories[p.engine.repo] = append(h.advisories[p.engine.repo], map[string]any{
		"ghsa_id": id, "severity": "critical", "summary": "A hole in " + id[5:9], "withdrawn_at": nil, "vulnerabilities": list,
	})
}

const (
	one   = "GHSA-aaaa-aaaa-aaaa"
	two   = "GHSA-bbbb-bbbb-bbbb"
	three = "GHSA-cccc-cccc-cccc"
)

// Nothing here goes by what the person who runs the tests has set for git.
var gitEnv = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = dir, gitEnv
	text, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s", args, text)
	}
	return strings.TrimSpace(string(text))
}

func write(t *testing.T, name string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// serve writes all versions of a project where Go looks for modules.
func serve(t *testing.T, proxy string, p project) {
	tags := maps.Clone(p.tags)
	maps.DeleteFunc(tags, func(_, name string) bool { return name == p.notInGo })
	write(t, filepath.Join(proxy, p.engine.module, "@v", "list"), strings.Join(slices.Sorted(maps.Keys(tags)), "\n"))
	for name := range p.parents {
		if name == p.notInGo {
			continue
		}
		version, dir := p.version(name), filepath.Join(proxy, p.engine.module, "@v")
		mod := "module " + p.engine.module + "\n\ngo 1.21\n"
		if newer := p.needsGo[name]; newer != "" {
			mod = strings.Replace(mod, "1.21", newer, 1)
		}
		info := fmt.Sprintf(`{"Version":%q,"Time":"2026-01-%02dT00:00:00Z"}`, version, name[0]-'a'+1)
		for _, query := range []string{version, p.hash(name), p.hash(name)[:12]} {
			write(t, filepath.Join(dir, query+".info"), info)
		}
		write(t, filepath.Join(dir, version+".mod"), mod)
		var file bytes.Buffer
		z := zip.NewWriter(&file)
		for name, text := range map[string]string{"go.mod": mod, "engine.go": "package engine\n"} {
			f, err := z.Create(p.engine.module + "@" + version + "/" + name)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.WriteString(f, text)
		}
		z.Close()
		write(t, filepath.Join(dir, version+".zip"), file.String())
	}
}

// A world is a repository of ours at a version of both engines, and a GitHub around it.
type world struct {
	*hub
	t    *testing.T
	main string // where a person works on main
	env  []string
	log  bytes.Buffer
}

func newWorld(t *testing.T, goja, wazero string) *world {
	t.Helper()
	home := t.TempDir()
	w := &world{t: t, main: filepath.Join(home, "main")}
	w.hub = &hub{
		t: t, origin: filepath.Join(home, "origin.git"), tests: "success", advisories: map[string][]map[string]any{},
		projects: map[string]project{gojaNow.engine.repo: gojaNow, wazeroNow.engine.repo: wazeroNow},
	}
	w.Server = httptest.NewServer(w.hub)
	t.Cleanup(w.Server.Close)

	files := http.FileServer(http.Dir(home + "/proxy"))
	proxy := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.Lock()
		fails := w.failures > 0 || w.noModule != nil && w.noModule.MatchString(r.URL.Path)
		w.failures = max(0, w.failures-1)
		w.Unlock()
		if fails {
			http.Error(rw, "@everybody", http.StatusBadGateway)
			return
		}
		files.ServeHTTP(rw, r)
	}))
	t.Cleanup(proxy.Close)
	w.env = append(slices.Clone(gitEnv), "GOPROXY="+proxy.URL, "GOSUMDB=off", "GOMODCACHE="+home+"/cache", "GOTOOLCHAIN=local", "GOFLAGS=-mod=mod -modcacherw")
	serve(t, home+"/proxy", gojaNow)
	serve(t, home+"/proxy", wazeroNow)

	git(t, home, "init", "--quiet", "--bare", "--initial-branch=main", w.origin)
	git(t, home, "clone", "--quiet", w.origin, w.main)
	script, err := os.ReadFile("../../.github/scripts/version.sh")
	if err != nil {
		t.Fatal(err)
	}
	write(t, w.main+"/.github/scripts/version.sh", string(script))
	write(t, w.main+"/deploy/helm/firstline/Chart.yaml", "name: firstline\nversion: 0.15.0\nappVersion: 0.15.0\n")
	write(t, w.main+"/README.md", "docker run ghcr.io/zackpollard/firstline:"+"0.15.0\n\nA line in between.\n") // in two, or a release changes this file
	write(t, w.main+"/main.go", "package main\n\nimport (\n\t_ \"github.com/dop251/goja\"\n\t_ \"github.com/tetratelabs/wazero\"\n)\n\nfunc main() {}\n")
	w.requires(goja, wazero)
	git(t, w.main, "tag", "v0.15.0")
	git(t, w.main, "push", "--quiet", "--tags", "origin", "HEAD:main")
	w.release = "v0.15.0"
	return w
}

// requires puts versions of both engines on main.
func (w *world) requires(goja, wazero string) {
	w.t.Helper()
	write(w.t, w.main+"/go.mod", fmt.Sprintf("module github.com/zackpollard/firstline\n\ngo 1.26\n\nrequire (\n\tgithub.com/dop251/goja %s\n\tgithub.com/tetratelabs/wazero %s\n)\n",
		gojaNow.version(goja), wazeroNow.version(wazero)))
	cmd := exec.Command("go", "mod", "tidy")
	cmd.Dir, cmd.Env = w.main, w.env
	if text, err := cmd.CombinedOutput(); err != nil {
		w.t.Fatalf("%s", text)
	}
	w.commits("Main has other versions")
}

func (w *world) commits(message string) {
	w.t.Helper()
	git(w.t, w.main, "add", "--all")
	git(w.t, w.main, "-c", "user.name=A person", "-c", "user.email=person@example.com", "commit", "--quiet", "--message", message)
	git(w.t, w.main, "push", "--quiet", "origin", "HEAD:main")
}

// job is a fresh checkout with a bench, like the one that a job of the workflow has.
func (w *world) job(args ...string) *bench {
	w.t.Helper()
	dir := filepath.Join(w.t.TempDir(), "checkout")
	git(w.t, w.main, append(append([]string{"clone", "--quiet"}, args...), "file://"+w.origin, dir)...)
	// A runner has no modules yet, and gets all of them.
	env := append(slices.Clone(w.env), "GOMODCACHE="+w.t.TempDir())
	return &bench{
		dir: dir, env: env, repo: "someone/firstline", site: "https://github.example", ref: "main", run: "77", byClock: true, log: &w.log, known: map[string][]advisory{},
		hub:   &github{api: w.URL, token: "token", client: w.Client(), wait: time.Millisecond},
		pause: time.Millisecond, patience: 5 * time.Second,
	}
}

// day runs the workflow once. Whatever a job hands over goes through JSON.
func (w *world) day() (plan, error) { return w.dayFrom(true) }

func (w *world) dayFrom(byClock bool) (plan, error) {
	w.t.Helper()
	job := func(args ...string) *bench {
		b := w.job(args...)
		b.byClock = byClock
		return b
	}
	b := job()
	before := len(w.writes)
	p, err := b.look(w.t.Context())
	if len(w.writes) != before {
		w.t.Errorf("look has written: %v", w.writes[before:])
	}
	if left := git(w.t, b.dir, "status", "--porcelain"); left != "" {
		w.t.Errorf("look left this: %s", left)
	}
	if err != nil {
		return p, err
	}
	p = over(w.t, p)
	var r result
	if p.Try {
		if r, err = job().try(w.t.Context(), p); err != nil {
			return p, err
		}
	}
	if p.tells() {
		err = job("--depth", "1").tell(w.t.Context(), p, over(w.t, r))
	}
	return p, err
}

func over[T any](t *testing.T, it T) (after T) {
	t.Helper()
	text, err := json.Marshal(it)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(text, &after); err != nil {
		t.Fatal(err)
	}
	return after
}

func (w *world) mustDay() plan {
	w.t.Helper()
	p, err := w.day()
	if err != nil {
		w.t.Fatalf("%v\n%s", err, w.log.String())
	}
	return p
}

// proposes says which versions of the engines the branch has.
func (w *world) proposes() (goja, wazero string) {
	w.t.Helper()
	versions, _ := split([]byte(git(w.t, w.origin, "show", branch+":go.mod") + "\n"))
	return versions[engines[0].module], versions[engines[1].module]
}

func (w *world) tip() string { w.t.Helper(); return git(w.t, w.origin, "rev-parse", branch) }

// newest says which commit of a project is the last one now.
func (w *world) newest(p project, name string) {
	p = w.projects[p.engine.repo]
	p.head = name
	w.projects[p.engine.repo] = p
}

// person runs git on main's checkout for somebody who isn't the check.
func (w *world) person(args ...string) {
	w.t.Helper()
	git(w.t, w.main, append([]string{"-c", "user.name=A person", "-c", "user.email=person@example.com"}, args...)...)
}

// onBranch does something on the branch of the pull request and pushes it.
func (w *world) onBranch(do func()) {
	w.t.Helper()
	git(w.t, w.main, "fetch", "--quiet", "origin")
	git(w.t, w.main, "switch", "--quiet", "--track", "origin/"+branch)
	do()
	git(w.t, w.main, "push", "--quiet", "--force", "origin", branch)
	git(w.t, w.main, "switch", "--quiet", "main")
}

// merge is a person who merges a pull request.
func (w *world) merge(it *fakePost) {
	w.t.Helper()
	git(w.t, w.main, "fetch", "--quiet", "origin")
	w.person("merge", "--quiet", "--no-ff", "--message", "Merge", "origin/"+branch)
	git(w.t, w.main, "push", "--quiet", "origin", "HEAD:main")
	it.State, it.Pull["merged_at"], it.merged = "closed", "2026-01-02T00:00:00Z", w.tip()
}

// releases makes a release of main.
func (w *world) releases(tag string) {
	w.t.Helper()
	git(w.t, w.main, "tag", tag)
	git(w.t, w.main, "push", "--quiet", "--tags", "origin")
	w.release = tag
}
