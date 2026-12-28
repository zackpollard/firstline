package statuspage

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const cachePages = "public, max-age=15, stale-while-revalidate=60"

// Handler serves the public pages, apart from /subscribe.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.serve(func(ctx context.Context, b base, _ *http.Request) (content, error) {
		return s.frontContent(ctx, b)
	}))
	mux.HandleFunc("GET /incidents/{number}", s.serve(func(ctx context.Context, b base, r *http.Request) (content, error) {
		number, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
		if err != nil || strconv.FormatInt(number, 10) != r.PathValue("number") {
			return content{}, domain.ErrNotFound
		}
		return s.incidentContent(ctx, b, number)
	}))
	mux.HandleFunc("GET /maintenance/{id}", s.serve(func(ctx context.Context, b base, r *http.Request) (content, error) {
		return s.maintenanceContent(ctx, b, r.PathValue("id"))
	}))
	mux.HandleFunc("GET /history", s.serve(func(ctx context.Context, b base, _ *http.Request) (content, error) {
		return s.historyContent(ctx, b, "")
	}))
	mux.HandleFunc("GET /history/{month}", s.serve(func(ctx context.Context, b base, r *http.Request) (content, error) {
		return s.historyContent(ctx, b, r.PathValue("month"))
	}))
	mux.HandleFunc("GET /"+rssName, s.serve(func(ctx context.Context, b base, _ *http.Request) (content, error) {
		return s.rssContent(ctx, b)
	}))
	mux.HandleFunc("GET /"+atomName, s.serve(func(ctx context.Context, b base, _ *http.Request) (content, error) {
		return s.atomContent(ctx, b)
	}))
	mux.HandleFunc("GET /"+jsonName, s.serveJSON)
	mux.HandleFunc("GET /assets/{name}", s.serveAsset)
	mux.HandleFunc("/", s.serveOther)
	return headers(mux)
}

// headers sets what every response needs, whatever it turns out to be.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type builder func(ctx context.Context, b base, r *http.Request) (content, error)

func (s *Service) serve(build builder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The path is all that decides what a page says, so it's also its key.
		res, err := s.cache.get(r.Context(), r.URL.Path, func(ctx context.Context) (page content, err error) {
			return page, s.Store.View(ctx, func(ctx context.Context) error {
				b, err := s.base(ctx)
				if err == nil {
					page, err = build(ctx, b, r)
				}
				return err
			})
		})
		switch {
		case errors.Is(err, domain.ErrNotFound):
			s.serveMissing(w, r)
		case err != nil:
			s.serveUnavailable(w, r)
		case res.redirect != "":
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Location", res.redirect)
			w.WriteHeader(res.status)
		default:
			send(w, r, res, cachePages)
		}
	}
}

func (s *Service) serveJSON(w http.ResponseWriter, r *http.Request) {
	// Public data, so a page elsewhere may show it.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	s.serve(func(ctx context.Context, b base, _ *http.Request) (content, error) { return s.jsonContent(ctx, b) })(w, r)
}

func (s *Service) serveNotFound(w http.ResponseWriter, r *http.Request) {
	res, err := s.cache.get(r.Context(), "404", func(ctx context.Context) (content, error) {
		b, err := s.base(ctx)
		if err != nil {
			return content{}, err
		}
		return s.notFound(b), nil
	})
	if err != nil {
		s.serveUnavailable(w, r)
		return
	}
	send(w, r, res, cachePages)
}

// serveUnavailable is the page for when nothing can be read and no old page is kept.
func (s *Service) serveUnavailable(w http.ResponseWriter, r *http.Request) {
	b := base{location: live, now: s.Clock.Now(), zone: time.UTC, site: newSite(domain.DefaultSettings().StatusPage, false)}
	res, err := s.messagePage(b, http.StatusServiceUnavailable, signalView{
		State: stateNone, Headline: "We can't load this page", Lead: "The status page itself has a problem. Try again in a minute.",
	}).respond(nil)
	if err != nil {
		http.Error(w, "The status page can't be shown right now.", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Retry-After", "30")
	send(w, r, res, "no-store")
}

// serveOther answers every path that isn't a page.
func (s *Service) serveOther(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "This page can only be read.", http.StatusMethodNotAllowed)
		return
	}
	s.serveMissing(w, r)
}

// serveMissing leads addresses from the static copy, such as /history/index.html, to
// the live page. Anything else doesn't exist.
func (s *Service) serveMissing(w http.ResponseWriter, r *http.Request) {
	page := strings.Trim(strings.TrimSuffix(r.URL.Path, "/index.html"), "/")
	if target := "/" + page; target != r.URL.Path && isPage(page) {
		//nolint:gosec // always a path on this host, because isPage fixes how it starts
		http.Redirect(w, r, (&url.URL{Path: target}).EscapedPath(), http.StatusMovedPermanently)
		return
	}
	s.serveNotFound(w, r)
}

// isPage reports whether a path has the shape of one of the site's pages.
func isPage(page string) bool {
	first, rest, nested := strings.Cut(page, "/")
	switch first {
	case "":
		return !nested
	case "history":
		return !strings.Contains(rest, "/")
	case "incidents", "maintenance":
		return rest != "" && !strings.Contains(rest, "/")
	}
	return false
}

func send(w http.ResponseWriter, r *http.Request, res response, caching string) {
	h := w.Header()
	h.Set("Content-Type", res.media)
	h.Set("Content-Security-Policy", res.policy+"; frame-ancestors 'none'")
	h.Set("Cache-Control", caching)
	// Weak, because it names the content and not its encoding.
	h.Set("ETag", `W/"`+res.hash+`"`)
	h.Set("Vary", "Accept-Encoding")
	body := res.body
	if res.zipped != nil && acceptsGzip(r) {
		h.Set("Content-Encoding", "gzip")
		body = res.zipped
	}
	if res.status == http.StatusOK {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(body))
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(res.status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body) // the visitor may have left
	}
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(strings.Join(r.Header.Values("Accept-Encoding"), ","), ",") {
		coding, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		if strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			_, weight, _ := strings.Cut(params, "=")
			v, err := strconv.ParseFloat(strings.TrimSpace(weight), 64)
			return err != nil || v > 0
		}
	}
	return false
}
