package statuspage

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// site is what the operator's settings contribute to every page.
type site struct {
	Title        string
	Description  string
	Logo         string
	SupportURL   string
	Zone         string
	Style        string // the stylesheet's name, with a version that changes with its content
	CanSubscribe bool
	logoSource   string // what the content security policy must allow for the logo
}

func newSite(s domain.StatusPageSettings, canSubscribe bool) site {
	logo, source := logoURL(s.LogoURL)
	return site{
		Title: s.Title, Description: s.Description, Zone: s.Timezone,
		Logo: logo, logoSource: source, SupportURL: supportURL(s.SupportURL),
		Style: styleName + "?v=" + hashOf(style(s.AccentColor)), CanSubscribe: canSubscribe,
	}
}

// A host is copied into a security policy, where a stray ; or space would add rules.
var plainHost = regexp.MustCompile(`^[A-Za-z0-9.-]+(:\d+)?$`)

// logoURL accepts a path on this origin or an https address, and nothing else.
func logoURL(raw string) (logo, source string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil {
		return "", ""
	}
	if u.Scheme == "https" && plainHost.MatchString(u.Host) {
		return u.String(), "https://" + u.Host
	}
	if u.Scheme == "" && u.Host == "" && strings.HasPrefix(u.Path, "/") {
		return u.String(), ""
	}
	return "", ""
}

func supportURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	switch {
	case (u.Scheme == "https" || u.Scheme == "http") && u.Host != "":
		return u.String()
	case u.Scheme == "mailto" && u.Opaque != "":
		return u.String()
	}
	return ""
}

// forCopy points the logo at the live site, because a static copy doesn't hold it.
func (s site) forCopy(home *url.URL) site {
	if s.Logo == "" || s.logoSource != "" || !plainHost.MatchString(home.Host) {
		return s
	}
	ref, err := url.Parse(s.Logo)
	if err != nil {
		return s
	}
	s.Logo = home.ResolveReference(ref).String()
	s.logoSource = home.Scheme + "://" + home.Host
	return s
}

// policy is the content security policy of an HTML page.
func (s site) policy() string {
	images := "'self'"
	if s.logoSource != "" {
		images += " " + s.logoSource
	}
	return strings.Join([]string{
		"default-src 'none'", "base-uri 'none'", "connect-src 'self'", "font-src 'self'", "form-action 'none'",
		"img-src " + images, "script-src " + scriptHash, "style-src 'self'",
	}, "; ")
}
