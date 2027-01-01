package config

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"
)

// Relay is what `firstline relay` needs. It has no database and no data directory.
type Relay struct {
	Listen string
	// URL is where servers and phones reach it. It's part of every address it gives out.
	URL *url.URL
	// Secret seals those addresses, so with another one they all stop working.
	Secret         string
	TrustedProxies []netip.Prefix
	// App is the bundle ID of the app, and the rest is the key that Apple gave its developer.
	App, AppleTeam, AppleKeyID, AppleKey string
}

func LoadRelay(lookup Lookup) (*Relay, error) {
	r := reader{lookup: lookup}
	c := &Relay{
		Listen:         r.str("RELAY_LISTEN", ":8080"),
		Secret:         r.str("RELAY_SECRET", ""),
		App:            r.str("RELAY_APP", ""),
		AppleTeam:      r.str("RELAY_APPLE_TEAM", ""),
		AppleKeyID:     r.str("RELAY_APPLE_KEY_ID", ""),
		AppleKey:       r.str("RELAY_APPLE_KEY", ""),
		TrustedProxies: r.proxies(),
	}
	u, err := url.Parse(strings.TrimRight(r.str("RELAY_URL", ""), "/"))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.String() != "https://"+u.Host {
		r.fail("RELAY_URL", "must look like https://push.example.com, with nothing after it")
	}
	c.URL = u
	if len(c.Secret) < 32 {
		r.fail("RELAY_SECRET", "must be at least 32 characters")
	}
	for _, v := range [][2]string{{"RELAY_APP", c.App}, {"RELAY_APPLE_TEAM", c.AppleTeam}, {"RELAY_APPLE_KEY_ID", c.AppleKeyID}, {"RELAY_APPLE_KEY", c.AppleKey}} {
		if v[1] == "" {
			r.fail(v[0], "is required")
		}
	}
	return c, errors.Join(r.errs...)
}
