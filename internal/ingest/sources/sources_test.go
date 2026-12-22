package sources_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

func TestRegisterRefusesWhatCannotWork(t *testing.T) {
	register := func(change func(*sources.Definition)) (why string) {
		before := sources.Providers
		sources.Providers = integration.Registry[sources.Definition]{}
		defer func() {
			sources.Providers = before
			if r := recover(); r != nil {
				why = fmt.Sprint(r)
			}
		}()
		d := sources.Definition{
			Info:    integration.Info{Kind: "test", Name: "Test", Description: "A test.", Docs: "docs/integrations.md"},
			Parse:   func(context.Context, sources.Request) ([]sources.Signal, error) { return nil, nil },
			Example: []byte("{}"),
		}
		change(&d)
		sources.Register(d)
		return ""
	}
	if why := register(func(*sources.Definition) {}); why != "" {
		t.Fatal(why)
	}
	for want, change := range map[string]func(*sources.Definition){
		"it needs Parse and an example":  func(d *sources.Definition) { d.Example = nil },
		"without the mapping capability": func(d *sources.Definition) { d.Fields = []integration.Field{{Name: "a", Label: "A"}} },
		"cookie isn't meant for it":      func(d *sources.Definition) { d.Headers = []string{"cookie"} },
	} {
		if why := register(change); !strings.Contains(why, want) {
			t.Errorf("%q instead of %q", why, want)
		}
	}
}
