package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/paging/channels"
	"github.com/zackpollard/firstline/internal/publish/targets"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/responder/engines"
)

// kinds asks the registries each time, because plugins come and go.
var kinds = domain.Kinds{Engines: engines.Providers.Kinds, Targets: targets.Providers.Kinds}

// providerProblem names what's switched on and needs an integration that this version of
// Firstline doesn't have, for example after a downgrade, or one from a plugin that isn't there.
// Everything else goes on working.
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
	if err := a.followPlugins(ctx); err != nil {
		return "", err
	}
	connected, err := a.Store.Sources(ctx)
	if err != nil {
		return "", err
	}
	for _, v := range connected {
		if v.Enabled && v.Kind != domain.SourceBuiltin && !sources.Providers.Known(string(v.Kind)) {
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
		theirs, err := a.Store.Channels(ctx, u.ID)
		if err != nil {
			return "", err
		}
		for _, v := range theirs {
			if v.Enabled && !channels.Providers.Known(string(v.Kind)) {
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
	for _, u := range settings.Unknown(kinds) {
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
		if secretstores.Providers.Known(v.Kind) {
			continue
		}
		var why error
		if plugin, _, dot := strings.Cut(v.Kind, "."); dot && a.Plugins != nil {
			why = a.Plugins.Running(ctx, plugin) // it's here, but off or broken
		}
		if why == nil {
			why = &domain.UnknownKindError{What: "secret store", Kind: v.Kind}
		}
		add(named.Managed["store/"+v.Name], fmt.Sprintf("Secret store %q", v.Name), why)
	}
	return strings.Join(lines, "\n"), nil
}
