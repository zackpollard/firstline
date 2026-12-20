package statuspage

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func TestHeaders(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOperational)
		f.settings.StatusPage.LogoURL = "https://cdn.example.net/logo.svg"
		for _, path := range []string{"/", "/history", "/nope", "/feed.rss", "/status.json", "/assets/style.css"} {
			h := f.get(path).Header()
			csp := h.Get("Content-Security-Policy")
			if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") || strings.Contains(csp, "unsafe") {
				f.t.Errorf("%s: policy %q", path, csp)
			}
			if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "same-origin" {
				f.t.Errorf("%s: %v", path, h)
			}
			if h.Get("ETag") == "" || h.Get("Vary") != "Accept-Encoding" {
				f.t.Errorf("%s: %v", path, h)
			}
		}
		h := f.get("/").Header()
		if h.Get("Cache-Control") != "public, max-age=15, stale-while-revalidate=60" {
			f.t.Error(h.Get("Cache-Control"))
		}
		if !strings.Contains(h.Get("Content-Security-Policy"), "img-src 'self' https://cdn.example.net;") {
			f.t.Error(h.Get("Content-Security-Policy"))
		}
	})
}

// A browser runs the inline script only if it hashes to what the policy names, byte for byte.
func TestPolicyMatchesTheScriptAsServed(t *testing.T) {
	each(t, func(f *fixture) {
		w := f.get("/")
		scripts := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllStringSubmatch(w.Body.String(), -1)
		if len(scripts) != 1 {
			f.t.Fatalf("%d scripts", len(scripts))
		}
		sum := sha256.Sum256([]byte(scripts[0][1]))
		want := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		if !strings.Contains(w.Header().Get("Content-Security-Policy"), want) {
			f.t.Fatalf("%s isn't in %s", want, w.Header().Get("Content-Security-Policy"))
		}
		// The policy also blocks these, so using one would break the page.
		if regexp.MustCompile(`<style|\sstyle=|\son[a-z]+=|javascript:`).MatchString(w.Body.String()) {
			f.t.Fatal("the page has inline styles or handlers")
		}
	})
}

func TestNotModified(t *testing.T) {
	each(t, func(f *fixture) {
		photos := f.component("Photos", true, domain.StatusOperational)
		tag := f.get("/").Header().Get("ETag")
		// The page is built again after this, and has to come out the same.
		f.clock.Advance(freshFor)
		for _, header := range []string{tag, `"other", ` + tag, "*"} {
			if w := f.get("/", "If-None-Match", header); w.Code != http.StatusNotModified || w.Body.Len() != 0 {
				f.t.Fatalf("%s: %d with %d bytes", header, w.Code, w.Body.Len())
			}
		}
		_, err := f.store.SetComponentStatus(ctx, photos.ID, domain.StatusOutage, f.clock.Now())
		must(f.t, err)
		f.clock.Advance(freshFor)
		if w := f.get("/", "If-None-Match", tag); w.Code != http.StatusOK || w.Header().Get("ETag") == tag {
			f.t.Fatalf("%d after a change", w.Code)
		}
	})
}

func TestCompression(t *testing.T) {
	each(t, func(f *fixture) {
		plain := f.get("/")
		for header, want := range map[string]string{"gzip": "gzip", "br, GZIP;q=0.5": "gzip", "": "", "br": "", "gzip;q=0": "", "gzip; q=0.0": ""} {
			w := f.get("/", "Accept-Encoding", header)
			if got := w.Header().Get("Content-Encoding"); got != want {
				f.t.Errorf("%q: %q", header, got)
				continue
			}
			if want == "" {
				continue
			}
			r, err := gzip.NewReader(w.Body)
			must(f.t, err)
			body, err := io.ReadAll(r)
			must(f.t, err)
			if string(body) != plain.Body.String() {
				f.t.Errorf("%q: the content differs", header)
			}
		}
		if f.get("/assets/signal.woff2", "Accept-Encoding", "gzip").Header().Get("Content-Encoding") != "" {
			f.t.Error("compressed a font that's already compressed")
		}
	})
}

func TestManyVisitorsCauseOneBuild(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOperational)
		load := func() {
			var all sync.WaitGroup
			for range 50 {
				all.Go(func() {
					if w := f.get("/"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Photos") {
						f.t.Error(w.Code)
					}
				})
			}
			all.Wait()
		}
		load()
		load()
		if n := f.builds.Load(); n != 1 {
			f.t.Fatalf("built %d times", n)
		}
		f.clock.Advance(freshFor)
		load()
		if n := f.builds.Load(); n != 2 {
			f.t.Fatalf("built %d times after the page expired", n)
		}
	})
}

func TestOldPageWhenTheDatabaseIsGone(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOutage)
		before := f.page("/")
		made := f.service.Clock.Now().Format(time.RFC3339)
		if strings.Contains(before, `id="as-of"`) {
			f.t.Fatal("a live page says how old it is, so it could never be reused")
		}
		f.broken.Store(true)
		for range 3 {
			after := f.page("/")
			if !strings.Contains(after, "Photos is unavailable") || !strings.Contains(after, `<p id="as-of">As of <time datetime="`+made+`"`) {
				f.t.Fatal("the old page is missing, or doesn't say when it's from")
			}
		}
		// A page that was never built has nothing to fall back on.
		f.clock.Advance(freshFor)
		w := f.get("/history")
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Retry-After") == "" {
			f.t.Fatalf("%d %v", w.Code, w.Header())
		}
		if !strings.Contains(w.Body.String(), "</html>") || f.get("/assets/style.css").Code != http.StatusOK {
			f.t.Fatal("the error page isn't a whole page with its stylesheet")
		}
		f.broken.Store(false)
		if strings.Contains(f.page("/"), `id="as-of"`) {
			f.t.Fatal("still marked as old after recovering")
		}
	})
}

func TestUptimeFailureLeavesThePage(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOutage)
		f.noUptime = errors.New("no")
		body := f.page("/")
		if !strings.Contains(body, "Photos is unavailable") || strings.Contains(body, `class="bars"`) {
			f.t.Fatal("want the page without its bars")
		}
	})
}

func TestMadeUpAddressesAreNotKept(t *testing.T) {
	each(t, func(f *fixture) {
		for _, path := range []string{"/incidents/7", "/incidents/8", "/maintenance/x", "/history/1999-01"} {
			f.get(path)
		}
		if n := len(f.service.cache.entries); n != 1 { // the shared 404 page
			f.t.Fatalf("keeps %d pages", n)
		}
	})
}

// An open tab on a page that's withdrawn puts the 404 page in its place, so that one
// needs the same parts and stylesheet.
func TestMissingPageFitsAnOpenTab(t *testing.T) {
	each(t, func(f *fixture) {
		parts := regexp.MustCompile(`<link rel="stylesheet" href="[^"]+">|<div id="(?:signal|content)"|<link rel="icon"`)
		front, missing := f.get("/").Body.String(), f.get("/incidents/7").Body.String()
		if a, b := parts.FindAllString(front, -1), parts.FindAllString(missing, -1); len(a) != 4 || !slices.Equal(a, b) {
			f.t.Fatalf("%q on a page, %q on a missing one", a, b)
		}
	})
}

func TestUnusedPagesAreForgotten(t *testing.T) {
	each(t, func(f *fixture) {
		f.get("/history")
		f.clock.Advance(unusedFor + freshFor + time.Second)
		f.get("/")
		if _, kept := f.service.cache.entries["/history"]; kept {
			f.t.Fatal("kept a page nobody has asked for in an hour")
		}
	})
}

func TestOtherAddresses(t *testing.T) {
	each(t, func(f *fixture) {
		for path, want := range map[string]string{
			"/index.html": "/", "/history/": "/history", "/history/index.html": "/history", "/history/2026-12/index.html": "/history/2026-12",
			"/incidents/4/": "/incidents/4", "/incidents/4/index.html": "/incidents/4", "/maintenance/mnt_1/index.html": "/maintenance/mnt_1",
		} {
			w := f.get(path)
			if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != want {
				f.t.Errorf("%s: %d to %q, want %s", path, w.Code, w.Header().Get("Location"), want)
			}
		}
		for _, path := range []string{"/evil.example.com/", "/incidents/", "/incidents/4/more/", "/app/index.html"} {
			if w := f.get(path); w.Code != http.StatusNotFound {
				f.t.Errorf("%s: %d", path, w.Code)
			}
		}
		if w := f.request(http.MethodPost, "/"); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" {
			f.t.Errorf("POST: %d %v", w.Code, w.Header())
		}
		for _, path := range []string{"/", "/nope"} {
			if w := f.request(http.MethodHead, path); w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
				f.t.Errorf("HEAD %s: %d bytes, %v", path, w.Body.Len(), w.Header())
			}
		}
	})
}

// A replica that still has the old stylesheet must not have it cached for good under the new name.
func TestStylesheetIsKeptOnlyUnderItsOwnVersion(t *testing.T) {
	each(t, func(f *fixture) {
		href := regexp.MustCompile(`href="(/assets/style\.css\?v=\w+)"`).FindStringSubmatch(f.page("/"))[1]
		w := f.get(href)
		if w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" || !strings.Contains(w.Body.String(), "--accent:#") {
			f.t.Fatal(w.Header())
		}
		f.settings.StatusPage.AccentColor = "#0b7285"
		f.clock.Advance(freshFor)
		if got := f.get(href).Header().Get("Cache-Control"); strings.Contains(got, "immutable") {
			f.t.Fatal("the new stylesheet is kept under the old version")
		}
		if strings.Contains(f.page("/"), href) {
			f.t.Fatal("the page asks for the same version after the colour changed")
		}
	})
}

func TestSubscribeLink(t *testing.T) {
	each(t, func(f *fixture) {
		link := `href="/subscribe"`
		if strings.Contains(f.page("/"), link) {
			f.t.Error("shown while the setting is off")
		}
		f.settings.StatusPage.Subscriptions = true
		if !strings.Contains(f.page("/"), link) {
			f.t.Error("not shown while subscriptions work")
		}
		f.service.SubscribeEnabled = nil
		if strings.Contains(f.page("/"), link) {
			f.t.Error("shown without a way to subscribe")
		}
	})
}

func TestTypicalPageIsSmall(t *testing.T) {
	each(t, func(f *fixture) {
		for _, name := range []string{"Photos", "Mail", "Calendar", "Files", "Films", "Music", "Books", "Recipes", "Chat", "Wiki"} {
			f.component(name, true, domain.StatusOperational)
		}
		v := f.incident(domain.Incident{Public: true}, domain.ImpactOutage, f.component("Contacts", true, domain.StatusOutage))
		for range 3 {
			f.update(v, domain.IncidentInvestigating, strings.Repeat("We're still looking into this. ", 6))
		}
		total := 0
		for _, path := range []string{"/", "/assets/style.css", "/assets/signal.woff2", "/assets/outage.svg"} {
			total += f.get(path).Body.Len()
		}
		if total > 50_000 {
			f.t.Fatalf("%d bytes before compression", total)
		}
		f.t.Logf("%d bytes before compression", total)
	})
}

func TestMadeUpAddressesAreNotKeptWithoutADatabase(t *testing.T) {
	each(t, func(f *fixture) {
		f.page("/")
		f.broken.Store(true)
		f.clock.Advance(freshFor)
		for _, path := range []string{"/incidents/7", "/incidents/8", "/maintenance/x", "/history/1999-01"} {
			if w := f.get(path); w.Code != http.StatusServiceUnavailable {
				f.t.Fatalf("%s: %d", path, w.Code)
			}
		}
		if w := f.get("/"); w.Code != http.StatusOK || len(f.service.cache.entries) != 1 {
			f.t.Fatalf("%d, and keeps %d pages instead of just the good one", w.Code, len(f.service.cache.entries))
		}
	})
}
