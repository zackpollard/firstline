package directory

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/publish/targets"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestDirectory(t *testing.T) {
	for _, shared := range []bool{false, true} {
		dir := t.TempDir()
		ctx := t.Context()
		if shared {
			must(t, os.WriteFile(filepath.Join(dir, "keep"), []byte("unrelated"), 0600))
		}
		files := targets.Files{"index.html": []byte("one"), "feed.xml": []byte("same"), "old/index.html": []byte("stale")}
		must(t, upload(ctx, dir, files))
		info, err := os.Stat(filepath.Join(dir, "feed.xml"))
		must(t, err)
		delete(files, "old/index.html")
		files["index.html"] = []byte("two")
		must(t, upload(ctx, dir, files))
		after, err := os.Stat(filepath.Join(dir, "feed.xml"))
		must(t, err)
		if !os.SameFile(info, after) {
			t.Fatal("rewrote identical file")
		}
		if _, err := os.Stat(filepath.Join(dir, "old/index.html")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "index.html"))
		must(t, err)
		if string(data) != "two" {
			t.Fatal(string(data))
		}
		if shared {
			data, err = os.ReadFile(filepath.Join(dir, "keep"))
			must(t, err)
			if string(data) != "unrelated" {
				t.Fatal(data)
			}
		}
		must(t, os.WriteFile(filepath.Join(dir, targets.ManifestName), []byte(`{"../other":""}`), 0600))
		if err := upload(ctx, dir, files); err == nil {
			t.Fatal("accepted unsafe path")
		}
	}
}

func TestDirectoryInterrupted(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	must(t, os.Symlink(outside, filepath.Join(dir, "external")))
	must(t, os.WriteFile(filepath.Join(dir, "stale"), []byte("partial"), 0600))
	must(t, os.WriteFile(filepath.Join(dir, targets.ManifestName), targets.Manifest{"stale": "", "index.html": ""}.Bytes(), 0600))
	files := targets.Files{"index.html": []byte("new")}
	must(t, upload(t.Context(), dir, files))
	if _, err := os.Stat(filepath.Join(dir, "stale")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := upload(t.Context(), dir, targets.Files{"external/escape": []byte("bad")}); err == nil {
		t.Fatal("followed symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// A container that mounts the directory holds on to the directory itself, not its name.
func TestDirectoryStaysTheSameDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site")
	must(t, upload(t.Context(), dir, targets.Files{"index.html": []byte("one")}))
	mounted, err := os.OpenRoot(dir)
	must(t, err)
	defer mounted.Close()
	must(t, upload(t.Context(), dir, targets.Files{"index.html": []byte("two")}))
	data, err := mounted.ReadFile("index.html")
	if err != nil || string(data) != "two" {
		t.Fatalf("a web server with the directory mounted sees %q, %v", data, err)
	}
}

func TestDirectoryIsReadableByAWebServer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site")
	must(t, upload(t.Context(), dir, targets.Files{"index.html": []byte("one"), "history/index.html": []byte("two")}))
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
	files := targets.Files{"index.html": []byte("status"), "style.css": []byte("css")}
	// Even the same bytes are theirs, and a later publish mustn't remove them.
	for _, first := range []targets.Files{files, {"index.html": []byte("my own site")}} {
		if err := upload(t.Context(), dir, first); err == nil || !strings.Contains(err.Error(), "index.html") {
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
	must(t, upload(t.Context(), dir, files))
	// The same goes for a file someone adds later.
	must(t, os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("mine"), 0600))
	files["robots.txt"] = []byte("ours")
	if err := upload(t.Context(), dir, files); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Fatal(err)
	}
}

func TestDirectoryKeepsAStaleFileSomeoneRewrote(t *testing.T) {
	dir := t.TempDir()
	must(t, upload(t.Context(), dir, targets.Files{"index.html": []byte("one"), "robots.txt": []byte("ours"), "old.html": []byte("ours")}))
	must(t, upload(t.Context(), dir, targets.Files{"index.html": []byte("one"), "robots.txt": []byte("ours")}))
	must(t, os.WriteFile(filepath.Join(dir, "robots.txt"), []byte("mine"), 0600))
	must(t, upload(t.Context(), dir, targets.Files{"index.html": []byte("one")}))
	if data, err := os.ReadFile(filepath.Join(dir, "robots.txt")); err != nil || string(data) != "mine" {
		t.Fatalf("%q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "old.html")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := upload(t.Context(), dir, targets.Files{"index.html": []byte("one"), "robots.txt": []byte("ours")}); err == nil || !strings.Contains(err.Error(), "robots.txt") {
		t.Fatal("took it back", err)
	}
}

func TestDamagedManifestSaysWhatToDo(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, targets.ManifestName), nil, 0600))
	err := upload(t.Context(), dir, targets.Files{"index.html": []byte("one")})
	if err == nil || !strings.Contains(err.Error(), targets.ManifestName) {
		t.Fatal(err)
	}
}
