// Package requests runs the fixed HTTP requests an admin offers to the responder.
package requests

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/requests/exchange"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/secretbox"
	"github.com/zackpollard/firstline/internal/store"
)

type Service struct {
	DB      *store.Store
	Box     *secretbox.Box
	Secrets core.Secrets
	Runners core.Runners // sends the requests that name a runner
	// Plugin brings this process up to date about the plugins, and says why the one that a store's kind is from
	// doesn't run. It can be left out where nothing is asked of a store.
	Plugin func(ctx context.Context, id string) error
	// Kinds has kinds of stores that come before the ones that everybody sees, for whoever saves what a plugin
	// has that isn't running yet.
	Kinds func(name string) (secretstores.Definition, bool)
	Clock clock.Clock
	Log   *slog.Logger
	// SecretReadTime is what reading a request's secrets may take in all; empty means
	// secretReadTime. A test shortens it so the wait doesn't have to be waited out.
	SecretReadTime time.Duration
}

type Catalog struct {
	Stores   []SecretStore   `json:"secretStores"`
	Secrets  []RequestSecret `json:"secrets"`
	Requests []Request       `json:"requests"`
	Managed  map[string]bool `json:"managed,omitempty"`
	Revision string          `json:"revision,omitempty"`
	// Installed is only in answers. It's part of their version, so whoever enters a login for a plugin that was
	// replaced meanwhile has to look again.
	Installed map[string]string `json:"installed,omitempty" readOnly:"true" doc:"The revision of each plugin that's installed, by its ID. A store's login belongs to its plugin, so whoever enters one compares this with what the plugin's provider says"`
}

type SecretStore struct {
	Name   string            `json:"name"`
	Kind   string            `json:"kind"`
	Config map[string]string `json:"config" doc:"The settings its kind asks for. The login is never returned. Leave it out to keep it, unless an address changes."`
	// AskForKeys stays out of the saved form while it's off, so what was approved before there was
	// such a switch stays approved.
	AskForKeys bool `json:"askForKeys,omitempty" doc:"The responder can search the names of all keys that the login sees, and ask an admin for one of them for a single script."`
}

type RequestSecret struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Runners     []string `json:"runners,omitempty"`
	Hosts       []string `json:"hosts,omitempty"`
	Store       string   `json:"store,omitempty"`
	Key         string   `json:"key,omitempty" doc:"Which secret in the store. The kind of store says what that looks like."`
}

type Request struct {
	Name        string              `json:"name"`
	Description string              `json:"description"`
	Method      string              `json:"method"`
	URL         string              `json:"url"`
	Headers     map[string]string   `json:"headers,omitempty"`
	Body        Body                `json:"body,omitempty" doc:"JSON text"`
	Args        map[string]Argument `json:"args,omitempty"`
	Answer      Answer              `json:"answer,omitempty"`
	Class       domain.ToolClass    `json:"class"`
	Ask         string              `json:"ask,omitempty"`
	// Runner stays out of the saved form while it's empty, so what was approved before there was
	// one stays approved.
	Runner string `json:"runner,omitempty" doc:"The runner to send it from. Without one, the server sends it."`
}

type Argument struct {
	Description string   `json:"description"`
	Values      []string `json:"values,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
}

type (
	Body        = exchange.Body
	Answer      = exchange.Answer
	AnswerField = exchange.AnswerField
)

type Settings struct {
	Catalog
	LoginEnc map[string]string
	// Versions has a hash for each request, secret and store of what an approval rests on, and when
	// that last changed.
	Versions map[string]string
	// Plugins has the requests that came from a plugin, by name.
	Plugins map[string]domain.FromPlugin `json:"-"`
}

// Version is what an approval of a request rests on. One for a runner is saved under another
// key, because a server from before that would send it itself. It finds no version and refuses.
func (v Settings) Version(name string) string {
	return cmp.Or(v.Versions[name], v.Versions[store.ThroughRunner+name])
}

const setting = "namedRequests"

func (s Service) Load(ctx context.Context) (Settings, error) {
	v := Settings{Catalog: Catalog{Stores: []SecretStore{}, Requests: []Request{}, Secrets: []RequestSecret{}, Managed: map[string]bool{}}}
	raw, _, err := s.DB.Setting(ctx, setting)
	if raw != nil {
		err = json.Unmarshal(raw, &v)
	}
	if err != nil {
		return v, err
	}
	v.Plugins, err = s.DB.FromPlugins(ctx, "request")
	for name := range v.Plugins {
		if v.Managed["request/"+name] {
			delete(v.Plugins, name) // the config files took it over
		}
	}
	return v, err
}

// ErrPaused is a request whose plugin is switched off.
const ErrPaused = Stopped("the plugin it came from is switched off")

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var secretName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (s Service) Save(ctx context.Context, by domain.Actor, old Settings, next Catalog) (Catalog, error) {
	// Redacting the login from the saved copy must leave a retried edit intact.
	next.Stores = append([]SecretStore{}, next.Stores...)
	next.Secrets = append([]RequestSecret{}, next.Secrets...)
	next.Requests = append([]Request{}, next.Requests...)
	next.Installed = nil
	v := Settings{Catalog: next, LoginEnc: map[string]string{}, Versions: map[string]string{}}
	stores := map[string]string{}
	for i, st := range v.Stores {
		if _, twice := stores[st.Name]; twice || !slug.MatchString(st.Name) {
			return Catalog{}, domain.Invalid("secretStores", "give each store a unique lowercase slug")
		}
		stores[st.Name] = st.Kind
		var err error
		if v.Stores[i], v.LoginEnc[st.Name], err = s.split(old, st); err != nil {
			return Catalog{}, err
		}
		raw, err := json.Marshal([]any{v.Stores[i], v.LoginEnc[st.Name]})
		if err != nil {
			return Catalog{}, err
		}
		v.renew(old, "store:"+st.Name, id.Hash(string(raw)))
	}
	secrets := map[string]bool{}
	for _, sec := range v.Secrets {
		kind, found := stores[sec.Store]
		if secrets[sec.Name] || !secretName.MatchString(sec.Name) || slices.Contains(core.GeneratedSecrets, sec.Name) || (sec.Store != "" || sec.Key != "") && (!found || sec.Key == "") {
			return Catalog{}, domain.Invalid("secrets", "give each secret a unique operator name and a valid store and key for references")
		}
		if d, err := s.Kind(kind); err == nil {
			// A key that another version took can stay too. It's checked again before anybody asks for it.
			if err := d.CheckKey(sec.Key); err != nil && !slices.ContainsFunc(old.Secrets, func(prev RequestSecret) bool { return prev.Store == sec.Store && prev.Key == sec.Key }) {
				return Catalog{}, domain.Invalid("secrets", "%s: %v", sec.Name, err)
			}
		}
		secrets[sec.Name] = true
		for _, runner := range sec.Runners {
			if !runnerproto.ValidID(runner) {
				return Catalog{}, domain.Invalid("runners", "use exact runner names")
			}
		}
		hash, err := v.secretHash(sec.Name)
		if err != nil {
			return Catalog{}, err
		}
		v.renew(old, "secret:"+sec.Name, hash)
		for _, h := range sec.Hosts {
			u, err := url.Parse("https://" + h)
			if err != nil || u.Host != h || u.Hostname() == "" || strings.ContainsAny(h, "*{}") || strings.HasSuffix(h, ":") {
				return Catalog{}, domain.Invalid("hosts", "use exact host names with optional ports")
			}
		}
	}
	seen := map[string]bool{}
	for i := range v.Requests {
		r := &v.Requests[i]
		if seen[r.Name] {
			return Catalog{}, domain.Invalid("requests", "each name must be unique")
		}
		seen[r.Name] = true
		_, p, err := v.plan(*r, nil)
		if err != nil {
			return Catalog{}, domain.Invalid("requests", "%s: %s", r.Name, err)
		}
		if r.Ask == "" {
			r.Ask = "always"
		}
		hash, err := v.hash(*r, p.Secrets)
		if err != nil {
			return Catalog{}, err
		}
		key := r.Name
		if r.Runner != "" {
			key = store.ThroughRunner + r.Name
		}
		v.renew(old, key, hash)
	}
	if err := s.forget(ctx, "secret", secrets); err != nil {
		return Catalog{}, err
	}
	for from, to := range renamed(old, next) {
		if err := s.DB.RenamePluginItem(ctx, "request", from, to); err != nil {
			return Catalog{}, err
		}
	}
	if err := s.forget(ctx, "request", seen); err != nil {
		return Catalog{}, err
	}
	v.Revision = id.New("req")
	if err := s.DB.PutSetting(ctx, setting, v, false); err != nil {
		return Catalog{}, err
	}
	return v.Catalog, s.DB.AppendAudit(ctx, by, "requests.put", "settings", setting, "Named requests", nil)
}

// renew keeps a version for as long as its hash stays the same. Settings that were changed and put
// back are new ones: the approvals before that have ended.
func (v Settings) renew(old Settings, key, hash string) {
	v.Versions[key] = old.Versions[key]
	if !strings.HasPrefix(v.Versions[key], hash) {
		v.Versions[key] = id.New(hash)
	}
}

// secretHash covers where a secret comes from and may go, with the login of its store.
func (v Settings) secretHash(name string) (string, error) {
	sec, err := v.secret(name)
	if err != nil {
		return "", err
	}
	hash, err := v.hash(Request{}, []string{name})
	return id.Hash(hash + v.LoginEnc[sec.Store]), err
}

// hash covers a request's own settings, and where each secret in it may go and comes from.
// A secret's description and a store's login can change without changing what's sent. The runners
// that may have a secret matter to scripts, whose version is that of no request. A request only
// saves while its own runner is among them.
func (v Settings) hash(r Request, secrets []string) (string, error) {
	parts := []any{r}
	for _, name := range secrets {
		sec, err := v.secret(name)
		if err != nil {
			return "", err
		}
		sec.Description = ""
		if r.Name != "" {
			sec.Runners = nil
		}
		parts = append(parts, sec)
		for _, st := range v.Stores {
			if st.Name == sec.Store {
				st.AskForKeys = false // that's about the keys that nobody entered
				parts = append(parts, st)
			}
		}
	}
	raw, err := json.Marshal(parts)
	return id.Hash(string(raw)), err
}

// Same reports whether two entries are saved as the same thing. An empty list and no list are.
func Same(a, b any) bool {
	x, errX := json.Marshal(a)
	y, errY := json.Marshal(b)
	return errX == nil && errY == nil && string(x) == string(y)
}

func (v Settings) secret(name string) (RequestSecret, error) {
	for _, sec := range v.Secrets {
		if sec.Name == name {
			return sec, nil
		}
	}
	return RequestSecret{}, fmt.Errorf("set allowed hosts for secret %s", name)
}

// renamed finds the requests that have another name now. Whoever edits one sends the whole list, with
// the new one in the place of the old one. A request that came from a plugin is still from there, so
// it's switched off with the plugin, and what the plugin's author wrote stays marked.
func renamed(old Settings, next Catalog) map[string]string {
	found := map[string]string{}
	if len(old.Requests) != len(next.Requests) {
		return found
	}
	has := func(list []Request, name string) bool {
		return slices.ContainsFunc(list, func(r Request) bool { return r.Name == name })
	}
	for i, was := range old.Requests {
		if now := next.Requests[i]; !has(next.Requests, was.Name) && !has(old.Requests, now.Name) && !next.Managed["request/"+now.Name] {
			found[was.Name] = now.Name
		}
	}
	return found
}

// forget unties the requests or secrets that are gone from the plugins they came from. They go by
// their name, so one that's added later under the same name is somebody's own.
func (s Service) forget(ctx context.Context, kind string, here map[string]bool) error {
	from, err := s.DB.FromPlugins(ctx, kind)
	if err != nil {
		return err
	}
	for name := range from {
		if !here[name] {
			if err := s.DB.ForgetPluginItem(ctx, kind, name); err != nil {
				return err
			}
		}
	}
	return nil
}
