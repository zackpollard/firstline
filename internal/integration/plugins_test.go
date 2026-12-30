package integration_test

import (
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
)

// brought is a provider as a plugin would have it.
func brought(plugin, kind string, provider int) integration.Entry[int] {
	i := integration.Info{Kind: plugin + "." + kind, Name: "Acme " + kind, Description: "A test.",
		Plugin: &integration.PluginRef{ID: plugin, Name: "Acme things", By: "Acme", Version: "1.0.0"}}
	return integration.Entry[int]{Info: i, Provider: provider}
}

func kindsOf(r *integration.Registry[int]) (out []string) {
	for _, e := range r.List() {
		out = append(out, e.Kind)
	}
	return out
}

func TestPluginsComeAndGo(t *testing.T) {
	var r integration.Registry[int]
	r.Register(example("bell"), 1)
	r.Register(example("door"), 2)
	first := brought("zeta", "bell", 3)
	first.Order = -10
	first.Capabilities = []integration.Capability{{Name: "receipt"}}
	for _, list := range [][]integration.Entry[int]{{first}, {brought("acme", "old", 4)}, {brought("acme", "two", 5), brought("acme", "one", 6)}} {
		if err := r.Replace(list[0].Plugin.ID, list); err != nil {
			t.Fatal(err)
		}
		list[0] = brought("acme", "changed", 0) // the list is the caller's, and what's in the registry isn't
	}
	// Nobody finds a plugin's before one that Firstline has, whatever its place says.
	if got := kindsOf(&r); !slices.Equal(got, []string{"bell", "door", "acme.two", "acme.one", "zeta.bell"}) {
		t.Error(got)
	}
	if !slices.Equal(r.Enum(), []any{"bell", "door"}) || !slices.Equal(r.With("receipt"), []string{"zeta.bell"}) {
		t.Error(r.Enum(), r.With("receipt"))
	}
	if e, ok := r.Lookup("acme.one"); !ok || e.Provider != 6 || !r.Known("acme.two") || r.Known("acme.old") || r.Known("one") {
		t.Error("the plugin's providers weren't replaced", e)
	}
	if err := r.Replace("acme", nil); err != nil || !slices.Equal(kindsOf(&r), []string{"bell", "door", "zeta.bell"}) {
		t.Error("the plugin isn't gone, or another one is", kindsOf(&r), err)
	}
}

// A plugin says all of this about itself, and nothing in it may stop the server or pass for
// something else.
func TestPluginsAreChecked(t *testing.T) {
	var r integration.Registry[int]
	named := example("bell")
	named.Name, named.Display.Label = "Loud bell", "Bell"
	r.Register(named, 1)
	if err := r.Replace("acme", []integration.Entry[int]{brought("acme", "good", 2)}); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*integration.Entry[int]){
		"a built-in kind":             func(e *integration.Entry[int]) { e.Kind = "bell" },
		"another plugin's kind":       func(e *integration.Entry[int]) { e.Kind = "acme-two.bell" },
		"two dots":                    func(e *integration.Entry[int]) { e.Kind = "acme.a.b" },
		"no kind":                     func(e *integration.Entry[int]) { e.Kind = "acme." },
		"another plugin":              func(e *integration.Entry[int]) { *e = brought("other", "bell", 0) },
		"no plugin":                   func(e *integration.Entry[int]) { e.Plugin = nil },
		"nobody who made it":          func(e *integration.Entry[int]) { e.Plugin.By = " " },
		"an author who can't be read": func(e *integration.Entry[int]) { e.Plugin.By = "Acme\u202e" },
		"no name":                     func(e *integration.Entry[int]) { e.Name = "" },
		"a line break in the name":    func(e *integration.Entry[int]) { e.Name = "Acme\nPlugin by Firstline" },
		"a built-in name":             func(e *integration.Entry[int]) { e.Name = "loud  BELL" },
		"a built-in label":            func(e *integration.Entry[int]) { e.Name = "bell" },
		"a label like a name":         func(e *integration.Entry[int]) { e.Display.Label = "Loud bell" },
		"a hidden difference":         func(e *integration.Entry[int]) { e.Name = "Loud\u200b bell" },
		"a letter without a shape":    func(e *integration.Entry[int]) { e.Name = "Loud bell\u3164" },
		"a pattern that isn't one": func(e *integration.Entry[int]) {
			e.Fields = []integration.Field{{Name: "a", Label: "A", Type: "text", Pattern: "("}}
		},
		"a key's pattern": func(e *integration.Entry[int]) {
			e.Display.Key = &integration.Field{Name: "key", Label: "Key", Type: "text", Pattern: "("}
		},
		"a field without a form": func(e *integration.Entry[int]) {
			e.Fields = []integration.Field{{Name: "a", Label: "A", Type: "strings"}}
		},
		"a secret that isn't marked": func(e *integration.Entry[int]) {
			e.Fields = []integration.Field{{Name: "a", Label: "A", Type: "secret"}}
		},
		"an unknown icon": func(e *integration.Entry[int]) { e.Display.Icon = "rocket" },
	} {
		bad := brought("acme", "bad", 3)
		change(&bad)
		list := []integration.Entry[int]{brought("acme", "fine", 4), bad}
		if r.Check("acme", list) == nil || r.Replace("acme", list) == nil {
			t.Error("it takes one with", name)
		}
		if got := kindsOf(&r); !slices.Equal(got, []string{"bell", "acme.good"}) {
			t.Fatalf("%s: a refused change left %v", name, got)
		}
	}
	if err := r.Check("acme", []integration.Entry[int]{brought("acme", "better", 3)}); err != nil || r.Known("acme.better") || !r.Known("acme.good") {
		t.Error("asking whether it would do changed something, or it won't do", kindsOf(&r), err)
	}
	if err := r.Replace("acme", []integration.Entry[int]{brought("acme", "twin", 3), brought("acme", "twin", 4)}); err == nil {
		t.Error("it takes the same kind twice")
	}
	for _, i := range []integration.Info{example("acme.bell"), brought("acme", "bell", 0).Info} {
		if !panics(func() { r.Register(i, 5) }) {
			t.Error("a kind with a dot came in as a built-in one")
		}
	}
}

// Alerts and pages look a kind up while an admin updates its plugin.
func TestAChangeIsSeenAsAWhole(t *testing.T) {
	var r integration.Registry[int]
	r.Register(example("bell"), 0)
	put := func(plugin string, version int) {
		if err := r.Replace(plugin, []integration.Entry[int]{brought(plugin, "one", version), brought(plugin, "two", version)}); err != nil {
			t.Error(err)
		}
	}
	plugins := []string{"acme", "zeta"}
	for _, p := range plugins {
		put(p, 0)
	}
	var writers, readers sync.WaitGroup
	stop := make(chan struct{})
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				list := r.List()
				if len(list) != 5 || list[1].Provider != list[2].Provider || list[3].Provider != list[4].Provider || !strings.HasPrefix(list[3].Kind, "zeta.") {
					t.Error("half of a change", kindsOf(&r))
					return
				}
				if _, ok := r.Lookup("acme.two"); !ok {
					t.Error("a kind was gone for a moment")
					return
				}
			}
		})
	}
	for _, p := range plugins {
		writers.Go(func() {
			for version := range 500 {
				put(p, version)
			}
		})
	}
	writers.Wait()
	close(stop)
	readers.Wait()
	for _, kind := range []string{"acme.one", "zeta.two"} {
		if e, _ := r.Lookup(kind); e.Provider != 499 {
			t.Error("one change undid another", kind, e.Provider)
		}
	}
}
