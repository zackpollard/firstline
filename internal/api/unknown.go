package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
)

// providerProblem names what's switched on and needs an integration that this version of
// Firstline doesn't have, for example after a downgrade. Everything else goes on working.
func (a *API) providerProblem(ctx context.Context) (string, error) {
	var lines []string
	skipped := ""
	if a.ConfigSkipped != nil {
		skipped = a.ConfigSkipped()
	}
	if skipped != "" {
		lines = append(lines, skipped)
	}
	// The line about the files is the better one, since that's the place to change it.
	add := func(managed bool, name string, err error) {
		if !managed || skipped == "" {
			lines = append(lines, fmt.Sprintf("%s: %v", name, err))
		}
	}
	sources, err := a.Store.Sources(ctx)
	if err != nil {
		return "", err
	}
	for _, v := range sources {
		if v.Enabled && v.Kind != domain.SourceBuiltin && !slices.Contains(domain.SourceKinds(), any(string(v.Kind))) {
			add(v.Managed, fmt.Sprintf("Source %q", v.Name), &domain.UnknownKindError{What: "alert source", Kind: string(v.Kind)})
		}
	}
	users, err := a.Store.Users(ctx)
	if err != nil {
		return "", err
	}
	for _, u := range users {
		if u.Disabled {
			continue
		}
		channels, err := a.Store.Channels(ctx, u.ID)
		if err != nil {
			return "", err
		}
		for _, v := range channels {
			if v.Enabled && !slices.Contains(domain.ChannelKinds(), any(string(v.Kind))) {
				add(v.Managed, fmt.Sprintf("Channel %q of %s", v.Name, u.Name), &domain.UnknownKindError{What: "paging channel", Kind: string(v.Kind)})
			}
		}
	}
	settings, err := a.Settings.Settings(ctx)
	if err != nil {
		return "", err
	}
	managed, err := a.Store.ManagedSettings(ctx)
	if err != nil {
		return "", err
	}
	if !settings.Responder.Enabled {
		settings.Responder = domain.DefaultSettings().Responder
	}
	settings.Publish.Targets = slices.DeleteFunc(slices.Clone(settings.Publish.Targets), func(t domain.PublishTarget) bool { return !t.Enabled })
	for _, u := range settings.Unknown() {
		if u.Field == "engine" {
			add(slices.Contains(managed, "responder"), "Responder", u)
		} else {
			add(slices.Contains(managed, "publish"), "Publishing", u)
		}
	}
	repositories, err := a.Store.Repositories(ctx)
	if err != nil {
		return "", err
	}
	for _, v := range repositories {
		if v.Changes == nil {
			continue
		}
		_, _, err := codehost.Resolve(v.URL)
		if unknown, ok := errors.AsType[*domain.UnknownKindError](err); ok {
			add(v.Managed, fmt.Sprintf("Repository %q", v.Name), unknown)
		}
	}
	named, err := requests.Service{DB: a.Store}.Load(ctx)
	if err != nil {
		return "", err
	}
	for _, v := range named.Stores {
		if !slices.Contains(domain.SecretStoreKinds(), any(v.Kind)) {
			add(named.Managed["store/"+v.Name], fmt.Sprintf("Secret store %q", v.Name), &domain.UnknownKindError{What: "secret store", Kind: v.Kind})
		}
	}
	return strings.Join(lines, "\n"), nil
}
