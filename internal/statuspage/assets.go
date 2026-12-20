package statuspage

import (
	"context"
	"crypto/sha256"
	_ "embed" // for the files below
	"encoding/base64"
	"fmt"
	"html/template"
	"net/http"
	"strings"
)

const (
	styleName = "assets/style.css"
	fontName  = "assets/signal.woff2"
)

var (
	//go:embed assets/style.css
	styleSource string
	//go:embed assets/page.js
	scriptSource string
	// Overpass at weight 760, cut down to Latin, with its line metrics moved so capitals
	// sit in the middle of a line. The licence is in signal-OFL.txt.
	//go:embed assets/signal.woff2
	font []byte
)

var (
	baseStyle  = squeeze(styleSource)
	pageScript = template.JS(squeeze(scriptSource)) //nolint:gosec // our own file
	scriptHash = func() string {
		sum := sha256.Sum256([]byte(pageScript))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}()
)

// squeeze drops indentation, blank lines and whole-line comments from a source file.
func squeeze(source string) string {
	var out strings.Builder
	for _, line := range strings.Split(source, "\n") {
		line = strings.TrimSpace(line)
		comment := strings.HasPrefix(line, "//") || strings.HasPrefix(line, "/*") && strings.HasSuffix(line, "*/")
		if line == "" || comment {
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

// Page backgrounds in the stylesheet, which the accent colour has to stand out from.
const (
	lightPaper = "#f6f8f8"
	darkPaper  = "#0f1416"
)

// style is the stylesheet with the operator's accent colour, adjusted for each theme.
func style(accent string) []byte {
	return []byte(baseStyle + fmt.Sprintf(":root{--accent:%s}\n@media(prefers-color-scheme:dark){:root{--accent:%s}}\n",
		readable(accent, lightPaper), readable(accent, darkPaper)))
}

// shape is a status drawn as a road sign: each has its own outline as well as a colour.
type shape struct {
	Name  string
	Path  string
	Color string // for browser tabs, readable on light and dark ones
}

var shapes = []shape{
	{"operational", "M12 1a11 11 0 1 0 0 22 11 11 0 0 0 0-22zM10.4 17.2 5.5 12.3l2-2 2.9 2.9 6.1-6.1 2 2z", "#25936a"},
	{"degraded", "M13.3 1.8a1.5 1.5 0 0 0-2.6 0L.7 20.3A1.5 1.5 0 0 0 2 22.5h20a1.5 1.5 0 0 0 1.3-2.2zM10.6 8h2.8l-.4 7h-2zM10.6 16.6h2.8v2.8h-2.8z", "#d08a00"},
	{"outage", "M7.4 1h9.2L23 7.4v9.2L16.6 23H7.4L1 16.6V7.4zM8.4 6.4l-2 2L10 12l-3.6 3.6 2 2L12 14l3.6 3.6 2-2L14 12l3.6-3.6-2-2L12 10z", "#dc3a34"},
	{"maintenance", "M10.9 1a1.5 1.5 0 0 1 2.2 0L23 10.9a1.5 1.5 0 0 1 0 2.2L13.1 23a1.5 1.5 0 0 1-2.2 0L1 13.1a1.5 1.5 0 0 1 0-2.2zM7 8.8v2.4h10V8.8zM7 12.8v2.4h10v-2.4z", "#3f78d8"},
	{stateNone, "M12 1a11 11 0 1 0 0 22 11 11 0 0 0 0-22z", "#7c8a91"},
}

func iconName(state string) string { return "assets/" + state + ".svg" }

func (s shape) icon() []byte {
	return []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path fill="` + s.Color + `" fill-rule="evenodd" d="` + s.Path + `"/></svg>`)
}

// plainAssets are the files that are the same on every install.
var plainAssets = func() map[string]content {
	files := map[string]content{fontName: fixed("font/woff2", font)}
	for _, s := range shapes {
		files[iconName(s.Name)] = fixed("image/svg+xml", s.icon())
	}
	return files
}()

func styleContent(accent string) content { return fixed("text/css; charset=utf-8", style(accent)) }

func (s *Service) serveAsset(w http.ResponseWriter, r *http.Request) {
	name := "assets/" + r.PathValue("name")
	file, known := plainAssets[name]
	if !known && name != styleName {
		s.serveNotFound(w, r)
		return
	}
	res, err := s.cache.get(r.Context(), r.URL.Path, func(ctx context.Context) (content, error) {
		if known {
			return file, nil
		}
		settings, err := s.Settings.Settings(ctx)
		return styleContent(settings.StatusPage.AccentColor), err
	})
	if err != nil {
		// Any page needs its stylesheet, even one that says the database is gone.
		res, err = styleContent("").respond(nil)
	}
	if err != nil {
		s.serveUnavailable(w, r)
		return
	}
	caching := "public, max-age=604800"
	if name == styleName {
		// Only a stylesheet that matches the version asked for may be kept for good. During
		// an update, another replica may still serve the old one.
		caching = "public, max-age=15"
		if r.URL.Query().Get("v") == res.hash {
			caching = "public, max-age=31536000, immutable"
		}
	}
	send(w, r, res, caching)
}
