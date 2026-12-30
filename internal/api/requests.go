package api

import (
	"context"
	"net/http"
	"slices"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

type catalogEdit struct {
	Version string `header:"If-Match" required:"true"`
	Body    requests.Catalog
}

type storeName struct {
	Name string `path:"name"`
}

type tryRequest struct {
	Name string `path:"name"`
	Body struct {
		Revision string            `json:"revision"`
		Args     map[string]string `json:"args"`
	}
}

func protected[T any](managed map[string]bool, kind string, before, after []T, name func(T) string) bool {
	for _, old := range before {
		if !managed[kind+"/"+name(old)] {
			continue
		}
		if !slices.ContainsFunc(after, func(v T) bool { return requests.Same(v, old) }) {
			return true
		}
	}
	return false
}

// withInstalled adds which plugins are installed. Only the two together say what a login is saved for.
func (a *API) withInstalled(ctx context.Context, v requests.Catalog) (requests.Catalog, error) {
	rows, err := a.Store.Plugins(ctx)
	if err != nil || len(rows) == 0 {
		return v, err
	}
	v.Installed = map[string]string{}
	for _, p := range rows {
		v.Installed[p.ID] = p.Revision()
	}
	return v, nil
}

func (a *API) registerRequests() {
	const root = "/requests"
	handle(a, domain.RoleAdmin, tagResponder, http.MethodGet, root, "getRequests", "Read requests, allowed hosts and stores", func(ctx context.Context, _ *None) (requests.Catalog, error) {
		v, err := a.Requests.Load(ctx)
		if err != nil {
			return v.Catalog, err
		}
		return a.withInstalled(ctx, v.Catalog)
	})
	put := func(ctx context.Context, in *catalogEdit) (requests.Catalog, error) {
		v, err := a.Requests.Load(ctx)
		if err != nil {
			return requests.Catalog{}, err
		}
		// With the plugins, which this replica followed before. If one changed since, it could take a login for the one
		// before it.
		now, err := a.withInstalled(ctx, v.Catalog)
		if err != nil {
			return requests.Catalog{}, err
		}
		if err = checkVersion(in.Version, now, "The requests, the secrets or a plugin changed. Reload before saving."); err != nil {
			return requests.Catalog{}, err
		}
		next := in.Body
		next.Managed = v.Managed
		if protected(v.Managed, "request", v.Requests, next.Requests, func(r requests.Request) string { return r.Name }) ||
			protected(v.Managed, "secret", v.Secrets, next.Secrets, func(r requests.RequestSecret) string { return r.Name }) ||
			protected(v.Managed, "store", v.Stores, next.Stores, func(r requests.SecretStore) string { return r.Name }) {
			return requests.Catalog{}, domain.ErrManaged
		}
		// An app monitor loses its request when the request leaves or becomes unusable.
		out, err := a.Requests.SaveChecked(ctx, actor(ctx), v, next)
		if err == nil {
			err = a.Publisher.Publish(ctx, core.EventSettingsChanged, "", "", nil)
		}
		out.Installed = now.Installed
		return out, err
	}
	handle(a, domain.RoleAdmin, tagResponder, http.MethodPut, root, "putRequests", "Save requests, allowed hosts and stores", func(ctx context.Context, in *catalogEdit) (requests.Catalog, error) {
		// A store's login belongs to the plugin as it's installed now, and this replica may not know that yet.
		if err := a.followPlugins(ctx); err != nil {
			return requests.Catalog{}, err
		}
		return inTurn(ctx, a, in, put)
	})
	handle(a, domain.RoleAdmin, tagResponder, http.MethodPost, root+"/{name}/try", "tryRequest", "Run a saved request once", func(ctx context.Context, in *tryRequest) (requests.RequestResult, error) {
		call := id.New("try")
		if err := a.Store.AppendAudit(ctx, actor(ctx), "request.try", "request", call, in.Name, nil); err != nil {
			return requests.RequestResult{}, err
		}
		out, err := a.Requests.Try(ctx, actor(ctx), call, in.Name, in.Body.Revision, in.Body.Args)
		if err != nil {
			return out, domain.Invalid("request", "%s", err)
		}
		return out, nil
	})
	handle(a, domain.RoleAdmin, tagAdmin, http.MethodPost, "/secret-stores/{name}/test", "testSecretStore", "Sign in to a store and list its keys once, without their values", func(ctx context.Context, in *storeName) ([]secretstores.StoreKey, error) {
		found, err := a.Requests.Test(ctx, actor(ctx), in.Name)
		if err != nil {
			return nil, domain.Invalid("store", "%s", err)
		}
		return found, nil
	})
}
