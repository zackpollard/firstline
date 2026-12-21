package api

import (
	"context"
	"net/http"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/repository/settings"
)

func (a *API) registerRepositories() {
	a.registerGitHub()
	const root = "/repositories"
	handle(a, domain.RoleAdmin, tagResponder, http.MethodGet, root, "listRepositories", "Connected Git repositories", func(ctx context.Context, _ *None) ([]domain.Repository, error) { return a.Store.Repositories(ctx) })
	handle(a, domain.RoleAdmin, tagResponder, http.MethodGet, root+"/{id}", "getRepository", "Read repository settings", func(ctx context.Context, in *ByID) (domain.Repository, error) { return a.Store.Repository(ctx, in.ID) })
	put := func(ctx context.Context, old domain.Repository, b settings.RepositoryInput) (domain.Repository, error) {
		if old.Managed {
			return old, domain.ErrManaged
		}
		v, err := b.Apply(a.Box, old)
		if err != nil {
			return old, err
		}
		if v.UsesGitHubApp() {
			app, err := a.Store.GitHubApp(ctx)
			if err != nil {
				return old, err
			}
			if app.ID == 0 {
				return old, domain.Invalid("credential", "connect GitHub under Connected tools first")
			}
			if !githubapp.Matches(app.Server, v.URL) {
				return old, domain.Invalid("url", "use a repository on the connected GitHub server")
			}
		}
		return v, a.save(ctx, "repository.save", "repository", func() string { return v.ID }, v.Name, false, func(ctx context.Context) error { return a.Store.PutRepository(ctx, v) })
	}
	handleEdit(a, domain.RoleAdmin, tagResponder, http.MethodPost, root, "createRepository", "Connect a repository", func(ctx context.Context, in *Sent[settings.RepositoryInput]) (domain.Repository, error) {
		return put(ctx, domain.Repository{}, in.Body)
	})
	handleEdit(a, domain.RoleAdmin, tagResponder, http.MethodPut, root+"/{id}", "updateRepository", "Change repository settings", func(ctx context.Context, in *repositoryEdit) (domain.Repository, error) {
		old, err := a.Store.Repository(ctx, in.ID)
		if err != nil {
			return old, err
		}
		if err := checkVersion(in.Version, old, repositoryChanged); err != nil {
			return old, err
		}
		return put(ctx, old, in.Body)
	})
	handleEdit(a, domain.RoleAdmin, tagResponder, http.MethodDelete, root+"/{id}", "deleteRepository", "Disconnect a repository", func(ctx context.Context, in *ByID) (None, error) {
		v, err := a.Store.Repository(ctx, in.ID)
		if err != nil {
			return None{}, err
		}
		return None{}, a.save(ctx, "repository.delete", "repository", func() string { return v.ID }, v.Name, v.Managed, func(ctx context.Context) error { return a.Store.DeleteRepository(ctx, v.ID) })
	})
	handle(a, domain.RoleAdmin, tagResponder, http.MethodPost, root+"/{id}/test", "testRepository", "Fetch the configured branch", func(ctx context.Context, in *ByID) (None, error) {
		v, err := a.Store.Repository(ctx, in.ID)
		if err != nil {
			return None{}, err
		}
		if err := a.Store.AppendAudit(ctx, actor(ctx), "repository.test", "repository", v.ID, v.Name, nil); err != nil {
			return None{}, err
		}
		if err := a.TestRepository(ctx, v); err != nil {
			return None{}, domain.Invalid("repository", "%s", err)
		}
		return None{}, nil
	})
}
