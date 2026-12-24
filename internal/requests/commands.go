package requests

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

// Access is what the secrets of a script rest on.
type Access struct {
	// OneTime are those that aren't allowed on the script's runner. An admin can still approve them
	// for a single run.
	OneTime []domain.OneTimeKey
	// Version changes with everything that decides where the values come from and may go, also when
	// that's changed and put back.
	Version string
}

// ErrAccess is for a script whose secrets aren't what somebody approved any more.
const ErrAccess = Stopped("a secret it asks for, its store or that store's login changed since this was asked for")

// CommandAccess says what a script with these arguments would get on a runner. A Stopped error is
// for one that can't have it.
func (s Service) CommandAccess(ctx context.Context, v Settings, runner string, a runnerproto.Arguments) (Access, error) {
	var none, out Access
	text := a.String("secrets")
	refs, err := runnerproto.Bindings(text)
	if err != nil {
		return none, Stopped(err.Error())
	}
	parts := []string{runner, text}
	byName := func(a, b string) int { return cmp.Or(cmp.Compare(refs[a], refs[b]), cmp.Compare(a, b)) }
	for _, variable := range slices.SortedFunc(maps.Keys(refs), byName) {
		name := refs[variable]
		sec, err := v.secret(name)
		if err != nil {
			return none, Stopped("there's no secret " + name + " under Secret access")
		}
		version := v.Versions["secret:"+name]
		if slices.Contains(sec.Runners, runner) {
			if version == "" {
				return none, ErrAccess
			}
			parts = append(parts, version)
			continue
		}
		if version == "" { // an older version saved it. Whatever is saved next gives it one, which ends this
			if version, err = v.secretHash(name); err != nil {
				return none, err
			}
		}
		if sec.Store == "" {
			sealed, err := s.DB.SealedSecret(ctx, name)
			if err != nil {
				return none, err
			}
			version += id.Hash(sealed)
		}
		parts = append(parts, "one time", version)
		out.OneTime = append(out.OneTime, domain.OneTimeKey{Variable: variable, Secret: name, Store: sec.Store, Key: sec.Key})
	}
	for _, k := range a.Keys() {
		st, version, err := v.asking(k.Store)
		if err != nil {
			return none, err
		}
		d, err := kindOf(st.Kind)
		if err != nil {
			return none, Stopped("the store " + k.Store + " can't be read: " + err.Error())
		}
		if d.CheckKey(k.Key) != nil {
			return none, Stopped(domain.Quote(k.Key) + " isn't a whole key of the store " + k.Store + ". " + d.Display.Key.Help)
		}
		parts = append(parts, "one time", k.Variable, k.Store, k.Key, version)
		out.OneTime = append(out.OneTime, domain.OneTimeKey{Variable: k.Variable, Store: k.Store, Key: k.Key})
	}
	out.Version = id.Hash(strings.Join(parts, "\x00"))
	return out, nil
}

// asking finds a store whose keys the responder may ask for, and what an approval of one rests on.
func (v Settings) asking(name string) (SecretStore, string, error) {
	i := slices.IndexFunc(v.Stores, func(st SecretStore) bool { return st.Name == name })
	if i < 0 {
		return SecretStore{}, "", Stopped("there's no store " + domain.Quote(name))
	}
	version := v.Versions["store:"+name]
	if !v.Stores[i].AskForKeys || version == "" {
		return SecretStore{}, "", Stopped("the store " + name + " doesn't let the responder ask for its keys")
	}
	return v.Stores[i], version, nil
}

// CommandUnchanged is a Stopped error when a script wouldn't get what somebody approved.
func (s Service) CommandUnchanged(ctx context.Context, runner string, a runnerproto.Arguments) error {
	v, err := s.Load(ctx)
	if err != nil {
		return err
	}
	access, err := s.CommandAccess(ctx, v, runner, a)
	if err == nil && access.Version != a.String("_secretVersion") {
		err = ErrAccess
	}
	return err
}

// CommandValues reads what an approved script gets, and records each before it does. The errors go
// to the responder.
func (s Service) CommandValues(ctx context.Context, call domain.ToolCall, runner string, a runnerproto.Arguments) (map[string]string, error) {
	v, err := s.Load(ctx)
	if err != nil {
		return nil, errors.New("could not load secret access")
	}
	access, err := s.CommandAccess(ctx, v, runner, a)
	if err != nil && !errors.As(err, new(Stopped)) {
		return nil, errors.New("could not load secret access")
	}
	if err != nil {
		return nil, err
	}
	if access.Version != a.String("_secretVersion") {
		return nil, ErrAccess
	}
	oneTime := map[string]domain.OneTimeKey{}
	for _, k := range access.OneTime {
		oneTime[k.Variable] = k
	}
	if len(oneTime) > 0 {
		// Whoever approves is checked when they do. This doesn't rely on it, because it's all that
		// stands between a script and a key that nobody allowed.
		by, err := s.DB.User(ctx, call.DecidedBy)
		if err != nil || by.Disabled || by.Role != domain.RoleAdmin || !call.NeedsAdmin() {
			return nil, Stopped("no admin approved it")
		}
	}
	used := func(variable, id, name string) error {
		data := map[string]string{"call": call.ID, "runner": runner}
		if k, ok := oneTime[variable]; ok {
			maps.Copy(data, OneTimeAudit(k))
			data["approvedBy"] = call.DecidedBy
		}
		if err := s.DB.AppendAudit(ctx, call.Actor, "secret.use", "secret", id, name, data); err != nil {
			return errors.New("could not record secret use")
		}
		return nil
	}
	refs, _ := runnerproto.Bindings(a.String("secrets"))
	values := map[string]string{}
	opened := map[string]*openStore{}
	defer s.closeAll(opened)
	for variable, name := range refs {
		if err := used(variable, name, name); err != nil {
			return nil, err
		}
		sec, _ := v.secret(name)
		if sec.Store != "" {
			values[variable], err = s.fetch(ctx, v, opened, sec.Store, sec.Key)
		} else if values[variable], err = s.Secrets.Secret(ctx, name); err != nil {
			err = errors.New("could not read the secret")
		}
		if err != nil {
			return nil, err
		}
	}
	for _, k := range a.Keys() {
		if err := used(k.Variable, k.Store+"/"+k.Key, k.Key); err != nil {
			return nil, err
		}
		if values[k.Variable], err = s.fetch(ctx, v, opened, k.Store, k.Key); err != nil {
			return nil, err
		}
	}
	for _, value := range values {
		if !runnerproto.ValidValue(value) {
			return nil, errors.New("the secret must be valid text with at least 8 characters, no NUL and at most 8192 bytes")
		}
	}
	return values, nil
}

// SameKey reports whether two are for the same key, whichever way it's written.
func (v Settings) SameKey(a, b domain.OneTimeKey) bool {
	if a.Store == "" && b.Store == "" {
		return a.Secret == b.Secret
	}
	return a.Store == b.Store && strings.EqualFold(v.plain(a), v.plain(b))
}

func (v Settings) plain(k domain.OneTimeKey) string {
	i := slices.IndexFunc(v.Stores, func(st SecretStore) bool { return st.Name == k.Store })
	if i < 0 {
		return k.Key
	}
	d, err := kindOf(v.Stores[i].Kind)
	if err != nil || d.Plain == nil {
		return k.Key
	}
	return d.Plain(k.Key)
}

// OneTimeAudit is what the audit log says about a secret that was allowed for a single run.
func OneTimeAudit(k domain.OneTimeKey) map[string]string {
	data := map[string]string{"uses": "once"}
	if k.Store != "" {
		data["store"], data["key"] = k.Store, k.Key
	}
	return data
}
