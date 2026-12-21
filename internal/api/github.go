package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/githubapp"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
)

type githubStart struct {
	Server       string `json:"server,omitempty"`
	Organisation string `json:"organisation,omitempty"`
	Name         string `json:"name,omitempty"`
	Read         bool   `json:"read"`
	Changes      bool   `json:"changes"`
}

type githubForm struct {
	Address  string `json:"address"`
	Manifest string `json:"manifest"`
}

type githubReturn struct {
	State string `json:"state"`
	Code  string `json:"code"`
}

type githubEdit struct {
	Version string `header:"If-Match" required:"true" doc:"Send the ETag returned with the connection. A stale version returns 409."`
	Body    struct {
		Installation int64 `json:"installation,omitempty"`
	}
}

type githubAccess struct {
	Account      string            `json:"account"`
	Permissions  map[string]string `json:"permissions"`
	Repositories []string          `json:"repositories"`
	Selection    string            `json:"selection"`
}

func (a *API) registerGitHub() {
	const root = "/github-app"
	const githubChanged = "GitHub settings changed. Reload and try again."
	handle(a, domain.RoleAdmin, tagResponder, "GET", root, "getGitHubApp", "Read the GitHub connection", func(ctx context.Context, _ *None) (store.GitHubApp, error) { return a.Store.GitHubApp(ctx) })
	handle(a, domain.RoleAdmin, tagResponder, "POST", root+"/manifest", "startGitHubApp", "Create a GitHub App manifest", a.githubManifest)
	handle(a, domain.RoleAdmin, tagResponder, "POST", root+"/convert", "convertGitHubApp", "Connect the new GitHub App", func(ctx context.Context, in *Sent[githubReturn]) (store.GitHubApp, error) {
		p := auth.From(ctx)
		var empty store.GitHubApp
		if p.SessionID == "" || p.User == nil {
			return empty, domain.Invalid("state", "sign in to finish connecting GitHub")
		}
		old, err := a.Store.GitHubApp(ctx)
		if err != nil {
			return empty, err
		}
		if old.ID != 0 {
			return empty, domain.Invalid("state", "GitHub is already connected")
		}
		server, err := a.Store.FinishGitHub(ctx, in.Body.State, p.SessionID, p.User.ID, old.Revision, a.Clock.Now().Unix())
		if err != nil {
			return empty, domain.Invalid("state", "this connection request expired or belongs to another session. Connect again")
		}
		app, err := githubapp.Convert(ctx, a.Box, server, in.Body.Code)
		if err != nil {
			return empty, domain.Invalid("code", "%s", err)
		}
		app.Revision = old.Revision
		return a.saveGitHub(ctx, "github.connect", app)
	})
	handle(a, domain.RoleAdmin, tagResponder, "POST", root+"/install", "installGitHubApp", "Verify the GitHub installation", func(ctx context.Context, in *githubEdit) (store.GitHubApp, error) {
		app, err := a.Store.GitHubApp(ctx)
		if err != nil {
			return app, err
		}
		if app.Managed {
			return app, domain.ErrManaged
		}
		if err := checkVersion(in.Version, app, githubChanged); err != nil {
			return app, err
		}
		if app.ID == 0 {
			return app, domain.Conflict("Check the current GitHub connection before installing.")
		}
		// Reinstalling an app gives it another number. An installation that still works keeps its place, so a link
		// can't move Firstline to someone else's.
		if app.Installation != 0 {
			i, err := githubapp.Install(ctx, a.Box, app, app.Installation)
			if err == nil && i.ID == in.Body.Installation {
				return app, nil
			}
			if err == nil {
				return app, domain.Conflict("The app is already installed for %s. Remove that installation on GitHub first to use another.", i.Account.Login)
			}
			if !errors.Is(err, githubapp.ErrNotInstalled) {
				return app, domain.Invalid("github", "%s", err)
			}
		}
		i, err := githubapp.Install(ctx, a.Box, app, in.Body.Installation)
		if err != nil {
			return app, domain.Invalid("installation", "%s", err)
		}
		app.Installation = i.ID
		app.Account = i.Account.Login
		return a.saveGitHub(ctx, "github.install", app)
	})
	handle(a, domain.RoleAdmin, tagResponder, "POST", root+"/disconnect", "disconnectGitHubApp", "Forget the GitHub App key", func(ctx context.Context, in *githubEdit) (store.GitHubApp, error) {
		app, err := a.Store.GitHubApp(ctx)
		if err != nil {
			return app, err
		}
		if err := checkVersion(in.Version, app, githubChanged); err != nil {
			return app, err
		}
		return a.saveGitHub(ctx, "github.disconnect", store.GitHubApp{Revision: app.Revision})
	})
	handle(a, domain.RoleAdmin, tagResponder, "POST", root+"/check", "checkGitHubApp", "Check GitHub access", func(ctx context.Context, _ *None) (githubAccess, error) {
		var out githubAccess
		app, err := a.Store.GitHubApp(ctx)
		if err != nil {
			return out, err
		}
		if err = a.Store.AppendAudit(ctx, actor(ctx), "github.check", "github", "github", app.Name, nil); err != nil {
			return out, err
		}
		i, err := githubapp.Install(ctx, a.Box, app, app.Installation)
		// The way back from GitHub can get lost after installing the app, so ask where it is.
		if errors.Is(err, githubapp.ErrNotInstalled) && !app.Managed && app.Installation != 0 {
			i, err = githubapp.Install(ctx, a.Box, app, 0)
		}
		if errors.Is(err, githubapp.ErrNotInstalled) {
			return out, domain.Invalid("installation", "the app isn't installed on GitHub. Install it on your repositories first")
		}
		if err != nil {
			return out, domain.Invalid("github", "%s", err)
		}
		found := app.Installation != i.ID
		app.Installation, app.Account = i.ID, i.Account.Login
		if found && !app.Managed {
			if app, err = a.saveGitHub(ctx, "github.install", app); err != nil {
				return out, err
			}
		}
		names, err := githubapp.Repositories(ctx, a.Box, app)
		if err != nil {
			return out, domain.Invalid("repositories", "%s", err)
		}
		return githubAccess{i.Account.Login, i.Permissions, names, i.Selection}, nil
	})
}

func (a *API) saveGitHub(ctx context.Context, action string, app store.GitHubApp) (store.GitHubApp, error) {
	err := a.save(ctx, action, "github", func() string { return "github" }, app.Name, false, func(ctx context.Context) error {
		if err := a.Store.LockConfigApply(ctx); err != nil {
			return err
		}
		old, err := a.Store.GitHubApp(ctx)
		if err != nil {
			return err
		}
		if old.Managed {
			return domain.ErrManaged
		}
		return a.Store.PutGitHubApp(ctx, a.Box, app)
	})
	if err != nil {
		return store.GitHubApp{}, err
	}
	return a.Store.GitHubApp(ctx)
}

const githubNameLimit = 34

// githubName includes the host, because an app's name has to be unique across GitHub.
func githubName(host string) string {
	name := "Firstline " + host
	if len(name) > githubNameLimit {
		name = host
	}
	return strings.TrimRight(name[:min(len(name), githubNameLimit)], ".-")
}

func (a *API) githubManifest(ctx context.Context, in *Sent[githubStart]) (githubForm, error) {
	var out githubForm
	p := auth.From(ctx)
	if p.SessionID == "" || p.User == nil {
		return out, domain.Invalid("session", "sign in to connect GitHub")
	}
	app, err := a.Store.GitHubApp(ctx)
	if err != nil {
		return out, err
	}
	if app.ID != 0 {
		return out, domain.Invalid("github", "GitHub is already connected")
	}
	b := in.Body
	server, err := githubapp.Server(b.Server)
	if err != nil {
		return out, domain.Invalid("server", "%s", err)
	}
	address := server
	if b.Organisation != "" {
		if !regexp.MustCompile(`^[a-zA-Z0-9-]+$`).MatchString(b.Organisation) {
			return out, domain.Invalid("organisation", "give a GitHub organisation name")
		}
		address += "/organizations/" + b.Organisation
	}
	if !b.Read && !b.Changes {
		return out, domain.Invalid("permissions", "choose what Firstline may do")
	}
	perms := map[string]string{"metadata": "read"}
	if b.Read {
		perms["contents"] = "read"
	}
	if b.Changes {
		perms["actions"] = "write"
	}
	home := strings.TrimRight(a.Config.PublicURL.String(), "/") + "/app/"
	if b.Name == "" {
		b.Name = githubName(a.Config.PublicURL.Hostname())
	}
	if utf8.RuneCountInString(b.Name) > githubNameLimit {
		return out, domain.Invalid("name", "use up to %d characters, which is GitHub's limit", githubNameLimit)
	}
	raw, err := json.Marshal(map[string]any{
		"name": b.Name, "url": home, "public": false,
		// GitHub wants an address even though nothing is ever sent to it.
		"hook_attributes":     map[string]any{"url": home, "active": false},
		"default_permissions": perms, "default_events": []string{},
		"redirect_url": home + "responder/tools/github",
		"setup_url":    home + "responder/tools/installation",
	})
	if err != nil {
		return out, err
	}
	state := id.Token("")
	if err = a.Store.StartGitHub(ctx, state, p.SessionID, p.User.ID, server, app.Revision, a.Clock.Now().Unix()); err != nil {
		return out, err
	}
	if err = a.Store.AppendAudit(ctx, actor(ctx), "github.start", "github", "github", "GitHub App", nil); err != nil {
		return out, err
	}
	return githubForm{fmt.Sprintf("%s/settings/apps/new?state=%s", address, state), string(raw)}, nil
}

func (a *API) githubProblem(ctx context.Context) (string, error) {
	rows, err := a.Store.Repositories(ctx)
	if err != nil {
		return "", err
	}
	var app store.GitHubApp
	for _, v := range rows {
		if !v.UsesGitHubApp() {
			continue
		}
		if app.ID == 0 {
			app, err = a.Store.GitHubApp(ctx)
			if err != nil {
				return "", err
			}
			if app.ID == 0 {
				return "Repository " + v.Name + " needs a GitHub App. Connect GitHub under Responder → Connected tools.", nil
			}
		}
		if !githubapp.Matches(app.Server, v.URL) {
			return "Repository " + v.Name + " is on a different server from the connected GitHub App.", nil
		}
	}
	return "", nil
}
