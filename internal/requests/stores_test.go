package requests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// onShelf is what a test finds there, and labels are the keys on it.
var (
	onShelf func(key string) (string, error)
	labels  []secretstores.StoreKey
	// listUntil is how long the last list could have taken.
	listUntil time.Time
	shelfTurn sync.Mutex // for tests that fill it on both databases at the same time
)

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

func (s shelf) Fetch(_ context.Context, key string) (string, error) { return onShelf(key) }

func init() {
	secretstores.Register(secretstores.Definition{
		Info: integration.Info{
			Kind: "shelf", Name: "Shelf", Description: "A shelf.", Docs: "docs/integrations.md",
			Fields: []integration.Field{
				{Name: "room", Label: "Room", Type: "select", Options: []string{"hall", "cellar"}, Default: "hall"},
				{Name: "door", Label: "Door", Type: "url", Default: "https://front.example"},
				{Name: "pass", Label: "Pass", Type: "secret", Secret: true},
			},
			Display: integration.Display{Key: &integration.Field{Name: "key", Label: "Place", Type: "text", Required: true, Pattern: "^[0-9]/[a-z]$"}},
		},
		Build: func(_ integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
			if cfg["room"] == "cellar" && cfg["pass"] == "" {
				return nil, integration.Invalid("pass", "the cellar is locked")
			}
			if strings.Contains(cfg["pass"], " ") {
				return nil, integration.Invalid("pass", "there's a space in %s", cfg["pass"])
			}
			return shelf(cfg), nil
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
	return Service{DB: db, Box: box}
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
