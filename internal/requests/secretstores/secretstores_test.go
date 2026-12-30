package secretstores_test

import (
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

func lockers(kind string) secretstores.Definition {
	return secretstores.Definition{
		Info: integration.Info{
			Kind: "acme." + kind, Name: "Acme " + kind, Description: "A test.",
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Number", Type: "text", Required: true}},
			Plugin:  &integration.PluginRef{ID: "acme", Name: "Acme", By: "Acme", Version: "1.0.0"},
		},
		Build: func(integration.Runtime, map[string]string) (secretstores.Store, error) { return nil, nil },
	}
}

// The server uses Build and Display.Key of every store without looking, so one of a plugin can't come without.
func TestAPluginsStoresAreComplete(t *testing.T) {
	t.Cleanup(func() { _ = secretstores.Replace("acme", nil) })
	good := []secretstores.Definition{lockers("lockers")}
	if err := secretstores.Check("acme", good); err != nil || secretstores.Providers.Known("acme.lockers") {
		t.Fatal("asking whether it would do changed something, or it won't do", err)
	}
	if err := secretstores.Replace("acme", good); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*secretstores.Definition){
		"without Build":        func(d *secretstores.Definition) { d.Build = nil },
		"without a key":        func(d *secretstores.Definition) { d.Display.Key = nil },
		"with an optional key": func(d *secretstores.Definition) { d.Display.Key.Required = false },
		"with an unnamed key":  func(d *secretstores.Definition) { d.Display.Key.Label = "" },
		"from another plugin":  func(d *secretstores.Definition) { d.Plugin.ID = "other" },
		"with a built-in name": func(d *secretstores.Definition) { d.Kind = "lockers" },
	} {
		bad := lockers("bad")
		change(&bad)
		list := []secretstores.Definition{lockers("fine"), bad}
		if secretstores.Check("acme", list) == nil || secretstores.Replace("acme", list) == nil {
			t.Error("it takes one", name)
		}
		if !secretstores.Providers.Known("acme.lockers") || secretstores.Providers.Known("acme.fine") {
			t.Fatal("a refused change left something behind", name)
		}
	}
	if e, ok := secretstores.Providers.Lookup("acme.lockers"); !ok || e.Provider.Build == nil {
		t.Error("whoever looks it up can't build it")
	}
}
