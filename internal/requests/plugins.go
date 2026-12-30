package requests

import (
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// PluginStore is a saved store whose kind is a plugin's.
type PluginStore struct {
	Name, Kind string
	// Foreign is a login that was entered for another plugin with the same ID, so nothing opens it now.
	Foreign bool
	// Login says that one was entered at all.
	Login bool
}

// OfPlugin lists the stores whose kind is one of a plugin's. lineage is the one that this plugin has or would get.
func (s Service) OfPlugin(v Settings, plugin, lineage string) []PluginStore {
	var out []PluginStore
	for _, st := range v.Stores {
		if owner(st.Kind) != plugin {
			continue
		}
		_, err := s.login(v, st, lineage)
		out = append(out, PluginStore{Name: st.Name, Kind: st.Kind, Foreign: err != nil, Login: v.LoginEnc[st.Name] != ""})
	}
	return out
}

// owner is the plugin whose kind this is, or "" for a built-in one.
func owner(kind string) string {
	plugin, _, dot := strings.Cut(kind, ".")
	if !dot {
		return ""
	}
	return plugin
}

// login opens what was entered for a plugin's store.
func (s Service) login(v Settings, st SecretStore, lineage string) (map[string]string, error) {
	login := map[string]string{}
	if sealed := v.LoginEnc[st.Name]; sealed != "" {
		of := secretstores.Definition{Info: integration.Info{Plugin: &integration.PluginRef{Lineage: lineage}}}
		return login, s.Box.OpenJSON(sealContext(of, st.Name), sealed, &login)
	}
	return login, nil
}

// Suits says which saved store of a plugin couldn't go on with these definitions in place of the ones it has, and
// why. lineage is the one its logins are from.
func (s Service) Suits(v Settings, plugin, lineage string, next []secretstores.Definition) error {
	for _, st := range v.Stores {
		if owner(st.Kind) != plugin {
			continue
		}
		config, err := s.login(v, st, lineage)
		if err != nil {
			continue // it doesn't work now either
		}
		i := slices.IndexFunc(next, func(d secretstores.Definition) bool { return d.Kind == st.Kind })
		if i < 0 {
			return domain.Conflict("The secret store %s is of the kind %s, which this version doesn't have. Remove that store first.", st.Name, st.Kind)
		}
		for _, f := range next[i].Fields {
			if _, entered := config[f.Name]; entered && !f.Secret {
				return domain.Conflict("The secret store %s can't go on with this version, which no longer treats %s as a secret. Remove that store first.", st.Name, f.Name)
			}
		}
		maps.Copy(config, st.Config)
		if err := s.opens(next[i], config); err != nil {
			return domain.Conflict("The secret store %s can't go on with this version. %s. Change that store first, or remove it.", st.Name, err)
		}
		for _, sec := range v.Secrets {
			if sec.Store != st.Name {
				continue
			}
			if err := next[i].CheckKey(sec.Key); err != nil {
				return domain.Conflict("The secret %s in the store %s can't go on with this version. %s. Change that secret first, or remove it.", sec.Name, st.Name, err)
			}
		}
	}
	return nil
}
