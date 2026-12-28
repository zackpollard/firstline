package providers

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zackpollard/firstline/internal/"

// Both engines came before the interface and use more of Firstline. This is all of it, so that
// it can only get less. A new provider doesn't belong here.
var also = map[string][]string{
	// It runs tools for the model itself, and stores the conversation.
	"responder/engines/anthropic": {"clock", "core", "domain", "id", "redact", "responder/engines/internal/models", "responder/engines/internal/websearch", "store"},
	// It starts a program with Firstline's settings, and serves it the tools.
	"responder/engines/claudecode": {"clock", "config", "core", "domain", "redact", "responder/engines/internal/models", "responder/engines/internal/websearch", "runnerproto"},
}

// A provider that needs only its family's package and integration can be written without
// knowing the rest of Firstline, and could later run outside it.
func TestProvidersImportOnlyTheirFamily(t *testing.T) {
	listed := imports(t, "providers", false)
	families := map[string]string{"ingest/sources": "sourcestest", "paging/channels": "channelstest", "publish/targets": "targetstest", "responder/engines": "enginestest", "codehost": "codehosttest", "requests/secretstores": "secretstorestest", "monitor/importers": "importerstest"}
	for family, contract := range families {
		for _, dir := range folders(t, family) {
			if dir == family+"/"+contract || dir == "responder/engines/internal" {
				continue
			}
			if !slices.Contains(listed, dir) {
				t.Errorf("%s isn't registered in providers.go", dir)
			}
			for _, used := range imports(t, dir, false) {
				if used != "integration" && used != family && !slices.Contains(also[dir], used) {
					t.Errorf("%s imports %s", dir, used)
				}
			}
		}
	}
	for _, dir := range folders(t, "providers/examples") {
		used := imports(t, dir, true)
		if len(used) != 2 || !slices.Contains(used, "integration") {
			t.Errorf("%s imports %v, and an example should need only its family and integration", dir, used)
		}
		if slices.Contains(listed, dir) {
			t.Errorf("%s is only an example", dir)
		}
	}
}

func folders(t *testing.T, parent string) (out []string) {
	t.Helper()
	list, err := os.ReadDir(filepath.Join("..", filepath.FromSlash(parent)))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		if d.IsDir() {
			out = append(out, parent+"/"+d.Name())
		}
	}
	if len(out) == 0 {
		t.Errorf("%s has no providers", parent)
	}
	return out
}

// imports are the packages of Firstline that a folder's code uses.
func imports(t *testing.T, dir string, tests bool) (out []string) {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", filepath.FromSlash(dir), "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatal(dir, err)
	}
	for _, path := range paths {
		if !tests && strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range file.Imports {
			name, err := strconv.Unquote(i.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if used, ok := strings.CutPrefix(name, module); ok && !slices.Contains(out, used) {
				out = append(out, used)
			}
		}
	}
	return out
}
