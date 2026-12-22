package requests

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (v Settings) CommandVersion(runner, text string) (string, error) {
	refs, err := runnerproto.Bindings(text)
	if err != nil {
		return "", domain.Invalid("secrets", "%s", err)
	}
	parts := []string{runner, text}
	for _, name := range slices.Sorted(maps.Values(refs)) {
		sec, err := v.secret(name)
		version := v.Versions["secret:"+name]
		if err != nil || !slices.Contains(sec.Runners, runner) || version == "" {
			return "", domain.Invalid("secrets", "this secret is not allowed on this runner")
		}
		parts = append(parts, version)
	}
	return id.Hash(strings.Join(parts, "\x00")), nil
}

func (s Service) CommandValues(ctx context.Context, by domain.Actor, call, runner, text, version string) (map[string]string, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return nil, errors.New("could not load secret access")
	}
	if current, err := v.CommandVersion(runner, text); err != nil || current != version {
		return nil, errors.New("secret access changed")
	}
	refs, _ := runnerproto.Bindings(text)
	values := map[string]string{}
	opened := map[string]*openStore{}
	for env, name := range refs {
		if err := s.DB.AppendAudit(ctx, by, "secret.use", "secret", name, name, map[string]string{"call": call, "runner": runner}); err != nil {
			return nil, errors.New("could not record secret use")
		}
		sec, _ := v.secret(name)
		var value string
		if sec.Store != "" {
			value, err = s.fetch(ctx, v, opened, sec.Store, sec.Key)
		} else {
			value, err = s.Secrets.Secret(ctx, name)
		}
		if err != nil {
			return nil, errors.New("could not read the secret")
		}
		if !runnerproto.ValidValue(value) {
			return nil, errors.New("the secret must be valid text with at least 8 characters, no NUL and at most 8192 bytes")
		}
		values[env] = value
	}
	return values, nil
}
