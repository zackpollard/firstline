package statuspage

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"net/http"
	"time"
)

//go:embed templates/*.html
var templateFiles embed.FS

const (
	pageFront       = "front.html"
	pageIncident    = "incident.html"
	pageMaintenance = "maintenance.html"
	pageHistory     = "history.html"
	pageMessage     = "message.html"
)

var templates = func() map[string]*template.Template {
	shared := template.Must(template.ParseFS(templateFiles, "templates/layout.html", "templates/parts.html"))
	out := map[string]*template.Template{}
	for _, name := range []string{pageFront, pageIncident, pageMaintenance, pageHistory, pageMessage} {
		out[name] = template.Must(template.Must(shared.Clone()).ParseFS(templateFiles, "templates/"+name))
	}
	return out
}()

// document is what the layout template gets.
type document struct {
	location
	Site   site
	Title  string
	Signal signalView
	// AsOf is set on pages that aren't live: the static copy, and an old page served
	// because a new one couldn't be built.
	AsOf      *moment
	Freshness string
	Policy    string
	Script    template.JS
	Shapes    []shape
	Body      any
}

// placed hands a shared template one value together with the page's location.
type placed struct {
	location
	V any
}

func (l location) With(v any) placed { return placed{l, v} }

// content is something the site can serve. write produces it, marked with its age
// when asOf is set.
type content struct {
	redirect string
	status   int
	media    string
	policy   string
	write    func(asOf *time.Time) ([]byte, error)
}

// page fills in the layout for one page.
func (b base) page(name, title string, signal signalView, body any) content {
	doc := document{
		location: b.location, Site: b.site, Title: title + " – " + b.site.Title, Signal: signal,
		Policy: b.site.policy(), Script: pageScript, Shapes: shapes, Body: body,
	}
	return content{
		status: http.StatusOK, media: "text/html; charset=utf-8", policy: doc.Policy,
		write: func(asOf *time.Time) ([]byte, error) {
			doc := doc
			doc.AsOf = b.momentPtr(asOf)
			if b.static && name != pageFront {
				doc.Freshness = b.File(jsonName)
			}
			var out bytes.Buffer
			if err := templates[name].ExecuteTemplate(&out, "layout", doc); err != nil {
				return nil, fmt.Errorf("render %s: %w", name, err)
			}
			return out.Bytes(), nil
		},
	}
}

// fixed is content that doesn't change with its age.
func fixed(media string, body []byte) content {
	return content{
		status: http.StatusOK, media: media, policy: "default-src 'none'",
		write: func(*time.Time) ([]byte, error) { return body, nil },
	}
}

// response is content ready to send.
type response struct {
	redirect string
	status   int
	media    string
	policy   string
	hash     string
	body     []byte
	zipped   []byte // nil when compressing doesn't help
}

// hashOf names some content by what's in it.
func hashOf(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:8])
}

func (c content) respond(asOf *time.Time) (response, error) {
	if c.redirect != "" {
		return response{status: c.status, redirect: c.redirect}, nil
	}
	body, err := c.write(asOf)
	if err != nil {
		return response{}, err
	}
	var zipped bytes.Buffer
	zip := gzip.NewWriter(&zipped)
	if _, err := zip.Write(body); err != nil {
		return response{}, err
	}
	if err := zip.Close(); err != nil {
		return response{}, err
	}
	res := response{status: c.status, media: c.media, policy: c.policy, hash: hashOf(body), body: body}
	if zipped.Len() < len(body) {
		res.zipped = zipped.Bytes()
	}
	return res, nil
}

func (s *Service) messagePage(b base, status int, signal signalView) content {
	c := b.page(pageMessage, signal.Headline, signal, nil)
	c.status = status
	return c
}

func (s *Service) notFound(b base) content {
	return s.messagePage(b, http.StatusNotFound, signalView{
		State: stateNone, Kicker: "404", Headline: "There's nothing here", Lead: "The address may be wrong, or the page may have been removed.",
	})
}
