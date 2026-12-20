package statuspage

import (
	"path"
	"strings"
)

// location is where a page will live, so that its links can be written to match.
type location struct {
	root   string // what leads back to the front page's directory
	static bool
}

var live = location{root: "/"}

// copyAt is the place of a file in the static copy. Links there are relative, so the
// copy works under any path and from a disk.
func copyAt(name string) location {
	return location{root: strings.Repeat("../", strings.Count(name, "/")), static: true}
}

// Link addresses one of the site's own pages, such as "incidents/4". The front page is "".
// Static links name index.html, because plain object stores don't look for it.
func (l location) Link(page string) string {
	if l.static {
		return l.root + path.Join(page, "index.html")
	}
	return l.root + page
}

// File addresses something that isn't a page, such as "feed.rss".
func (l location) File(name string) string { return l.root + name }

func (l location) Static() bool { return l.static }
