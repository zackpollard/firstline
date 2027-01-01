package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Everything that's promised to authors is in two files, so a change to it is seen in the review.
// Once a release has taken a family, lines may be added there and none may go. UPDATE=1 writes it.
func TestThePromiseToAuthors(t *testing.T) {
	limits := map[string]any{
		"requests": Requests, "requestSeconds": RequestTime / time.Second, "requestBody": RequestBody, "requestHeaders": RequestHeaders,
		"answer": AnswerSize, "answerHeaders": AnswerHeaders, "answers": AnswersSize, "calculatingSeconds": Calculating / time.Second,
		"returns": ReturnSize, "returnsEntries": ReturnEntries, "state": StateSize, "log": LogSize, "message": MessageSize, "headers": HeaderCount, "key": KeySize,
	}
	promised(t, "api.json", map[string]any{"format": Format, "limits": limits, "families": Families, "objects": Objects(), "types": Types, "globals": Globals})
	promised(t, "module.json", map[string]any{
		"limits": map[string]any{"module": ModuleSize, "memory": ModuleMemory},
		"export": ModuleExport, "from": ModuleImports, "imports": Imports, "objects": ModuleObjects(),
	})
}

func promised(t *testing.T, name string, what any) {
	t.Helper()
	got, err := json.MarshalIndent(what, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join("testdata", "1", name)
	if os.Getenv("UPDATE") != "" {
		if err := os.WriteFile(file, append(got, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(got)+"\n" {
		t.Error("the promise to authors changed. If that's meant, run this test with UPDATE=1 and look at the difference")
	}
}

// Whatever a type names is described here or is a part of TypeScript.
func TestTheReferenceIsComplete(t *testing.T) {
	known := map[string]bool{"Record": true, "ArrayBuffer": true, "Error": true}
	objects := append(Objects(), ModuleObjects()...)
	for _, o := range objects {
		if known[o.Name] {
			t.Errorf("%s is there twice", o.Name)
		}
		known[o.Name] = true
	}
	for _, ty := range Types {
		if known[ty.Name] || ty.Since == "" {
			t.Errorf("%+v", ty)
		}
		known[ty.Name] = true
	}
	name := regexp.MustCompile(`"[^"]*"|\b[A-Z]\w*`)
	check := func(where, ty string) {
		for _, n := range name.FindAllString(ty, -1) {
			if n[0] != '"' && !known[n] {
				t.Errorf("%s: nothing describes %s", where, n)
			}
		}
	}
	for _, ty := range Types {
		check(ty.Name, ty.Type)
	}
	for _, o := range objects {
		names := map[string]bool{}
		for _, k := range o.Keys {
			if k.Name == "" || k.Type == "" || k.Since == "" || names[k.Name] {
				t.Errorf("%s: %+v", o.Name, k)
			}
			names[k.Name] = true
			check(o.Name+"."+k.Name, k.Type)
		}
	}
	for _, f := range Families {
		if f.Since == "" || f.Doc == "" || f.Time == 0 || f.Code == 0 || f.Code > f.Time || len(f.Functions) == 0 || FamilyOf(f.Name) == nil {
			t.Errorf("%+v", f)
		}
		for _, fn := range f.Functions {
			if fn.Name == "" || fn.Since == "" || fn.Doc == "" {
				t.Errorf("%s: %+v", f.Name, fn)
			}
			for _, v := range []*Value{fn.In, fn.Out} {
				if v != nil {
					check(f.Name+"."+fn.Name, v.Type)
				}
			}
		}
	}
	for _, g := range Globals {
		if g.Since == "" || g.Type == "" {
			t.Errorf("%+v", g)
		}
		check(g.Name, g.Type)
		if strings.HasPrefix(g.Type, "class") {
			check(g.Name, g.Name)
		}
	}
	// A function that gets the context needs its type too.
	check("a function", "Context")
}
