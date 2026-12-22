// Package targets is what a place to publish the status page to is made of. Every kind has a
// package of its own below this one, and internal/providers lists them.
package targets

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
)

// Target is one place with its settings. Its fields are the only settings a kind can have,
// because they're part of the API and of the config files.
type Target = domain.PublishTarget

// Definition is one kind of place. With the "credential" capability, people choose or enter
// a secret for it, the field secretName has its name, and Upload gets what's in it. Without it
// the secret is empty.
type Definition struct {
	integration.Info
	// Upload makes the place hold these files. It has to leave files alone that aren't
	// Firstline's own, and to cope with one before it that stopped halfway.
	Upload func(ctx context.Context, rt integration.Runtime, t Target, files Files, secret string) error
	// Example is a target with complete settings. It gets an empty folder to use if it
	// needs one.
	Example func(dir string) Target
	// ExampleSecret is what the example signs in with, with "private-value" in it.
	ExampleSecret string
}

// Providers holds every kind of place. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if why := d.problem(); why != "" {
		panic("invalid publish target: " + d.Kind + ": " + why)
	}
	Providers.Register(d.Info, d)
}

func (d Definition) problem() string {
	if d.Upload == nil || d.Example == nil {
		return "it needs Upload and an example"
	}
	if d.Has("credential") != (d.Display.Credential != nil) {
		return "credential needs the text for its form"
	}
	if d.Has("credential") != slices.ContainsFunc(d.Fields, func(f integration.Field) bool { return f.Name == "secretName" }) {
		return "credential needs the field secretName, and the other way round"
	}
	every := Target{Path: "x", Endpoint: "x", Region: "x", Bucket: "x", Prefix: "x", Repository: "x", Branch: "x", SecretName: "x"}
	raw, _ := json.Marshal(every) // strings always encode
	settings := map[string]any{}
	_ = json.Unmarshal(raw, &settings)
	for _, f := range d.Fields {
		if _, ok := settings[f.Name].(string); !ok || f.Name == "id" || f.Name == "kind" {
			return "there's no setting called " + f.Name
		}
	}
	return ""
}
