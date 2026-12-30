package requests

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// storeTime is how long a store may take to give out one secret or to be tested.
const storeTime = 10 * time.Second

func kindOf(name string) (secretstores.Definition, error) {
	e, ok := secretstores.Providers.Lookup(name)
	if !ok {
		return secretstores.Definition{}, domain.UnknownKind("secret store", name, secretstores.Providers.Kinds())
	}
	return e.Provider, nil
}

// Kind describes a kind of store that somebody can set up here.
func (s Service) Kind(name string) (secretstores.Definition, error) {
	if s.Kinds != nil {
		if d, ok := s.Kinds(name); ok {
			return d, nil
		}
	}
	return kindOf(name)
}

func (s Service) runtime() integration.Runtime {
	return integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: storeTime}), s.Clock, s.Log)
}

// CheckStore says what's wrong with the settings of a store that has its login with it.
func (s Service) CheckStore(st SecretStore) error {
	d, err := s.Kind(st.Kind)
	if err != nil {
		return err
	}
	return s.opens(d, st.Config)
}

// opens says why a store can't be made from its settings and its login.
func (s Service) opens(d secretstores.Definition, config map[string]string) error {
	st, err := d.Open(s.runtime(), config)
	if err == nil {
		s.close(&openStore{st, d, d.Secrets(config)})
	}
	return err
}

// sealContext ties a login to its store. One for a plugin's kind belongs to that plugin too, so another one
// that takes its ID can't open it.
func sealContext(d secretstores.Definition, store string) string {
	if d.Plugin != nil {
		store += "#" + d.Plugin.Lineage
	}
	return "secret-store/" + store
}

// split checks a store and takes its login out. The stored login stays when none is given,
// unless an address changed: whoever changes that could be sending it anywhere.
func (s Service) split(old Settings, st SecretStore) (SecretStore, string, error) {
	// What another version or another plugin left behind can stay while something else changes.
	unchanged := slices.ContainsFunc(old.Stores, func(prev SecretStore) bool { return Same(prev, st) })
	d, err := s.Kind(st.Kind)
	if err != nil {
		if unchanged {
			return st, old.LoginEnc[st.Name], nil
		}
		return st, "", err
	}
	// With the defaults, so that a later version with other ones doesn't send the login elsewhere.
	config, login := d.Complete(st.Config), map[string]string{}
	for _, f := range d.Fields {
		if f.Secret && config[f.Name] != "" {
			login[f.Name] = config[f.Name]
			delete(config, f.Name)
		}
	}
	st.Config = config
	kept := ""
	for _, prev := range old.Stores {
		if prev.Name == st.Name && prev.Kind == st.Kind && sameAddress(d, d.Complete(prev.Config), config) {
			kept = old.LoginEnc[st.Name]
		}
	}
	given := len(login) > 0
	if !given && kept != "" && s.Box.OpenJSON(sealContext(d, st.Name), kept, &login) != nil {
		if unchanged {
			return st, kept, nil
		}
		return st, "", domain.Invalid("config", "enter the login of %s again", st.Name)
	}
	full := maps.Clone(config)
	maps.Copy(full, login)
	if err := s.opens(d, full); err != nil && unchanged && !given {
		return st, kept, nil
	} else if err != nil || !given {
		return st, kept, err
	}
	raw, err := json.Marshal(login)
	if err != nil {
		return st, "", err
	}
	return st, integration.Seal(s.Box, sealContext(d, st.Name), kept, string(raw)), nil
}

func sameAddress(d secretstores.Definition, a, b map[string]string) bool {
	return !slices.ContainsFunc(d.Fields, func(f integration.Field) bool {
		return (f.Type == "url" || slices.Contains(d.Leads, f.Name)) && a[f.Name] != b[f.Name]
	})
}

// Settled is a store the way it's saved, without its login when that's the stored one already.
// One that would be saved differently or refused comes back as it is.
func (s Service) Settled(old Settings, st SecretStore) SecretStore {
	saved, login, err := s.split(old, st)
	if err != nil || login != old.LoginEnc[st.Name] {
		return st
	}
	return saved
}

// openStore is a store in use, with what must not turn up in an error.
type openStore struct {
	secretstores.Store
	kind  secretstores.Definition
	login []string
}

func (s Service) open(ctx context.Context, v Settings, name string) (*openStore, error) {
	i := slices.IndexFunc(v.Stores, func(st SecretStore) bool { return st.Name == name })
	if i < 0 {
		return nil, domain.ErrNotFound
	}
	// Another replica may have switched it off or updated it just now.
	if plugin := owner(v.Stores[i].Kind); plugin != "" && s.Plugin != nil {
		if err := s.Plugin(ctx, plugin); err != nil {
			return nil, err
		}
	}
	d, err := s.Kind(v.Stores[i].Kind)
	if err != nil {
		return nil, err
	}
	config := map[string]string{}
	if sealed := v.LoginEnc[name]; sealed != "" && s.Box.OpenJSON(sealContext(d, name), sealed, &config) != nil {
		return nil, errors.New("enter its login again")
	}
	maps.Copy(config, v.Stores[i].Config)
	st, err := d.Open(s.runtime(), config)
	return &openStore{st, d, d.Secrets(config)}, err
}

// close lets go of what some stores hold on to. What they gave out is used all the same when that
// goes wrong.
func (s Service) close(st *openStore) {
	c, ok := st.Store.(io.Closer)
	if !ok {
		return
	}
	if c.Close() != nil {
		// Its error could repeat a secret that it gave out.
		s.Log.Warn("Could not close a secret store", "kind", st.kind.Kind)
	}
}

func (s Service) closeAll(opened map[string]*openStore) {
	for _, st := range opened {
		s.close(st)
	}
}

// fetch keeps the stores it opened, so that a request with several secrets signs in once.
// Whoever calls it closes them.
func (s Service) fetch(ctx context.Context, v Settings, opened map[string]*openStore, store, key string) (value string, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("could not read from store %s: %w", store, err)
		}
	}()
	st := opened[store]
	if st == nil {
		if st, err = s.open(ctx, v, store); err != nil {
			return "", err
		}
		opened[store] = st
	}
	if err := st.kind.CheckKey(key); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, storeTime)
	defer cancel()
	if value, err = st.Fetch(ctx, key); err != nil {
		return "", integration.Conceal(err, st.login...)
	}
	if value == "" {
		return "", errors.New("it didn't show the value. Check that the key has one and that the login may read it")
	}
	return value, nil
}

// Test signs in to a store and lists what it sees there.
func (s Service) Test(ctx context.Context, by domain.Actor, name string) ([]secretstores.StoreKey, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.open(ctx, v, name)
	if err != nil {
		return nil, err
	}
	defer s.close(st)
	if err = s.DB.AppendAudit(ctx, by, "store.test", "store", name, name, nil); err != nil {
		return nil, errors.New("could not record the test")
	}
	ctx, cancel := context.WithTimeout(ctx, storeTime)
	defer cancel()
	if err = st.Check(ctx); err != nil {
		return nil, fmt.Errorf("could not sign in to store %s: %w", name, integration.Conceal(err, st.login...))
	}
	found, err := st.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("the login for store %s works, but its keys could not be listed: %w", name, integration.Conceal(err, st.login...))
	}
	found = append([]secretstores.StoreKey{}, found...)
	slices.SortFunc(found, func(a, b secretstores.StoreKey) int { return cmp.Compare(cmp.Or(a.Name, a.Key), cmp.Or(b.Name, b.Key)) })
	return found, nil
}
