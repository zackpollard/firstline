package api

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
)

// Every operation that looks at a file or changes a plugin is for a signed-in admin. What a plugin
// brings can end up as an instruction to the responder, so a token isn't enough.

type pluginLookBody struct {
	File    string `json:"file,omitempty" doc:"The text of the file, exactly as it is"`
	Name    string `json:"name,omitempty" maxLength:"300" doc:"What the file is called"`
	Address string `json:"address,omitempty" maxLength:"2000" doc:"Where to get the file instead. It has to start with https://"`
}

type PluginLook struct {
	plugins.Looked
	File string `json:"file" doc:"The file. Send it back unchanged to install it"`
}

type pluginUpdate struct {
	plugins.Order
	Installed string `json:"installed" doc:"installedSha256 as you saw it. If somebody changed the plugin since, the answer is 409."`
}

type pluginBack struct {
	Installed string `json:"installed" doc:"installedSha256 as you saw it. If somebody changed the plugin since, the answer is 409."`
	Before    string `json:"before" doc:"beforeSha256 as you saw it"`
}

type pluginSwitch struct {
	Enabled bool `json:"enabled"`
}

type pluginRemoval struct {
	ByID
	Installed string    `query:"installed" required:"true" doc:"The digest of the installed file, as it was shown"`
	Updated   time.Time `query:"updated" required:"true" doc:"When the plugin last changed, as it was shown"`
	Delete    []string  `query:"delete,explode" maxItems:"500" doc:"What to delete along with it, each as kind/name. What somebody changed stays."`
}

type PluginSource struct {
	File string `json:"file"`
}

// schemaName says that a type is about plugins, because names such as Item and Field mean nothing
// in the whole API.
func schemaName(t reflect.Type, hint string) string {
	name := huma.DefaultSchemaNamer(t, hint)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if strings.Contains(t.PkgPath(), "/internal/plugin/") && !strings.HasPrefix(name, "Plugin") {
		return "Plugin" + name
	}
	return name
}

func (a *API) registerPlugins() {
	const root, one = "/plugins", "/plugins/{id}"
	handle(a, domain.RoleViewer, tagKnowledge, http.MethodGet, root, "listPlugins", "Installed plugins", func(ctx context.Context, _ *None) ([]plugins.Summary, error) {
		return a.Plugins.List(ctx)
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodPost, root+"/look", "lookAtPlugin", "See what a plugin's file would bring, without changing anything", func(ctx context.Context, in *Sent[pluginLookBody]) (*PluginLook, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		raw, origin, err := []byte(in.Body.File), in.Body.Name, error(nil)
		if (in.Body.File == "") == (in.Body.Address == "") {
			return nil, domain.Invalid("file", "is needed, or an address, but not both")
		}
		if in.Body.Address != "" {
			if raw, origin, err = plugins.Fetch(ctx, strings.TrimSpace(in.Body.Address)); err != nil {
				return nil, err
			}
		}
		v, err := a.Plugins.Look(ctx, raw, origin)
		if err != nil {
			return nil, err
		}
		return &PluginLook{*v, string(raw)}, nil
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodPost, root, "installPlugin", "Install a plugin that you looked at", func(ctx context.Context, in *Sent[plugins.Order]) (*plugins.Detail, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		return a.Plugins.Install(ctx, actor(ctx), in.Body)
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodGet, one, "getPlugin", "A plugin, what it offers and what came from it", func(ctx context.Context, in *ByID) (*plugins.Detail, error) {
		return a.Plugins.Get(ctx, in.ID)
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodGet, one+"/source", "getPluginSource", "A plugin's file", func(ctx context.Context, in *ByID) (PluginSource, error) {
		text, err := a.Plugins.Source(ctx, in.ID)
		return PluginSource{text}, err
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodPut, one, "updatePlugin", "Update a plugin, or pick more from it", func(ctx context.Context, in *ByIDSent[pluginUpdate]) (*plugins.Detail, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		return a.Plugins.Update(ctx, actor(ctx), in.ID, in.Body.Installed, in.Body.Order)
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodPost, one+"/back", "revertPlugin", "Go back to the version before the last update", func(ctx context.Context, in *ByIDSent[pluginBack]) (*plugins.Changed, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		return a.Plugins.Back(ctx, actor(ctx), in.ID, in.Body.Installed, in.Body.Before)
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodPost, one+"/enabled", "switchPlugin", "Switch a plugin and everything that came from it on or off", func(ctx context.Context, in *ByIDSent[pluginSwitch]) (None, error) {
		if err := adminPerson(ctx); err != nil {
			return None{}, err
		}
		return None{}, a.Plugins.Enable(ctx, actor(ctx), in.ID, in.Body.Enabled)
	})
	handle(a, domain.RoleAdmin, tagKnowledge, http.MethodDelete, one, "removePlugin", "Remove a plugin", func(ctx context.Context, in *pluginRemoval) (*plugins.Changed, error) {
		if err := adminPerson(ctx); err != nil {
			return nil, err
		}
		var keys []content.Key
		for _, item := range in.Delete {
			kind, name, _ := strings.Cut(item, "/")
			keys = append(keys, content.Key{Kind: kind, Name: name})
		}
		return a.Plugins.Remove(ctx, actor(ctx), in.ID, in.Installed, in.Updated, keys)
	})
	// A file that's too large still gets the message that says so.
	for _, path := range []string{root, root + "/look"} {
		a.OpenAPI().Paths["/api/v1"+path].Post.MaxBodyBytes = 3 * file.MaxSize
	}
	a.OpenAPI().Paths["/api/v1"+one].Put.MaxBodyBytes = 3 * file.MaxSize
}
