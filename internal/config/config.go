// Package config reads process settings from the environment. Everything that can
// change at run time lives in the database instead.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	Listen     string
	PublicURL  *url.URL
	StatusHost string
	// StatusURL is the published copy that visitors use, if there is one. It ends in a slash.
	StatusURL      *url.URL
	DataDir        string
	DatabaseURL    string
	SecretKey      string
	ConfigDir      string
	TrustedProxies []netip.Prefix
	// OutboundAllow lists private hosts that people who aren't admins may point channels at.
	OutboundAllow []string
	LogLevel      string
	LogFormat     string
	ReplicaID     string

	SetupToken    string
	WatchToken    string
	MetricsToken  string
	MetricsPublic bool

	OIDC OIDC
	SMTP SMTP

	AnthropicAPIKey string
	ClaudeBin       string
	ClaudeVersion   string
}

type OIDC struct {
	TrustEmail    bool
	Issuer        string
	ClientID      string
	ClientSecret  string
	Name          string
	Scopes        []string
	RoleClaim     string
	AdminRole     string
	ResponderRole string
	ViewerRole    string
	// DefaultRole is given to people whose claim matches nothing. Empty refuses them.
	DefaultRole string
}

func (o OIDC) Enabled() bool { return o.Issuer != "" }

type SMTP struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
	// TLS is "starttls", "tls" or "none".
	TLS string
}

func (s SMTP) Enabled() bool { return s.Host != "" }

// Lookup matches os.LookupEnv.
type Lookup func(string) (string, bool)

// DefaultClaudeVersion is the Claude Code release this build was tested with.
const DefaultClaudeVersion = "2.1.353"

// Load reads FIRSTLINE_* variables. Any of them can be given as NAME_FILE instead,
// naming a file that holds the value.
func Load(lookup Lookup) (*Config, error) {
	r := reader{lookup: lookup}
	c := &Config{
		Listen:          r.str("LISTEN", ":8080"),
		StatusHost:      strings.ToLower(r.str("STATUS_HOST", "")),
		DataDir:         r.str("DATA_DIR", "/data"),
		SecretKey:       r.str("SECRET_KEY", ""),
		ConfigDir:       r.str("CONFIG_DIR", ""),
		LogLevel:        r.str("LOG_LEVEL", "info"),
		LogFormat:       r.oneOf("LOG_FORMAT", "text", "text", "json"),
		ReplicaID:       r.str("REPLICA_ID", hostname()),
		SetupToken:      r.str("SETUP_TOKEN", ""),
		WatchToken:      r.str("WATCH_TOKEN", ""),
		MetricsToken:    r.str("METRICS_TOKEN", ""),
		MetricsPublic:   r.flag("METRICS_PUBLIC"),
		AnthropicAPIKey: r.str("ANTHROPIC_API_KEY", ""),
		ClaudeBin:       r.str("CLAUDE_BIN", ""),
		ClaudeVersion:   r.str("CLAUDE_VERSION", DefaultClaudeVersion),
		OIDC: OIDC{
			TrustEmail:    r.flag("OIDC_TRUST_EMAIL"),
			Issuer:        r.str("OIDC_ISSUER", ""),
			ClientID:      r.str("OIDC_CLIENT_ID", ""),
			ClientSecret:  r.str("OIDC_CLIENT_SECRET", ""),
			Name:          r.str("OIDC_NAME", "single sign-on"),
			Scopes:        strings.Fields(r.str("OIDC_SCOPES", "openid profile email")),
			RoleClaim:     r.str("OIDC_ROLE_CLAIM", "groups"),
			AdminRole:     r.str("OIDC_ADMIN_ROLE", "firstline-admin"),
			ResponderRole: r.str("OIDC_RESPONDER_ROLE", "firstline-responder"),
			ViewerRole:    r.str("OIDC_VIEWER_ROLE", "firstline-viewer"),
			DefaultRole:   r.oneOf("OIDC_DEFAULT_ROLE", "", "", "viewer", "responder", "admin"),
		},
		SMTP: SMTP{
			Host:     r.str("SMTP_HOST", ""),
			Port:     r.number("SMTP_PORT", 587),
			Username: r.str("SMTP_USERNAME", ""),
			Password: r.str("SMTP_PASSWORD", ""),
			From:     r.str("SMTP_FROM", ""),
			TLS:      r.oneOf("SMTP_TLS", "starttls", "starttls", "tls", "none"),
		},
	}
	c.OutboundAllow = strings.Fields(strings.ToLower(strings.ReplaceAll(r.str("OUTBOUND_ALLOW", ""), ",", " ")))
	c.DatabaseURL = r.str("DATABASE_URL", "sqlite://"+filepath.Join(c.DataDir, "firstline.db"))
	public := r.str("PUBLIC_URL", "http://localhost:8080")
	if u, err := url.Parse(strings.TrimRight(public, "/")); err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.String() != u.Scheme+"://"+u.Host {
		r.fail("PUBLIC_URL", "must look like https://firstline.example.com, with nothing after it and no user name in it")
	} else {
		c.PublicURL = u
	}
	// One that matches no request would serve the console where only the status page should be.
	if u, err := url.Parse("//" + c.StatusHost); err != nil || u.Host != c.StatusHost {
		r.fail("STATUS_HOST", "must be a host name on its own, such as status.example.com")
	}
	c.StatusURL = r.statusURL(c)
	c.TrustedProxies = r.proxies()
	if c.SecretKey != "" && len(c.SecretKey) < 32 {
		r.fail("SECRET_KEY", "must be at least 32 characters")
	}
	if strings.HasPrefix(c.DatabaseURL, "postgres") && c.SecretKey == "" {
		r.fail("SECRET_KEY", "is required with Postgres, because every replica must use the same key")
	}
	if c.OIDC.Enabled() && (c.OIDC.ClientID == "" || c.OIDC.ClientSecret == "") {
		r.fail("OIDC_CLIENT_ID", "and OIDC_CLIENT_SECRET are required with OIDC_ISSUER")
	}
	if c.SMTP.Enabled() && c.SMTP.From == "" {
		r.fail("SMTP_FROM", "is required with SMTP_HOST")
	}
	return c, errors.Join(r.errs...)
}

func (r *reader) proxies() (list []netip.Prefix) {
	for _, p := range strings.Fields(strings.ReplaceAll(r.str("TRUSTED_PROXIES", ""), ",", " ")) {
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			addr, addrErr := netip.ParseAddr(p)
			if addrErr != nil {
				r.fail("TRUSTED_PROXIES", "%q isn't an address or range", p)
				continue
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		list = append(list, prefix)
	}
	return list
}

// statusURL reads the address of a published copy, or nil.
func (r *reader) statusURL(c *Config) *url.URL {
	raw := r.str("STATUS_URL", "")
	if raw == "" {
		return nil
	}
	u, err := url.Parse(strings.TrimRight(raw, "/") + "/")
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || strings.ContainsAny(raw, " ?#\\") || strings.HasSuffix(u.Host, ":") {
		r.fail("STATUS_URL", "must look like https://status.example.com, with a path if the copy has one, and without a query or a user name")
		return nil
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); u.Port() != "" && (err != nil || port == 0) {
		r.fail("STATUS_URL", "must use a port from 1 to 65535")
		return nil
	}
	if c.PublicURL != nil && u.Path == "/" && strings.EqualFold(u.Host, c.LiveStatusURL().Host) {
		r.fail("STATUS_URL", "is where Firstline itself answers. A published copy needs its own address, because links to confirm a subscription or end it still lead to Firstline")
		return nil
	}
	return u
}

// LiveStatusURL is where Firstline itself serves the status page and answers subscribers.
func (c *Config) LiveStatusURL() *url.URL {
	if c.StatusHost == "" {
		return c.PublicURL
	}
	return &url.URL{Scheme: c.PublicURL.Scheme, Host: c.StatusHost}
}

// StatusPageURL is where visitors find the status page: the published copy, if there is one.
func (c *Config) StatusPageURL() *url.URL {
	if c.StatusURL != nil {
		return c.StatusURL
	}
	return c.LiveStatusURL()
}

// Secure reports whether the console is served over HTTPS.
func (c *Config) Secure() bool { return c.PublicURL.Scheme == "https" }

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "firstline"
	}
	return h
}

type reader struct {
	lookup Lookup
	errs   []error
}

func (r *reader) fail(name, format string, args ...any) {
	r.errs = append(r.errs, fmt.Errorf("FIRSTLINE_%s %s", name, fmt.Sprintf(format, args...)))
}

func (r *reader) str(name, fallback string) string {
	value, ok := r.lookup("FIRSTLINE_" + name)
	path, fromFile := r.lookup("FIRSTLINE_" + name + "_FILE")
	if fromFile && path != "" {
		if ok && value != "" {
			r.fail(name, "and FIRSTLINE_%s_FILE are both set; use one", name)
			return fallback
		}
		data, err := os.ReadFile(path)
		if err != nil {
			r.fail(name+"_FILE", "can't be read: %v", err)
			return fallback
		}
		value, ok = strings.TrimRight(string(data), "\r\n"), true
	}
	if !ok || value == "" {
		return fallback
	}
	return value
}

func (r *reader) oneOf(name, fallback string, allowed ...string) string {
	v := r.str(name, fallback)
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	r.fail(name, "must be one of %s", strings.Join(allowed, ", "))
	return fallback
}

func (r *reader) flag(name string) bool {
	v := r.str(name, "false")
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(name, "must be true or false")
	}
	return b
}

func (r *reader) number(name string, fallback int) int {
	v := r.str(name, strconv.Itoa(fallback))
	n, err := strconv.Atoi(v)
	if err != nil {
		r.fail(name, "must be a whole number")
		return fallback
	}
	return n
}
