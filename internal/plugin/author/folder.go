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
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/script"
	"github.com/zackpollard/firstline/internal/version"
)

const (
	// Manifest is what a folder has to have to be a plugin.
	Manifest = "plugin.yaml"
	// Code is what the plugin's code is in, if it has any. A crash names its lines like that too.
	Code = script.File
)

// Plugin is a file that Firstline would take, and the tests from its folder.
type Plugin struct {
	*file.File
	Raw   []byte
	Tests []Recorded
	// folder says that it's somebody's own, and not a file that anybody may have made.
	folder bool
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
	return Read(raw)
}

// Read reads a packed file.
func Read(raw []byte) (*Plugin, error) {
	f, err := parse(raw)
	if err != nil {
		return nil, err
	}
	return &Plugin{File: f, Raw: raw}, nil
}

// parse reads a file the way that Firstline does before it installs one.
func parse(raw []byte) (*file.File, error) {
	f, err := file.Read(raw, version.Version)
	if err != nil {
		return nil, err
	}
	return f, content.Check(f)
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
	if _, there := manifest["code"]; there {
		note(Manifest, errors.New("code: put it into "+Code+" beside this file"))
	}
	code, err := textOf(dir, Code, file.MaxCode)
	switch {
	case err == nil:
		manifest["code"] = code
	case !errors.Is(err, errNone):
		note(Code, err)
	}
	// A packed file must already say this when it's read for the first time.
	if monitors, _ := offers["monitors"].([]any); len(monitors) > 0 && manifest["needs"] == nil {
		manifest["needs"] = monitorsNeed(monitors)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		note(Manifest, errors.New("there's a value in it that JSON doesn't have"))
	}
	if len(problems) > 0 {
		return nil, problems
	}
	f, err := parse(raw)
	if err != nil {
		return nil, placed(err, written, names)
	}
	if err := needs(f); err != nil {
		return nil, err
	}
	// Written from what was read, so the same folder makes the same bytes everywhere.
	raw, err = write(f)
	if err == nil {
		f, err = parse(raw)
	}
	if err != nil {
		return nil, err
	}
	p := &Plugin{File: f, Raw: raw, folder: true}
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

// needs writes down the oldest Firstline that takes what the plugin has, so that an older one can say so. Once
// something in plugin/api is newer than its family, this has to look whether the code uses it.
func needs(f *file.File) error {
	for _, v := range f.Provides {
		since := api.FamilyOf(v.Family).Since
		if f.Needs == "" {
			f.Needs = since
		} else if file.Older(f.Needs+".0", since) {
			return file.Problems{fmt.Sprintf("needs: a plugin with a %s needs Firstline %s. Leave this out, and it's written for you", v.Family, since)}
		}
	}
	return nil
}

// monitorsNeed is file.Content.MonitorsNeed for what's written in the folder. Whatever can't be read is left for the
// reader of the file, which says what's wrong with it.
func monitorsNeed(written []any) string {
	var c file.Content
	for _, one := range written {
		var m file.Monitor
		if raw, err := json.Marshal(one); err == nil {
			_ = json.Unmarshal(raw, &m)
		}
		c.Monitors = append(c.Monitors, m)
	}
	return c.MonitorsNeed()
}

func write(f *file.File) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	err := e.Encode(f)
	return out.Bytes(), err
}

// placed names the file that a part of the plugin is in: a runbook's own instead of its number in the list, and
// the one with the code.
func placed(err error, written int, names []string) error {
	problems, ok := errors.AsType[file.Problems](err)
	if !ok {
		return err
	}
	for i, problem := range problems {
		if rest, ok := strings.CutPrefix(problem, "code: "); ok {
			problems[i] = Code + ": " + rest
		}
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
	text, err := textOf(dir, name, file.MaxContent)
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

var errNone = errors.New("it isn't there")

func textOf(dir, name string, most int) (string, error) {
	path := filepath.Join(dir, filepath.FromSlash(name))
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", errNone
	}
	raw, err := read(path)
	if err != nil {
		return "", err
	}
	if len(raw) > most {
		if most >= 1<<20 {
			return "", fmt.Errorf("this can have up to %d MB", most>>20)
		}
		return "", fmt.Errorf("this can have up to %d KB", most>>10)
	}
	// Some editors on Windows put a mark before the text, and end lines in their own way.
	return strings.ReplaceAll(strings.TrimPrefix(string(raw), "\ufeff"), "\r\n", "\n"), nil
}

func mapping(dir, name string) (map[string]any, error) {
	text, err := textOf(dir, name, file.MaxContent)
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

// exactNumbers refuses a number like 1.0, which YAML would pass on as 1. A monitor compares and shows it as the
// app wrote it.
func exactNumbers(dir, name string) error {
	text, err := textOf(dir, name, file.MaxContent)
	if err != nil {
		return err
	}
	doc, err := parser.ParseBytes([]byte(text), 0)
	if err != nil {
		return err
	}
	var found rounded
	if ast.Walk(&found, doc.Docs[0].Body); found.number != "" {
		return fmt.Errorf("line %d: the monitor compares %s as the app wrote it, and json can't keep that. Give this answer under text", found.line, found.number)
	}
	return nil
}

type rounded struct {
	line   int
	number string
}

func (r *rounded) Visit(n ast.Node) ast.Visitor {
	if f, ok := n.(*ast.FloatNode); ok && r.number == "" {
		if raw, err := json.Marshal(f.Value); err != nil || string(raw) != f.Token.Value {
			r.line, r.number = f.Token.Position.Line, f.Token.Value
		}
	}
	return r
}
