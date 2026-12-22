package configfile

import (
	"encoding/json"
	"net/mail"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/codehost"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

var slug = regexp.MustCompile(`^[a-z0-9]+(?:[-_][a-z0-9]+)*$`)
var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func (f *files) expand(pos position, value string, lookup func(string) (string, bool)) string {
	return variable.ReplaceAllStringFunc(value, func(match string) string {
		name := match[2 : len(match)-1]
		if lookup != nil {
			if v, ok := lookup(name); ok && v != "" {
				return v
			}
		}
		f.bad(pos, "Missing environment variable %s", name)
		return ""
	})
}

func (f *files) expandConfig(pos position, v any, lookup func(string) (string, bool)) any {
	switch x := v.(type) {
	case string:
		return f.expand(pos, x, lookup)
	case map[string]any:
		for k, a := range x {
			x[k] = f.expandConfig(pos, a, lookup)
		}
	case []any:
		for i, a := range x {
			x[i] = f.expandConfig(pos, a, lookup)
		}
	// Channel settings are text, but YAML reads an unquoted chat ID as a number.
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	}
	return v
}

func (f *files) unique(pos position, seen map[string]bool, kind, key string) {
	if strings.TrimSpace(key) == "" {
		f.bad(pos, "%s is required", kind)
	}
	if seen[key] {
		f.bad(pos, "Duplicate %s %q", kind, key)
	}
	seen[key] = true
}

func (f *files) named(pos position, seen map[string]bool, key, name string) {
	f.unique(pos, seen, "slug", key)
	if !slug.MatchString(key) {
		f.bad(pos, "Invalid slug %q", key)
	}
	if strings.TrimSpace(name) == "" {
		f.bad(pos, "A name is required")
	}
}

func (f *files) ref(pos position, known map[string]bool, kind, key string) {
	if !known[key] {
		f.bad(pos, "Unknown %s %q", kind, key)
	}
}

func (f *files) runner(pos position, known map[string]string, name string) {
	if name != "" && known[name] == "" {
		f.bad(pos, "Unknown runner %q", name)
	}
}

func (f *files) validate(d Deps, runners map[string]string) {
	groups, components, sources := map[string]bool{}, map[string]bool{}, map[string]bool{}
	tokens := map[string]bool{}
	token := func(pos position, raw string) string {
		if variable.FindString(raw) != raw || raw == "" {
			f.bad(pos, "A token must be an environment variable")
			return ""
		}
		v := f.expand(pos, raw, d.Lookup)
		if v == "" {
			return ""
		}
		if tokens[v] {
			f.bad(pos, "Duplicate token")
		}
		if strings.ContainsAny(v, "/ ?#\r\n") || len(v) < 8 {
			f.bad(pos, "Use a URL-safe token of at least eight characters")
		}
		tokens[v] = true
		return v
	}
	for _, x := range f.groups {
		f.named(x.field("slug"), groups, x.v.Slug, x.v.Name)
	}
	deps := map[string][]string{}
	for _, x := range f.components {
		v := x.v
		f.named(x.field("slug"), components, v.Slug, v.Name)
		if v.Group != "" {
			f.ref(x.field("group"), groups, "group", v.Group)
		}
		f.runner(x.field("runner"), runners, v.Runner)
		deps[v.Slug] = v.DependsOn
	}
	for _, x := range f.components {
		seen := map[string]bool{}
		for _, up := range x.v.DependsOn {
			f.ref(x.field("dependsOn"), components, "component", up)
			f.unique(x.field("dependsOn"), seen, "dependency", up)
		}
		if domain.DependsOnItself(deps, x.v.Slug) {
			f.bad(x.field("dependsOn"), "Dependency cycle involving %s", x.v.Slug)
		}
	}
	for i, x := range f.sources {
		f.unique(x.field("name"), sources, "source name", x.v.Name)
		src, err := x.v.source()
		if err == nil {
			err = d.ValidateSource(src)
		}
		if x.v.Kind == "" {
			f.bad(x.pos, "Source %q needs a kind", x.v.Name)
		} else if unknown(err) {
			f.lacks(x.pos, "Source "+strconv.Quote(x.v.Name), err)
			f.sources[i].skip = true
		} else if err != nil {
			f.bad(x.pos, "Source %q: %v", x.v.Name, err)
		}
		f.sources[i].v.Token = token(x.field("token"), x.v.Token)
	}
	for _, x := range f.checks {
		v := x.v
		if v.Source != "" {
			f.ref(x.field("source"), sources, "source", v.Source)
		}
		f.check(x.field("component"), components, v.Component, v.Impact, v.GraceSeconds)
		f.glob(x.pos, v.MatchName)
		for _, g := range v.MatchLabels {
			f.glob(x.pos, g)
		}
	}
	monitors, slugs := map[string]bool{}, map[string]bool{}
	for i, x := range f.monitors {
		v := x.v
		f.unique(x.field("name"), monitors, "monitor name", v.Name)
		f.runner(x.field("runner"), runners, v.Runner)
		f.check(x.field("component"), components, v.Component, v.Impact, v.GraceSeconds)
		m := v.monitor()
		if err := d.ValidateMonitor(&m); err != nil {
			f.bad(x.pos, "Monitor %q: %v", v.Name, err)
		}
		f.monitors[i].v.Config, f.monitors[i].v.Timeout, f.monitors[i].v.Failures = m.Config, m.TimeoutSeconds, m.FailuresToFire
		if v.Slug != "" {
			f.unique(x.field("slug"), slugs, "slug", v.Slug)
		}
		switch {
		case v.Kind != domain.MonitorHeartbeat:
			if v.Token != "" {
				f.bad(x.field("token"), "Only heartbeats use tokens")
			}
		case v.Token != "":
			v.Token = token(x.field("token"), v.Token)
			if domain.IsUUID(v.Token) { // any spelling of it reaches the job's address
				v.Token = strings.ToLower(v.Token)
			}
			f.monitors[i].v.Token = v.Token
		case v.Slug == "":
			f.bad(x.pos, "Heartbeat %q needs a slug or a token", v.Name)
		}
	}
	if x := f.pingKey; x != nil {
		if x.v = token(x.pos, x.v); x.v != "" {
			if err := domain.ValidatePingKey(x.v); err != nil {
				f.bad(x.pos, "Ping %v", err) // the error starts with "key: "
			}
		}
	}
	f.people(d)
	stores := map[string]bool{}
	for i, x := range f.stores {
		f.unique(x.field("name"), stores, "secret store name", x.v.Name)
		problems := len(f.errors)
		if kind, ok := secretstores.Providers.Lookup(x.v.Kind); ok {
			for _, field := range kind.Provider.Fields {
				if value := x.v.Config[field.Name]; field.Secret && value != "" {
					x.v.Config[field.Name] = f.expand(x.field("config"), value, d.Lookup)
				}
			}
		}
		if len(f.errors) > problems {
			continue
		}
		what := "Secret store " + strconv.Quote(x.v.Name)
		if err := d.requestService().CheckStore(x.v); x.v.Kind == "" {
			f.bad(x.pos, "%s needs a kind", what)
		} else if unknown(err) {
			f.lacks(x.field("kind"), what, err)
			f.stores[i].skip = true
		} else if err != nil {
			f.bad(x.field("config"), "%s: %v", what, err)
		}
	}
	names := map[string]bool{}
	if x := f.app; x != nil {
		x.v.PrivateKey = f.expand(x.field("privateKey"), x.v.PrivateKey, d.Lookup)
	}
	for _, x := range f.repos {
		f.unique(x.field("name"), names, "repository", x.v.Name)
		if ch := x.v.Changes; ch != nil {
			ch.Token = f.expand(x.field("changes"), ch.Token, d.Lookup)
			if host, _, err := codehost.Resolve(x.v.URL); ch.Token == "" && !ch.GitHubApp && err == nil && host.Has("token") {
				f.bad(x.field("changes"), "Supply a workflow token")
			}
		}
		c := x.v.Credential
		if c == nil {
			if !x.v.Public {
				f.bad(x.pos, "Repository %q needs a credential, or public: true if anyone can read it", x.v.Name)
			}
			continue
		}
		for _, field := range []*string{&c.Token, &c.Username, &c.PrivateKey, &c.KnownHosts} {
			*field = f.expand(x.field("credential"), *field, d.Lookup)
		}
	}
	books, policies := map[string]bool{}, map[string]bool{}
	for _, x := range f.books {
		f.named(x.field("slug"), books, x.v.Slug, x.v.Title)
		for _, key := range x.v.Components {
			f.ref(x.field("components"), components, "component", key)
		}
		for _, glob := range x.v.Checks {
			f.glob(x.pos, glob)
		}
	}
	for _, x := range f.policies {
		f.unique(x.pos, policies, "policy rule name", x.v.Name)
		if err := x.v.rule().Validate(); err != nil {
			f.bad(x.pos, "%v", err)
		}
		for _, key := range x.v.Components {
			if !strings.ContainsAny(key, "*?[") {
				f.ref(x.field("components"), components, "component", key)
			}
		}
	}
}

func (f *files) glob(pos position, g string) {
	if _, err := path.Match(g, ""); err != nil {
		f.bad(pos, "Invalid pattern %q", g)
	}
}

func (f *files) check(pos position, components map[string]bool, key string, impact *domain.Impact, grace *int64) {
	if key != "" {
		f.ref(pos, components, "component", key)
	}
	if impact != nil && !impact.Valid() {
		f.bad(pos, "Unknown impact")
	}
	if grace != nil && (*grace < 0 || *grace > 86400) {
		f.bad(pos, "Grace must be between 0 and 86400 seconds")
	}
}

func (f *files) zone(pos position, zone string) {
	if _, err := time.LoadLocation(zone); err != nil || zone == "Local" {
		f.bad(pos, "Unknown time zone %q", zone)
	}
}

func (f *files) channel(pos position, ch *channel, d Deps) {
	if ch.Config == nil {
		ch.Config = map[string]any{}
	}
	problems := len(f.errors)
	f.expandConfig(pos, ch.Config, d.Lookup)
	if len(f.errors) > problems {
		return
	}
	raw, err := json.Marshal(ch.Config)
	if err == nil {
		ch.summary, err = d.ValidateChannel(ch.Kind, raw)
	}
	if ch.Kind == "" {
		f.bad(pos, "Channel %q needs a kind", ch.Name)
	} else if unknown(err) {
		f.lacks(pos, "Channel "+strconv.Quote(ch.Name), err)
		ch.skip = true
	} else if err != nil {
		f.bad(pos, "Channel %q: %v", ch.Name, err)
	}
	ch.stored = string(raw)
}

func (f *files) people(d Deps) {
	users, rotas, policies := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, x := range f.users {
		v := &f.users[i].v
		v.Email = strings.ToLower(v.Email)
		f.unique(x.pos, users, "email", v.Email)
		if a, err := mail.ParseAddress(v.Email); err != nil || a.Address != v.Email {
			f.bad(x.pos, "Invalid email address")
		}
		if !v.Role.Valid() {
			f.bad(x.field("role"), "Unknown role")
		}
		if v.Timezone == "" {
			v.Timezone = "UTC"
		}
		if v.Name == "" {
			v.Name = v.Email
		}
		f.zone(x.field("timezone"), v.Timezone)
		for _, w := range v.Hours {
			_, start := time.Parse("15:04", w.Start)
			_, end := time.Parse("15:04", w.End)
			if len(w.Days) == 0 || start != nil || end != nil && w.End != "24:00" {
				f.bad(x.pos, "Invalid hours window")
			}
			for _, day := range w.Days {
				if day < 0 || day > 6 {
					f.bad(x.pos, "Days must be between 0 and 6")
				}
			}
		}
		names := map[string]bool{}
		for n := range v.Channels {
			f.unique(x.pos, names, "channel name", v.Channels[n].Name)
			f.channel(x.field("channels"), &v.Channels[n], d)
		}
	}
	for _, x := range f.rotas {
		v := x.v
		f.named(x.field("slug"), rotas, v.Slug, v.Name)
		f.zone(x.field("timezone"), v.Timezone)
		if v.ShiftDays < 1 || v.ShiftDays > 90 || len(v.Members) == 0 || v.StartsAt.IsZero() {
			f.bad(x.pos, "A rota needs a start, shifts of 1 to 90 days and members")
		}
		for _, email := range v.Members {
			f.ref(x.field("members"), users, "user", strings.ToLower(email))
		}
	}
	hasDefault := false
	for _, x := range f.escalations {
		v := x.v
		f.named(x.field("slug"), policies, v.Slug, v.Name)
		if v.Default && hasDefault {
			f.bad(x.pos, "Only one escalation policy can be the default")
		}
		hasDefault = hasDefault || v.Default
		if v.Repeat < 1 || v.Repeat > 10 || len(v.Steps) == 0 || len(v.Steps) > 10 {
			f.bad(x.pos, "An escalation policy needs 1 to 10 steps, repeated 1 to 10 times")
		}
		for _, st := range v.Steps {
			if st.Wait < 1 || st.Wait > 10080 || len(st.Targets) == 0 {
				f.bad(x.pos, "Each step needs targets and a wait of 1 to 10080 minutes")
			}
			for _, target := range st.Targets {
				if (target.User == "") == (target.Rota == "") {
					f.bad(x.pos, "Specify one user or rota per target")
					continue
				}
				if target.User != "" {
					f.ref(x.field("steps"), users, "user", strings.ToLower(target.User))
				} else {
					f.ref(x.field("steps"), rotas, "rota", target.Rota)
				}
			}
		}
	}
	for _, x := range f.components {
		if slug := x.v.EscalationPolicy; slug != "" {
			f.ref(x.field("escalationPolicy"), policies, "escalation policy", slug)
		}
	}
}
