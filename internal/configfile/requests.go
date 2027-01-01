package configfile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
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

// requestService also knows the stores of the pinned plugins.
func (a *apply) requestService() requests.Service {
	s := a.Deps.requestService()
	s.Kinds = func(name string) (secretstores.Definition, bool) { d, ok := a.kinds[name]; return d, ok }
	return s
}

func (a *apply) namedRequests(ctx context.Context) error {
	s := a.requestService()
	old, err := s.Load(ctx)
	if err != nil {
		return err
	}
	// What a monitor could use before this apply, judged against after it in checkAppReports.
	a.requestUsableBefore = old.UsableRequests()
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

// checkAppReports judges the app monitors once the whole file is applied. A monitor in the
// files has to be able to use its request. Any other monitor that's switched on fails the apply
// only when this apply takes its usable request away, which includes one this apply gives back
// to the console; one that's switched off and not in the files never does. A request skipped
// because its secret is missing leaves its monitor to be NotAsked when it's asked. All problems
// are reported together, in the order of the monitors' names, each naming its place in the file.
func (a *apply) checkAppReports(ctx context.Context) error {
	s := a.requestService()
	problems, err := s.MonitorProblems(ctx)
	if err != nil {
		return err
	}
	if len(problems) == 0 {
		return nil
	}
	// A request that's skipped because its secret is missing doesn't make the file fail.
	skipped := map[string]bool{}
	for _, x := range a.requests {
		if x.skip {
			skipped[x.v.Name] = true
		}
	}
	all, err := a.Store.Monitors(ctx)
	if err != nil {
		return err
	}
	byName := index(all, func(m domain.Monitor) string { return m.Name })
	monitors := index(a.files.monitors, func(x item[monitor]) string { return x.v.Name })
	requests := index(a.files.requests, func(x item[requests.Request]) string { return x.v.Name })
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(problems)) {
		why := problems[name]
		m := byName[name]
		if skipped[m.Config.Request] {
			continue
		}
		// Say whose monitor it is, as RefuseMonitorsInUse does, so that two monitors on
		// one request don't give the same line twice.
		if rest, ok := strings.CutPrefix(why, "the request "+m.Config.Request+" "); ok {
			why = fmt.Sprintf("%s uses the request %s: it %s", m.Name, m.Config.Request, rest)
		} else {
			why = fmt.Sprintf("%s uses the request %s: %s", m.Name, m.Config.Request, why)
		}
		if x, ok := monitors[name]; ok {
			// In the files: it has to be usable, named at its own place.
			errs = append(errs, fmt.Errorf("%s:%d: %s", x.pos.file, x.pos.line, why))
			continue
		}
		if !m.Enabled {
			continue // switched off and not in the files: never fails the apply
		}
		if !a.requestUsableBefore[m.Config.Request] {
			continue // this apply didn't take its usable request away
		}
		// Switched on and not in the files: this apply took its usable request away. Name the
		// request's place in the file, or the monitor when the file doesn't name the request.
		if x, ok := requests[m.Config.Request]; ok {
			errs = append(errs, fmt.Errorf("%s:%d: %s", x.pos.file, x.pos.line, why))
		} else {
			errs = append(errs, fmt.Errorf("%s", why))
		}
	}
	return errors.Join(errs...)
}
