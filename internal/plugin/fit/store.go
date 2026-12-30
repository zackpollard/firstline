package fit

import (
	"context"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/plugin/api"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// SecretStores are those of the plugin, in the order of its file.
func (p *Plugin) SecretStores() []secretstores.Definition {
	var out []secretstores.Definition
	for _, v := range p.file.Provides {
		if v.Family != file.SecretStore {
			continue
		}
		info := p.file.Info(v)
		info.Plugin.Lineage, info.Plugin.Revision = p.options.Lineage, p.options.Revision
		out = append(out, secretstores.Definition{
			// Plain is left out, so a key counts as another one if it's written differently, but for
			// capital letters. A key's pattern is there to allow only one way. See file.Key.
			Info: info, Leads: v.Leads(), Example: v.Example, ExampleKey: v.ExampleKey, NotKeys: v.NotKeys,
			Build: func(rt integration.Runtime, settings map[string]string) (secretstores.Store, error) {
				s, err := p.session(v, rt, settings)
				if err != nil {
					return nil, err
				}
				return &store{s}, nil
			},
		})
	}
	return out
}

// store is a secret store whose work the plugin's code does.
type store struct{ *session }

func (s *store) Check(ctx context.Context) error {
	return s.do(ctx, run.Call{Fn: "check"}, func(out api.Raw, did run.Report) error {
		if err := api.ReadNothing(out); err != nil {
			return err
		}
		// Somebody reads "it works" now, so Firstline has to have seen that.
		if !did.Worked {
			return &api.Crash{Text: "check: it has to throw if the settings don't work. It didn't, and none of its requests got a 2xx"}
		}
		return nil
	})
}

func (s *store) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	var keys []secretstores.StoreKey
	err := s.do(ctx, run.Call{Fn: "list"}, func(out api.Raw, _ run.Report) error {
		found, err := api.ReadStoreKeys(out)
		keys = nil
		for _, k := range found {
			// Keep names intact for comparisons unless oneLine could cut a login in two.
			if write := s.plugin.options.AuthorText; write != nil && len(k.Name) > longestText {
				k.Name = write(k.Name)
			}
			keys = append(keys, secretstores.StoreKey{Key: k.Key, Name: oneLine(k.Name)})
		}
		return err
	})
	return keys, err
}

func (s *store) Fetch(ctx context.Context, key string) (string, error) {
	var value string
	err := s.do(ctx, run.Call{Fn: "fetch", In: key}, func(out api.Raw, _ run.Report) (err error) {
		value, err = api.ReadText(out)
		s.secret(value)
		return err
	})
	return value, err
}
