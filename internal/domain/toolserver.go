package domain

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

const maxServerSlug = 32

var serverSlug = regexp.MustCompile(`^[a-z0-9]+(_[a-z0-9]+)*$`)

// Validate checks what a tool server says about itself, without asking it.
func (m MCPServer) Validate() error {
	address, err := url.Parse(m.URL)
	switch {
	case !serverSlug.MatchString(m.Slug) || len(m.Slug) > maxServerSlug:
		return Invalid("slug", "must be up to %d lowercase letters and digits, with single underscores between them", maxServerSlug)
	case m.Slug == "script" || strings.HasPrefix(m.Slug, "script_"):
		return Invalid("slug", "can't start with script, which is how runners' scripts are named")
	case strings.TrimSpace(m.Name) == "":
		return Invalid("name", "is required")
	case err != nil || address.Scheme != "http" && address.Scheme != "https" || address.Hostname() == "":
		return Invalid("url", "must be an http or https address")
	case address.User != nil:
		return Invalid("url", "can't hold a password; put it in a header instead")
	case !m.Class.Valid() || m.Class == ClassPlatform:
		return Invalid("class", "must be read, operate, write or dangerous")
	}
	for _, glob := range m.ReadTools {
		if _, err := path.Match(glob, ""); err != nil || glob == "" {
			return Invalid("readTools", "has a pattern that isn't valid")
		}
	}
	return nil
}
