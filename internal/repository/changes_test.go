package repository

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/repository/repotest"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestExactGitPatch(t *testing.T) {
	_, clk := storetest.New(t)
	box, _ := secretbox.New(strings.Repeat("s", 32))
	files := map[string]string{"no-newline": "one\ntwo", "empty-after": "old\n", "windows": "one\r\ntwo\r\n", "binary": "a\x00b", "huge": strings.Repeat("a", maxFile+1), "long-line": strings.Repeat("x", 40000) + "a", "hidden": "a", "repeat": "aaa"}
	remote := repotest.Start(t, "test", files)
	v, err := remote.Input.Apply(box, domain.Repository{})
	if err != nil {
		t.Fatal(err)
	}
	v.Changes = &domain.ChangeSettings{Branch: "main", Paths: []string{"*"}}
	v.Hidden = []string{"hidden"}
	s := New(nil, box, clk, t.TempDir())
	for _, name := range []string{"binary", "huge", "hidden", "long-line", "repeat"} {
		find := "a"
		if name == "repeat" {
			find = "aa"
		}
		raw, _ := json.Marshal(map[string]any{"edits": []any{map[string]string{"path": name, "find": find, "replace": "new"}}})
		if _, err = s.ChangeBase(t.Context(), v, &domain.ChangePatch{Files: map[string]domain.ChangeFile{}}, raw); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	raw := json.RawMessage(`{"edits":[{"path":"no-newline","find":"two","replace":"three"},{"path":"empty-after","find":"old\n","replace":""},{"path":"windows","find":"one","replace":"first"}]}`)
	p := domain.ChangePatch{Files: map[string]domain.ChangeFile{}}
	if _, err = s.ChangeBase(t.Context(), v, &p, raw); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, f := range p.Files {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(f.Before), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), "git", "apply", "-")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(p.Diff)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", data, err, p.Diff)
	}
	for name, f := range p.Files {
		got, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(got) != f.After {
			t.Fatalf("wrong contents for %s after git apply", name)
		}
	}
}

func TestAProposalLeavesTheCopyToReadFrom(t *testing.T) {
	db, clk := storetest.New(t)
	box, _ := secretbox.New(strings.Repeat("s", 32))
	remote := repotest.Start(t, "test", map[string]string{"app.yaml": "port: 9000\n"})
	v, err := remote.Input.Apply(box, domain.Repository{})
	if err != nil {
		t.Fatal(err)
	}
	v.Changes = &domain.ChangeSettings{Branch: "other", Paths: []string{"*"}}
	if err = db.PutRepository(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	s := New(db, box, clk, t.TempDir())
	propose := func() (string, error) {
		p := domain.ChangePatch{Files: map[string]domain.ChangeFile{}}
		_, err := s.ChangeBase(t.Context(), v, &p, json.RawMessage(`{"edits":[{"path":"app.yaml","find":"8080","replace":"8081"}]}`))
		return p.Diff, err
	}
	read := func(want ...string) {
		t.Helper()
		out, err := s.Call(t.Context(), "repo_read", json.RawMessage(`{"path":"app.yaml"}`), "")
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range append(want, "port: 9000") {
			if !strings.Contains(out.Output, w) {
				t.Errorf("no %q in %q", w, out.Output)
			}
		}
	}
	read()
	remote.Offline.Store(true)
	if _, err := propose(); err == nil {
		t.Error("proposed a change to files that couldn't be fetched")
	}
	clk.Advance(time.Minute)
	read("1m0s old")
	remote.Offline.Store(false)
	if diff, err := propose(); err != nil || !strings.Contains(diff, "+port: 8081") {
		t.Error(diff, err)
	}
	remote.Offline.Store(true)
	read("1m0s old")
}
