// Package secretstores is what a place that people keep secrets in is made of. Every kind has a
// package of its own below this one, and internal/providers lists them.
package secretstores

import (
	"context"
	"fmt"

	"github.com/zackpollard/firstline/internal/integration"
)

// Store is one store with its settings. It's opened for one request or one test and then
// dropped, so it can sign in once and keep what it got. Two calls never run at the same time.
// Errors go to the responder, so they say in fixed words what went wrong.
//
// One that holds on to something, such as a process, is an io.Closer too. It's closed once, before
// the request is sent, and also when it was only opened to find out whether its settings work.
type Store interface {
	// Check signs in, or finds out in another way that the settings work. It reads no secret.
	Check(ctx context.Context) error
	// List returns what there is to choose from, without any value.
	List(ctx context.Context) ([]StoreKey, error)
	// Fetch returns the value of one secret as an app needs it, or "" when the store has none
	// or doesn't show it. The key passed CheckKey.
	Fetch(ctx context.Context, key string) (string, error)
}

// StoreKey is the key of a secret, or how the keys in a folder or an item begin.
type StoreKey struct {
	// Key is what to enter for it, or how that begins.
	Key string `json:"key"`
	// Name is what people call it, if the key doesn't say that.
	Name string `json:"name,omitempty"`
}

// Definition is one kind of secret store. The fields marked as secret are its login. Firstline
// seals them and never shows them again. The login stays when other settings change, unless
// it's one of the type "url" or in Leads, because it could go to somebody else's server then.
//
// Display.Key is the field for a key. A store decides what a key looks like, such as a name, an
// ID or a path with a field and a version, and Pattern refuses what can't be one.
type Definition struct {
	integration.Info
	// Build makes a store from settings that passed Info.Check, with the defaults filled in. It
	// calls nobody. An error from integration.Invalid is for what the fields can't express, such
	// as two ways to sign in at once.
	Build func(integration.Runtime, map[string]string) (Store, error)
	// Plain writes a key the one way that all spellings of it share. Only a store that takes more
	// than one has it. That's how Firstline knows a key that somebody said no to before. Upper and
	// lower case make no difference there anyway.
	Plain func(key string) string
	// Leads are the fields besides those of the type "url" that say where the login goes, such as
	// a region in the name of the server. The login has to be entered again when one changes.
	Leads []string
	// Example is complete settings, with "private-value" in each secret.
	Example map[string]string
	// ExampleKey is a key in it, and NotKeys are some that it has to refuse.
	ExampleKey string
	NotKeys    []string
}

// Providers holds every kind of secret store. internal/providers fills it.
var Providers integration.Registry[Definition]

func Register(d Definition) {
	if err := d.complete(); err != nil {
		panic(err.Error())
	}
	Providers.Register(d.Info, d)
}

// Check says why Replace would refuse these, and changes nothing.
func Check(plugin string, all []Definition) error {
	entries, err := entries(all)
	if err != nil {
		return err
	}
	return Providers.Check(plugin, entries)
}

// Replace makes these the secret stores of a plugin, in place of the ones it had. After an error
// it's still the old ones.
func Replace(plugin string, all []Definition) error {
	entries, err := entries(all)
	if err != nil {
		return err
	}
	return Providers.Replace(plugin, entries)
}

func entries(all []Definition) ([]integration.Entry[Definition], error) {
	var out []integration.Entry[Definition]
	for _, d := range all {
		if err := d.complete(); err != nil {
			return nil, err
		}
		out = append(out, integration.Entry[Definition]{Info: d.Info, Provider: d})
	}
	return out, nil
}

// complete says what a secret store needs besides what every provider does.
func (d Definition) complete() error {
	if d.Build == nil {
		return fmt.Errorf("invalid secret store: %s: it needs Build", d.Kind)
	}
	if k := d.Display.Key; k == nil || k.Name != "key" || k.Label == "" || k.Type != "text" || !k.Required {
		return fmt.Errorf("invalid secret store: %s: it needs Display.Key, a required text called key, with a label", d.Kind)
	}
	return nil
}

// CheckKey says what's wrong with a key.
func (d Definition) CheckKey(key string) error {
	if _, why := (integration.Info{Fields: []integration.Field{*d.Display.Key}}).Check(map[string]string{"key": key}); why != "" {
		return integration.Invalid("key", "%s", why)
	}
	return nil
}

// Open makes a store from saved settings and its login, or says what's wrong with them.
func (d Definition) Open(rt integration.Runtime, settings map[string]string) (Store, error) {
	cfg := d.Complete(settings)
	if field, why := d.Check(cfg); why != "" {
		return nil, integration.Invalid(field, "%s", why)
	}
	st, err := d.Build(rt, cfg)
	if err == nil {
		return st, nil
	}
	// An invalid setting is shown as it is, so one that repeats the login is left out altogether.
	if safe := integration.Conceal(err, d.Secrets(cfg)...); safe.Error() != err.Error() {
		err = integration.Invalid("config", "%s", safe)
	}
	return nil, err
}
