package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

const (
	findKey      = "find_key"
	mostSearches = 20 // in one incident
)

// keyTools is the search in the stores whose keys the responder may ask for. Without a runner that
// takes secrets there's nothing to do with a key.
func keyTools(onRunners []tool) []tool {
	i := slices.IndexFunc(onRunners, func(t tool) bool { return t.spec.Name == "run_command" })
	if i < 0 || len(onRunners[i].stores) == 0 {
		return nil
	}
	stores := onRunners[i].stores
	said := []string{"Search the names of the keys in a connected secret store. It never shows a value. Use it when a fix needs a key, and no listed tool, named request or allowed secret will do. " +
		"All words of the text have to occur in the key or in what it's called, so look for the app or for what the key is for. " +
		"To use a key, name it in the keys of run_command. One that says begins is only the start of a key: complete it first. The stores and their keys:"}
	names := make([]any, len(stores))
	for i, st := range stores {
		names[i] = st.Name
		help, plugin := st.KeyHelp()
		if plugin != "" {
			help = "\n" + redact.Untrusted("plugin "+plugin, visibleLines(help))
		}
		said = append(said, st.Name+": "+help)
	}
	schema, _ := canonical(map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"store", "text"},
		"properties": map[string]any{
			"store": map[string]any{"type": "string", "enum": names},
			"text":  map[string]any{"type": "string", "minLength": 2, "maxLength": 100, "pattern": `\S\S`},
		},
	})
	return []tool{{keys: true, stores: stores, spec: domain.ToolSpec{
		Name: findKey, Class: domain.ClassRead, TargetArg: "store", Description: strings.Join(said, "\n"), Schema: schema,
	}}}
}

func storeNames(stores []requests.SecretStore) []string {
	var names []string
	for _, st := range stores {
		names = append(names, st.Name)
	}
	return names
}

// searchesKeys reports whether a caller can look for keys. An admin sees all of them with Test
// login, and nobody else needs to.
func searchesKeys(c core.ToolCaller) bool { return c.Actor.Kind != domain.ActorUser }

// maySearch are the limits of a search: only for a script that somebody could approve, and not
// again and again.
func (s *Service) maySearch(ctx context.Context, p prepared, incident *domain.Incident) (why string, err error) {
	if incident == nil || !incident.Status.Open() {
		return whyNoIncident(incident), nil
	}
	if incident.OwnerKind == domain.OwnerUser {
		return personLeads, nil
	}
	n, err := s.Store.KeySearches(ctx, incident.ID, incident.ActiveSince, p.callID)
	if err == nil && n >= mostSearches {
		why = fmt.Sprintf("The stores were searched %d times in this incident, and that's the limit. Say which key is missing and what it has to be allowed to do.", mostSearches)
	}
	return why, err
}

// storeVersion is what a search rests on: the settings of its store, its login and that it may be
// searched at all.
func (s *Service) storeVersion(ctx context.Context, args json.RawMessage) (store, version string, err error) {
	var a struct{ Store string }
	if err := json.Unmarshal(args, &a); err != nil {
		return "", "", err
	}
	v, err := s.Requests.Load(ctx)
	if err == nil {
		version, err = v.AskingVersion(a.Store)
	}
	return a.Store, version, asRefused(err)
}

// sameStore refuses a search in a store that was set up differently when somebody asked for it.
func (s *Service) sameStore(ctx context.Context, call domain.ToolCall) error {
	if s.Requests == nil {
		return refused(call.Tool + " isn't available any more")
	}
	store, now, err := s.storeVersion(ctx, call.Args)
	if err != nil {
		return err
	}
	version, err := s.Store.CallServerVersion(ctx, call.ID)
	if err == nil && version != now {
		return refused("the settings of the store " + store + " changed since this was asked for")
	}
	return err
}

func (s *Service) searchKeys(ctx context.Context, call domain.ToolCall) (core.RunnerResult, error) {
	version, err := s.Store.CallServerVersion(ctx, call.ID)
	if err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	var a struct{ Store, Text string }
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return core.RunnerResult{NotSent: true}, err
	}
	found, err := s.Requests.Find(ctx, call, a.Store, a.Text, version)
	if err != nil {
		return core.RunnerResult{NotSent: errors.As(err, new(requests.Stopped)), Output: err.Error(), IsError: true}, asRefused(err)
	}
	raw, err := canonical(found)
	if err != nil {
		return core.RunnerResult{}, err
	}
	out, err := redact.JSON(raw)
	return core.RunnerResult{Output: out}, err
}

// bindSecrets adds to a script's arguments what its secrets rest on, and which of them it only gets
// if an admin approves them for this one run.
func (s *Service) bindSecrets(ctx context.Context, p *prepared, args map[string]any) error {
	raw, err := canonical(args)
	if err != nil {
		return err
	}
	a, err := runnerproto.Builtins["run_command"].Arguments(raw)
	if err != nil {
		return err
	}
	if len(a.Keys()) == 0 {
		delete(args, "keys")
	}
	if !a.HasSecrets() {
		return nil
	}
	if !p.spec.CommandSecrets || s.Requests == nil {
		return domain.Invalid("secrets", runnerproto.SecretTransport)
	}
	v, err := s.Requests.Load(ctx)
	if err != nil {
		return err
	}
	access, err := s.Requests.CommandAccess(ctx, v, p.runnerName(), a)
	if errors.As(err, new(requests.Stopped)) {
		return domain.Invalid("", "This can't be asked for, because %s.", err)
	}
	if err != nil {
		return err
	}
	for i := range access.OneTime {
		if err := s.wasFound(ctx, v, p.incidentID, &access.OneTime[i]); err != nil {
			return err
		}
	}
	args["_secretVersion"] = access.Version
	if len(access.OneTime) > 0 {
		args[domain.ArgOneTimeKeys] = access.OneTime
	}
	return nil
}

// wasFound checks that a search in this incident showed the key, and takes over what the store
// calls it. So nobody has to approve a key that the responder made up.
func (s *Service) wasFound(ctx context.Context, v requests.Settings, incidentID string, k *domain.OneTimeKey) error {
	if k.Secret != "" {
		return nil // an admin entered it
	}
	version, err := v.AskingVersion(k.Store)
	if err != nil {
		return err
	}
	outputs, err := s.Store.FoundKeys(ctx, incidentID, version)
	if err != nil {
		return err
	}
	for _, output := range outputs {
		var found requests.Found
		if json.Unmarshal([]byte(output), &found) != nil {
			continue
		}
		if i := slices.IndexFunc(found.Keys, func(f requests.FoundKey) bool { return f.Gives(k.Key) }); i >= 0 {
			k.Called = found.Keys[i].Name
			return nil
		}
	}
	return domain.Invalid("keys", "no search in this incident showed %s in the store %s. Look for it with %s first, and give the key exactly as that says", quoted(k.Key), k.Store, findKey)
}

// askedBefore refuses a script with a key that a person said no to in this incident, until
// somebody writes to the responder again.
func (s *Service) askedBefore(ctx context.Context, incident domain.Incident, args json.RawMessage) error {
	keys := domain.ToolCall{Tool: "run_command", Args: args}.OneTimeKeys()
	if len(keys) == 0 {
		return nil
	}
	rejected, err := s.Store.RejectedKeys(ctx, incident.ID, incident.ActiveSince)
	if err != nil {
		return err
	}
	v, err := s.Requests.Load(ctx)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if slices.ContainsFunc(rejected, func(no domain.OneTimeKey) bool { return v.SameKey(k, no) }) {
			return domain.Conflict("A person said no to %s in this incident, so don't ask for it again. Find another way, or say what somebody has to do by hand. "+
				"If their reason tells you to use this key after all, ask with ask_human whether you may. Their answer lets you ask for it again.", k.Title())
		}
	}
	return nil
}

// auditKeys records an admin's yes to the keys that a script gets for its only run.
func (s *Service) auditKeys(ctx context.Context, admin domain.User, call domain.ToolCall, runner string) error {
	var a struct{ Command string }
	_ = json.Unmarshal(call.Args, &a) // recall has read it already
	for _, k := range call.OneTimeKeys() {
		data := requests.OneTimeAudit(k)
		data["call"], data["runner"], data["variable"], data["script"] = call.ID, runner, k.Variable, redact.StoredText(a.Command)
		name := cmp.Or(k.Secret, k.Key)
		if err := s.Store.AppendAudit(ctx, domain.UserActor(admin.ID), "secret.once", "secret", cmp.Or(k.Secret, k.Store+"/"+k.Key), name, data); err != nil {
			return err
		}
	}
	return nil
}
