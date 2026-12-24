package configfile

import (
	"context"
	"slices"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
)

// mergeNamed leaves what's there for a skipped item, as long as that still works.
func mergeNamed[T any](a *apply, managed map[string]bool, kind string, rows []T, items []item[T], name func(T) string, works func(T) bool) []T {
	old := index(rows, name)
	out := []T{}
	for _, x := range items {
		n := name(x.v)
		if x.skip {
			if prev, found := old[n]; found && works(prev) {
				out = append(out, prev)
				delete(old, n)
			}
			continue
		}
		key := kind + "/" + n
		prev, found := old[n]
		id := key
		if !found {
			id = ""
		}
		a.change(kind+" "+n, id, managed[key], !requests.Same(prev, x.v))
		managed[key] = true
		out = append(out, x.v)
		delete(old, n)
	}
	for _, v := range rows {
		n := name(v)
		if _, ok := old[n]; !ok {
			continue
		}
		key := kind + "/" + n
		if managed[key] {
			delete(managed, key)
			if a.remove(kind+" "+n, key, false) {
				continue
			}
		}
		out = append(out, v)
	}
	return out
}

func (d Deps) requestService() requests.Service {
	return requests.Service{DB: d.Store, Box: d.Box, Clock: d.Clock, Log: d.Log}
}

func (a *apply) namedRequests(ctx context.Context) error {
	s := a.requestService()
	old, err := s.Load(ctx)
	if err != nil {
		return err
	}
	before := len(a.plan)
	next := old.Catalog
	for i, x := range a.stores {
		a.stores[i].v = s.Settled(old, x.v)
	}
	for i, x := range a.requests {
		if x.v.Ask == "" {
			a.requests[i].v.Ask = "always"
		}
	}
	byName := func(x requests.SecretStore) string { return x.Name }
	next.Stores = mergeNamed(a, next.Managed, "store", old.Stores, a.stores, byName, func(requests.SecretStore) bool { return true })
	was, stores := index(old.Stores, byName), index(next.Stores, byName)
	// A skipped store that isn't here, or is still of another kind, takes its secrets and the
	// requests with them along.
	var skipped []requests.RequestSecret
	for i, x := range a.secrets {
		if slices.ContainsFunc(a.stores, func(st item[requests.SecretStore]) bool {
			return st.skip && st.v.Name == x.v.Store && st.v.Kind != stores[x.v.Store].Kind
		}) {
			a.secrets[i].skip = true
			skipped = append(skipped, x.v)
		}
	}
	// The same key in a store that changed could be another secret. Whether the responder may ask
	// for the store's other keys has nothing to do with it.
	next.Secrets = mergeNamed(a, next.Managed, "secret", old.Secrets, a.secrets, func(x requests.RequestSecret) string { return x.Name }, func(x requests.RequestSecret) bool {
		before, now := was[x.Store], stores[x.Store]
		before.AskForKeys = now.AskForKeys
		return requests.Same(before, now)
	})
	works := func(r requests.Request, secrets []requests.RequestSecret) bool {
		_, err := requests.Settings{Catalog: requests.Catalog{Secrets: secrets}}.Spec(r)
		return err == nil
	}
	// What's still here of a skipped secret is for the requests as they were, not for new ones.
	rest := slices.DeleteFunc(slices.Clone(next.Secrets), func(x requests.RequestSecret) bool {
		return slices.ContainsFunc(skipped, func(s requests.RequestSecret) bool { return s.Name == x.Name })
	})
	for i, x := range a.requests {
		a.requests[i].skip = !works(x.v, rest) && works(x.v, append(skipped, rest...))
	}
	next.Requests = mergeNamed(a, next.Managed, "request", old.Requests, a.requests, func(x requests.Request) string { return x.Name }, func(r requests.Request) bool { return works(r, next.Secrets) })
	if before == len(a.plan) {
		return nil
	}
	_, err = s.Save(ctx, domain.System, old, next)
	return err
}
