package configfile

import (
	"net"
	"net/mail"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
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

func (f *files) validate(d Deps, runners map[string]string) {
	groups, components, sources := map[string]bool{}, map[string]bool{}, map[string]bool{}
	tokens := map[string]bool{}
	token := func(pos position, raw string) string {
		if variable.FindString(raw) != raw || raw == "" {
			f.bad(pos, "A token must be an environment variable")
			return ""
		}
		v := f.expand(pos, raw, d.Lookup)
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
		if v.Runner != "" && runners[v.Runner] == "" {
			f.bad(x.field("runner"), "Unknown runner %q", v.Runner)
		}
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
		switch x.v.Kind {
		case domain.SourceAlertmanager, domain.SourceWebhook, domain.SourceGrafana, domain.SourceHealthchecks, domain.SourceKuma, domain.SourceNetdata:
		default:
			f.bad(x.field("kind"), "Unknown source kind")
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
	monitors := map[string]bool{}
	for i, x := range f.monitors {
		v := x.v
		f.unique(x.field("name"), monitors, "monitor name", v.Name)
		f.check(x.field("component"), components, v.Component, v.Impact, v.GraceSeconds)
		if v.Interval <= 0 || v.Timeout < 0 || v.Failures < 0 {
			f.bad(x.pos, "Invalid monitor interval, timeout or failure count")
		}
		if v.Kind != domain.MonitorHeartbeat && v.Token != "" {
			f.bad(x.pos, "Only heartbeats use tokens")
		}
		switch v.Kind {
		case domain.MonitorHeartbeat:
			f.monitors[i].v.Token = token(x.field("token"), v.Token)
		case domain.MonitorHTTP:
			u, err := url.Parse(v.Config.URL)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
				f.bad(x.pos, "Invalid HTTP monitor URL")
			}
		case domain.MonitorTCP:
			if h, p, err := net.SplitHostPort(v.Config.Address); err != nil || h == "" || p == "" {
				f.bad(x.pos, "TCP monitors need a host and port")
			}
		case domain.MonitorDNS:
			if v.Config.Hostname == "" {
				f.bad(x.pos, "DNS monitors need a hostname")
			}
		default:
			f.bad(x.pos, "Unknown monitor kind")
		}
	}
	f.people(d)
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
		for _, ch := range v.Channels {
			f.unique(x.pos, names, "channel name", ch.Name)
			switch ch.Kind {
			case domain.ChannelPushover, domain.ChannelTelegram, domain.ChannelNtfy, domain.ChannelWebhook,
				domain.ChannelEmail, domain.ChannelWebPush, domain.ChannelTwilioSMS, domain.ChannelTwilioVoice,
				domain.ChannelDiscord, domain.ChannelSlack:
			default:
				f.bad(x.field("channels"), "Unknown channel kind")
			}
			f.expandConfig(x.field("channels"), ch.Config, d.Lookup)
		}
	}
	for _, x := range f.rotas {
		v := x.v
		f.named(x.field("slug"), rotas, v.Slug, v.Name)
		f.zone(x.field("timezone"), v.Timezone)
		if v.ShiftDays < 1 || len(v.Members) == 0 || v.StartsAt.IsZero() {
			f.bad(x.pos, "A rota needs a start, a positive shift length and members")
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
		if v.Repeat < 1 || len(v.Steps) == 0 {
			f.bad(x.pos, "An escalation policy needs steps and a positive repeat count")
		}
		for _, st := range v.Steps {
			if st.Wait < 1 || len(st.Targets) == 0 {
				f.bad(x.pos, "Each step needs targets and a positive wait")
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
}
