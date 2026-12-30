package requests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	_ "github.com/zackpollard/firstline/internal/providers"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// shelf is a store unlike Infisical. It's on this machine, and only the cellar needs a login.
type shelf map[string]string

var (
	// onShelf is what a test finds there, and labels are the keys on it.
	onShelf func(key string) (string, error)
	labels  []secretstores.StoreKey
	// listUntil is how long the last list could have taken.
	listUntil time.Time
	// lit is how many shelves have their light on.
	lit       int
	shelfTurn sync.Mutex // for tests that fill it on both databases at the same time
)

func (s shelf) Close() error {
	if s["light"] == "off" {
		lit = -100 // twice
	}
	s["light"] = "off"
	lit--
	return errors.New("the switch is broken, and long-enough is written on it")
}

func (s shelf) Check(context.Context) error {
	_, err := onShelf("")
	return err
}

func (s shelf) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	listUntil, _ = ctx.Deadline()
	if s["room"] == "cellar" {
		return nil, errors.New("it's too dark to see in there with " + s["pass"])
	}
	return labels, nil
}

func (s shelf) Fetch(_ context.Context, key string) (string, error) {
	if s["light"] == "off" {
		return "", errors.New("it's too dark")
	}
	return onShelf(key)
}

func init() {
	secretstores.Register(secretstores.Definition{
		Info: integration.Info{
			Kind: "shelf", Name: "Shelf", Description: "A shelf.", Docs: "docs/integrations.md",
			Fields: []integration.Field{
				{Name: "room", Label: "Room", Type: "select", Options: []string{"hall", "cellar"}, Default: "hall"},
				{Name: "door", Label: "Door", Type: "url", Default: "https://front.example"},
				{Name: "floor", Label: "Floor", Type: "text"},
				{Name: "pass", Label: "Pass", Type: "secret", Secret: true},
			},
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Place", Type: "text", Required: true, Pattern: "^[0-9]/[a-z]$"}},
		},
		Leads: []string{"floor"},
		Build: func(_ integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
			if cfg["room"] == "cellar" && cfg["pass"] == "" {
				return nil, integration.Invalid("pass", "the cellar is locked")
			}
			if strings.Contains(cfg["pass"], " ") {
				return nil, integration.Invalid("pass", "there's a space in %s", cfg["pass"])
			}
			lit++
			return shelf(maps.Clone(cfg)), nil
		},
	})
}

func shelves(t *testing.T) Service {
	t.Helper()
	box, err := secretbox.New(strings.Repeat("x", 32))
	if err != nil {
		t.Fatal(err)
	}
	db, _ := storetest.New(t)
	onShelf = func(string) (string, error) { return "long-enough", nil }
	labels = []secretstores.StoreKey{{Key: "2/b", Name: "Pears"}, {Key: "9/a", Name: "Apples"}, {Key: "1/"}}
	lit = 0
	return Service{DB: db, Box: box, Log: slog.New(slog.DiscardHandler)}
}

// keep saves one store and returns what's stored then.
func keep(t *testing.T, s Service, config map[string]string) (Settings, error) {
	t.Helper()
	old, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(t.Context(), domain.System, old, Catalog{Stores: []SecretStore{{Name: "keys", Kind: "shelf", Config: config}}}); err != nil {
		return old, err
	}
	v, err := s.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v, nil
}

func TestStoreWithoutALogin(t *testing.T) {
	s := shelves(t)
	v, err := keep(t, s, map[string]string{"room": ""})
	if err != nil || !maps.Equal(v.Stores[0].Config, map[string]string{"room": "hall", "door": "https://front.example"}) || v.LoginEnc["keys"] != "" {
		t.Fatal("want the defaults, and no login", v, err)
	}
	found, err := s.Test(t.Context(), domain.System, "keys")
	if err != nil || !slices.Equal(found, []secretstores.StoreKey{{Key: "1/"}, {Key: "9/a", Name: "Apples"}, {Key: "2/b", Name: "Pears"}}) {
		t.Error(found, err)
	}
	if got, err := s.fetch(t.Context(), v, map[string]*openStore{}, "keys", "2/b"); err != nil || got != "long-enough" {
		t.Error(got, err)
	}
	if _, err := s.fetch(t.Context(), v, map[string]*openStore{}, "keys", "../2/b"); err == nil {
		t.Error("asked for something that isn't a key")
	}
	_, err = s.Save(t.Context(), domain.System, v, Catalog{Stores: v.Stores, Secrets: []RequestSecret{{Name: "pear", Store: "keys", Key: "2-b"}}})
	if invalid, ok := errors.AsType[*domain.InvalidError](err); !ok || !strings.HasPrefix(invalid.Message, "pear: key: ") {
		t.Error("want the secret's name with it:", err)
	}
}

func TestLoginStaysWithItsAddress(t *testing.T) {
	const pass = "open-sesame-22"
	s := shelves(t)
	if _, err := keep(t, s, map[string]string{"room": "cellar"}); err == nil || err.Error() != "pass: the cellar is locked" {
		t.Error(err)
	}
	// The API shows what an invalid setting is about, whatever is around it.
	_, err := keep(t, s, map[string]string{"room": "cellar", "pass": "open sesame 22"})
	if invalid, ok := errors.AsType[*domain.InvalidError](err); !ok || strings.Contains(invalid.Error()+err.Error(), "sesame") {
		t.Error("it repeats the login:", err)
	}
	v, err := keep(t, s, map[string]string{"room": "cellar", "pass": pass})
	if err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(v); strings.Contains(string(raw), pass) || v.LoginEnc["keys"] == "" {
		t.Error("the login isn't sealed", string(raw))
	}
	// The default is the same address, whether it's written out or not.
	again, err := keep(t, s, map[string]string{"room": "cellar", "door": "https://front.example"})
	if err != nil || again.LoginEnc["keys"] != v.LoginEnc["keys"] {
		t.Error("lost the login", err)
	}
	if _, err := keep(t, s, map[string]string{"room": "cellar", "door": "https://back.example"}); err == nil {
		t.Error("the login went to another address")
	}
	if _, err := keep(t, s, map[string]string{"room": "cellar", "floor": "2"}); err == nil {
		t.Error("the login went to where another setting leads")
	}
	if hall, err := keep(t, s, map[string]string{"room": "hall"}); err != nil || hall.LoginEnc["keys"] != v.LoginEnc["keys"] {
		t.Error("lost the login with a setting that leads nowhere else", err)
	}
	if again, err = keep(t, s, map[string]string{"room": "cellar"}); err != nil {
		t.Fatal(err)
	}

	_, err = s.Test(t.Context(), domain.System, "keys")
	if err == nil || !strings.HasPrefix(err.Error(), "the login for store keys works, but its keys could not be listed: ") || strings.Contains(err.Error(), pass) {
		t.Error(err)
	}
	onShelf = func(string) (string, error) { return "", errors.New("nobody opens with " + pass) }
	_, err = s.Test(t.Context(), domain.System, "keys")
	if err == nil || !strings.HasPrefix(err.Error(), "could not sign in to store keys: ") || strings.Contains(err.Error(), pass) {
		t.Error(err)
	}
	if _, err = s.fetch(t.Context(), again, map[string]*openStore{}, "keys", "2/b"); err == nil || !strings.HasPrefix(err.Error(), "could not read from store keys: ") || strings.Contains(err.Error(), pass) {
		t.Error(err)
	}
	onShelf = func(string) (string, error) { return "", nil }
	if _, err = s.fetch(t.Context(), again, map[string]*openStore{}, "keys", "2/b"); err == nil || !strings.Contains(err.Error(), "it didn't show the value") {
		t.Error(err)
	}
}

// A store can hold on to a process, so each one that's opened is closed, whatever goes wrong with it.
// The secrets of one request come from one store, which is closed by the time the request is sent.
func TestStoresAreClosed(t *testing.T) {
	var sent int
	address, host := serve(t, func(_ http.ResponseWriter, r *http.Request) {
		sent++
		if lit != 0 || r.Header.Get("X-Key") != "long-enough" || r.Header.Get("X-Other") != "long-enough" {
			t.Error("sent with", r.Header, "and still open:", lit)
		}
	})
	s := shelves(t)
	var logs bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&logs, nil))
	closed := func(what string) {
		t.Helper()
		if lit != 0 {
			t.Errorf("%s: %d are still open", what, lit)
		}
		lit = 0
	}
	ctx := t.Context()
	keys := SecretStore{Name: "keys", Kind: "shelf", AskForKeys: true}
	if err := s.CheckStore(keys); err != nil {
		t.Error(err)
	}
	closed("checked")
	saved, err := s.Save(ctx, domain.System, Settings{}, Catalog{Stores: []SecretStore{keys},
		Secrets: []RequestSecret{
			{Name: "pear", Store: "keys", Key: "2/b", Hosts: []string{host}, Runners: []string{"web-1"}},
			{Name: "apple", Store: "keys", Key: "9/a", Hosts: []string{host}, Runners: []string{"web-1"}},
		},
		Requests: []Request{{Name: "fruit", Method: "GET", Class: "read", Description: "Fruit", URL: address, Headers: map[string]string{"X-Key": "{{secret.pear}}", "X-Other": "{{secret.apple}}"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	closed("saved")

	const bindings = `"secrets":"TOKEN=pear, FIRSTLINE_SECRET_OTHER=apple"`
	command := func() error {
		v, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		access, err := s.CommandAccess(ctx, v, "web-1", script(t, bindings))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.CommandValues(ctx, domain.ToolCall{ID: "call", Actor: domain.System}, "web-1", script(t, fmt.Sprintf(`"_secretVersion":%q,%s`, access.Version, bindings)))
		return err
	}
	find := func() error {
		v, err := s.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		version, err := v.AskingVersion("keys")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := onShelf(""); err != nil {
			labels = nil
		}
		found, err := s.Find(ctx, domain.ToolCall{ID: "call", Actor: domain.System}, "keys", "pears", version)
		if err == nil && len(found.Keys) == 0 {
			err = errors.New("nothing there")
		}
		return err
	}
	for name, use := range map[string]func() error{
		"test":    func() error { _, err := s.Test(ctx, domain.System, "keys"); return err },
		"request": func() error { _, err := s.Try(ctx, domain.System, "try", "fruit", saved.Revision, nil); return err },
		"command": command,
		"search":  find,
	} {
		onShelf = func(string) (string, error) { return "long-enough", nil }
		if err := use(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		closed(name)
		onShelf = func(string) (string, error) { return "", errors.New("it fell down") }
		if err := use(); err == nil {
			t.Errorf("%s: nothing went wrong", name)
		}
		closed("failed " + name)
	}
	if sent != 1 {
		t.Error("sent", sent)
	}
	if got := logs.String(); !strings.Contains(got, "Could not close a secret store") || strings.Contains(got, "long-enough") {
		t.Error(got)
	}
}

// A store of a kind that another version had stays as it is while other things change.
func TestStoreOfAnUnknownKind(t *testing.T) {
	var sent atomic.Int32
	address, host := serve(t, func(http.ResponseWriter, *http.Request) { sent.Add(1) })
	s := shelves(t)
	left := Settings{
		Catalog: Catalog{
			Stores:  []SecretStore{{Name: "keys", Kind: "gone", Config: map[string]string{"path": "jobs"}}},
			Secrets: []RequestSecret{{Name: "queue", Store: "keys", Key: "any/thing#goes", Hosts: []string{host}}},
			Requests: []Request{
				{Name: "jobs", Method: "GET", Class: "read", Description: "Jobs", URL: address, Headers: map[string]string{"X-Key": "{{secret.queue}}"}},
				{Name: "plain", Method: "GET", Class: "read", Description: "Plain", URL: address},
			},
		},
		LoginEnc: map[string]string{"keys": "sealed"},
	}
	next := left.Catalog
	next.Secrets = append(slices.Clone(next.Secrets), RequestSecret{Name: "other", Store: "keys", Key: "more"})
	saved, err := s.Save(t.Context(), domain.System, left, next)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.Load(t.Context())
	if err != nil || !Same(v.Stores, left.Stores) || v.LoginEnc["keys"] != "sealed" {
		t.Error("the store changed", v, err)
	}

	const missing = `this version of Firstline has no secret store called "gone"`
	if _, err := s.Test(t.Context(), domain.System, "keys"); err == nil || err.Error() != missing {
		t.Error(err)
	}
	if _, err := s.Try(t.Context(), domain.System, "try", "jobs", saved.Revision, nil); err == nil || err.Error() != "could not read from store keys: "+missing || sent.Load() != 0 {
		t.Error(err, sent.Load())
	}
	if _, err := s.Try(t.Context(), domain.System, "try", "plain", saved.Revision, nil); err != nil || sent.Load() != 1 {
		t.Error("a request that doesn't need the store fails with it", err)
	}

	for name, st := range map[string]SecretStore{
		"changed": {Name: "keys", Kind: "gone", Config: map[string]string{"path": "all"}},
		"new":     {Name: "more", Kind: "gone", Config: map[string]string{"path": "jobs"}},
	} {
		_, err := s.Save(t.Context(), domain.System, v, Catalog{Stores: []SecretStore{st}})
		if _, ok := errors.AsType[*domain.UnknownKindError](err); !ok {
			t.Error(name, err)
		}
	}
	if _, err := s.Save(t.Context(), domain.System, v, Catalog{}); err != nil {
		t.Error(fmt.Errorf("it can't be removed: %w", err))
	}
}

// Somebody who takes the ID of a plugin gets nothing that was entered for it.
func TestLoginBelongsToItsPlugin(t *testing.T) {
	const kind, pass = "acme-lineage.shelf", "open-sesame-22"
	provide := func(lineage string) {
		t.Helper()
		e, _ := secretstores.Providers.Lookup("shelf")
		d := e.Provider
		d.Kind, d.Name, d.Plugin = kind, "Acme shelf", &integration.PluginRef{ID: "acme-lineage", Name: "Acme", By: "Acme", Version: "1.0.0", Lineage: lineage}
		if err := secretstores.Replace("acme-lineage", []secretstores.Definition{d}); err != nil {
			t.Fatal(err)
		}
	}
	defer func() { _ = secretstores.Replace("acme-lineage", nil) }()
	s := shelves(t)
	provide("one")
	keys := SecretStore{Name: "keys", Kind: kind, Config: map[string]string{"room": "cellar", "pass": pass}}
	if _, err := s.Save(t.Context(), domain.System, Settings{}, Catalog{Stores: []SecretStore{keys}}); err != nil {
		t.Fatal(err)
	}
	load := func() Settings {
		t.Helper()
		v, err := s.Load(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	fetch := func() error {
		_, err := s.fetch(t.Context(), load(), map[string]*openStore{}, "keys", "2/b")
		return err
	}
	if err := fetch(); err != nil {
		t.Fatal(err)
	}

	provide("two")
	if err := fetch(); err == nil || err.Error() != "could not read from store keys: enter its login again" {
		t.Error("another plugin opened the login:", err)
	}
	// It doesn't get in the way of anything else, and it's still there for the plugin it belongs to.
	v := load()
	next := v.Catalog
	next.Secrets = []RequestSecret{{Name: "pear", Store: "keys", Key: "2/b"}}
	if _, err := s.Save(t.Context(), domain.System, v, next); err != nil {
		t.Error(err)
	}
	other := load()
	next.Stores = []SecretStore{{Name: "keys", Kind: kind, Config: map[string]string{"room": "cellar", "door": "https://front.example"}, AskForKeys: true}}
	if _, err := s.Save(t.Context(), domain.System, other, next); err == nil || err.Error() != "config: enter the login of keys again" {
		t.Error(err)
	}
	provide("one")
	if err := fetch(); err != nil {
		t.Error("the first plugin lost its login:", err)
	}
	provide("two")
	next.Stores[0].Config["pass"] = pass
	if _, err := s.Save(t.Context(), domain.System, load(), next); err != nil {
		t.Error(err)
	}
	if err := fetch(); err != nil {
		t.Error(err)
	}
}
