// Package author is for whoever writes a plugin: it reads their folder, tries their tests, and
// shows and packs what comes out. It needs no server and no database.
package author

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// Manifest is what a folder has to have to be a plugin.
const Manifest = "plugin.yaml"

// Plugin is a file that Firstline would take, and the tests from its folder.
type Plugin struct {
	*file.File
	Raw   []byte
	Tests []Test
}

// Packed is what the file is called.
func (p Plugin) Packed() string { return p.ID + "-" + p.Version + ".json" }

// Open reads a folder, or a file that's packed already.
func Open(path string) (*Plugin, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("there's nothing at %s", domain.Visible(path))
	}
	if info.IsDir() {
		return folder(path)
	}
	raw, err := read(path)
	if err != nil {
		return nil, err
	}
	f, err := content.Read(raw)
	if err != nil {
		return nil, err
	}
	return &Plugin{File: f, Raw: raw}, nil
}

func read(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s can't be read", domain.Visible(path))
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, file.MaxSize+1))
	if err != nil {
		return nil, fmt.Errorf("%s can't be read", domain.Visible(path))
	}
	return raw, nil
}

func folder(dir string) (*Plugin, error) {
	if _, err := os.Stat(filepath.Join(dir, Manifest)); err != nil {
		return nil, fmt.Errorf("there's no %s in this folder. firstline plugin new <name> starts one", Manifest)
	}
	var problems file.Problems
	note := func(name string, err error) { problems = append(problems, name+": "+err.Error()) }
	manifest, err := mapping(dir, Manifest)
	if err != nil {
		return nil, file.Problems{Manifest + ": " + err.Error()}
	}
	offers, ok := manifest["content"].(map[string]any)
	if manifest["content"] == nil {
		offers, ok = map[string]any{}, true
	}
	books, listed := offers["runbooks"].([]any)
	// Something else in their place is for the check of the whole file to complain about.
	merge := ok && (listed || offers["runbooks"] == nil)
	written := len(books)
	names, err := inside(dir, "runbooks", ".md")
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		book, err := runbook(dir, name)
		if err != nil {
			note(name, err)
		}
		books = append(books, book)
	}
	if merge && len(names) > 0 {
		offers["runbooks"], manifest["content"] = books, offers
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		note(Manifest, errors.New("there's a value in it that JSON doesn't have"))
	}
	if len(problems) > 0 {
		return nil, problems
	}
	f, err := content.Read(raw)
	if err != nil {
		return nil, placed(err, written, names)
	}
	// Written from what was read, so the same folder makes the same bytes everywhere.
	raw, err = write(f)
	if err == nil {
		f, err = content.Read(raw)
	}
	if err != nil {
		return nil, err
	}
	p := &Plugin{File: f, Raw: raw}
	names, err = inside(dir, "tests", ".yaml", ".yml")
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		test, err := readTest(dir, name)
		if err != nil {
			note(name, err)
		}
		p.Tests = append(p.Tests, test)
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return p, nil
}

func write(f *file.File) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	err := e.Encode(f)
	return out.Bytes(), err
}

// placed names the runbook's own file instead of its number in the list.
func placed(err error, written int, names []string) error {
	problems, ok := errors.AsType[file.Problems](err)
	if !ok {
		return err
	}
	for i, problem := range problems {
		for n, name := range names {
			place := fmt.Sprintf("content.runbooks[%d]", written+n)
			if rest, ok := strings.CutPrefix(problem, place); ok {
				problems[i] = name + ": " + strings.TrimPrefix(rest, ".")
			}
		}
	}
	return problems
}

// inside lists the files of a folder in order.
func inside(dir, sub string, endings ...string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(dir, sub))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("the folder %s can't be read", sub)
	}
	var names []string
	for _, e := range entries {
		if e.Type().IsRegular() && !strings.HasPrefix(e.Name(), ".") && slices.Contains(endings, filepath.Ext(e.Name())) {
			names = append(names, sub+"/"+e.Name())
		}
	}
	return names, nil
}

// runbook reads the form that config files have as well.
func runbook(dir, name string) (map[string]any, error) {
	text, err := textOf(dir, name)
	if err != nil {
		return nil, err
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	head, body, closed := strings.Cut(rest, "\n---\n")
	if !ok || !closed {
		return nil, errors.New("start it with slug and title between two --- lines")
	}
	book, err := fromYAML("\n" + head)
	if err != nil {
		return nil, err
	}
	if _, ok := book["body"]; ok {
		return nil, errors.New("write the runbook under the second --- line instead of in body")
	}
	if _, ok := book["components"]; ok {
		return nil, errors.New("take out components, because those are different in every installation")
	}
	book["body"] = strings.TrimLeft(body, "\n")
	return book, nil
}

func textOf(dir, name string) (string, error) {
	raw, err := read(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		return "", err
	}
	if len(raw) > file.MaxContent {
		return "", errors.New("this is larger than a whole plugin can be, which is 256 KB")
	}
	// Some editors on Windows put a mark before the text, and end lines in their own way.
	return strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n"), nil
}

func mapping(dir, name string) (map[string]any, error) {
	text, err := textOf(dir, name)
	if err != nil {
		return nil, err
	}
	return fromYAML(text)
}

// fromYAML reads one mapping. YAML's anchors are refused, because a few lines of them can stand for
// gigabytes.
func fromYAML(text string) (map[string]any, error) {
	doc, err := parser.ParseBytes([]byte(text), 0)
	if wrong, ok := errors.AsType[yaml.Error](err); ok && wrong.GetToken() != nil {
		return nil, fmt.Errorf("line %d: %s", wrong.GetToken().Position.Line, domain.Visible(wrong.GetMessage()))
	} else if err != nil {
		return nil, errors.New("this isn't valid YAML")
	}
	if len(doc.Docs) != 1 || doc.Docs[0].Body == nil {
		return nil, errors.New("there has to be one YAML document in it")
	}
	root := doc.Docs[0].Body
	if _, ok := root.(*ast.MappingNode); !ok {
		return nil, errors.New("this has to be a list of keys with values")
	}
	var found anchors
	if ast.Walk(&found, root); found.line > 0 {
		return nil, fmt.Errorf("line %d: write this out, because anchors and aliases aren't allowed here", found.line)
	}
	out := map[string]any{}
	if err := yaml.NodeToValue(root, &out); err != nil {
		return nil, errors.New("this isn't valid YAML")
	}
	return out, nil
}

type anchors struct{ line int }

func (a *anchors) Visit(n ast.Node) ast.Visitor {
	switch n.(type) {
	case *ast.AnchorNode, *ast.AliasNode, *ast.MergeKeyNode:
		a.line = max(n.GetToken().Position.Line, 1)
	}
	if a.line > 0 {
		return nil
	}
	return a
}
