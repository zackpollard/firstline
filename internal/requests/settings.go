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
	Clock   clock.Clock
	Log     *slog.Logger
}

type Catalog struct {
	Stores   []SecretStore   `json:"secretStores"`
	Secrets  []RequestSecret `json:"secrets"`
	Requests []Request       `json:"requests"`
	Managed  map[string]bool `json:"managed,omitempty"`
	Revision string          `json:"revision,omitempty"`
}

type SecretStore struct {
	Name   string            `json:"name"`
	Kind   string            `json:"kind"`
	Config map[string]string `json:"config" doc:"The settings its kind asks for. The login is never returned. Leave it out to keep it, unless an address changes."`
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
	// Versions has a hash for each request of what an approval of it rests on, and when that
	// last changed.
	Versions map[string]string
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
	return v, err
}

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var secretName = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (s Service) Save(ctx context.Context, by domain.Actor, old Settings, next Catalog) (Catalog, error) {
	// Redacting the login from the saved copy must leave a retried edit intact.
	next.Stores = append([]SecretStore{}, next.Stores...)
	next.Secrets = append([]RequestSecret{}, next.Secrets...)
	next.Requests = append([]Request{}, next.Requests...)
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
	}
	seen := map[string]bool{}
	for _, sec := range v.Secrets {
		kind, found := stores[sec.Store]
		if seen[sec.Name] || !secretName.MatchString(sec.Name) || slices.Contains(core.GeneratedSecrets, sec.Name) || (sec.Store != "" || sec.Key != "") && (!found || sec.Key == "") {
			return Catalog{}, domain.Invalid("secrets", "give each secret a unique operator name and a valid store and key for references")
		}
		if e, ok := secretstores.Providers.Lookup(kind); ok {
			if err := e.Provider.CheckKey(sec.Key); err != nil {
				return Catalog{}, domain.Invalid("secrets", "%s: %v", sec.Name, err)
			}
		}
		seen[sec.Name] = true
		for _, runner := range sec.Runners {
			if !runnerproto.ValidID(runner) {
				return Catalog{}, domain.Invalid("runners", "use exact runner names")
			}
		}
		if len(sec.Runners) > 0 {
			hash, err := v.hash(Request{}, []string{sec.Name})
			if err != nil {
				return Catalog{}, err
			}
			hash = id.Hash(hash + v.LoginEnc[sec.Store])
			key := "secret:" + sec.Name
			v.Versions[key] = old.Versions[key]
			if !strings.HasPrefix(v.Versions[key], hash) {
				v.Versions[key] = id.New(hash)
			}
		}
		for _, h := range sec.Hosts {
			u, err := url.Parse("https://" + h)
			if err != nil || u.Host != h || u.Hostname() == "" || strings.ContainsAny(h, "*{}") || strings.HasSuffix(h, ":") {
				return Catalog{}, domain.Invalid("hosts", "use exact host names with optional ports")
			}
		}
	}
	seen = map[string]bool{}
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
		// Settings that were changed and put back are new ones. The approvals before that have ended.
		key := r.Name
		if r.Runner != "" {
			key = store.ThroughRunner + r.Name
		}
		v.Versions[key] = old.Versions[key]
		if !strings.HasPrefix(v.Versions[key], hash) {
			v.Versions[key] = id.New(hash)
		}
	}
	v.Revision = id.New("req")
	if err := s.DB.PutSetting(ctx, setting, v, false); err != nil {
		return Catalog{}, err
	}
	return v.Catalog, s.DB.AppendAudit(ctx, by, "requests.put", "settings", setting, "Named requests", nil)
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
