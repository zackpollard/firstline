package statuspage

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
)

// Render writes the whole public site as static files, with links that work from any
// static host. Every page says when it was made.
func (s *Service) Render(ctx context.Context) (fs.FS, error) {
	files := newCopy()
	// All files come from one view of the database, so they never contradict each other.
	if err := s.Store.View(ctx, func(ctx context.Context) error { return s.renderAll(ctx, files) }); err != nil {
		return nil, err
	}
	tree, err := files.open()
	if err != nil {
		return nil, err
	}
	if err = s.Store.SavePageStamps(ctx, files.changed); err != nil {
		return nil, err
	}
	return tree, nil
}

func (s *Service) renderAll(ctx context.Context, files *staticCopy) error {
	b, err := s.base(ctx)
	if err != nil {
		return err
	}
	b.site = b.site.forCopy(s.BaseURL)
	// There's nothing behind a static copy to take a subscription.
	b.site.CanSubscribe = false

	files.stamps, err = s.Store.PageStamps(ctx)
	if err != nil {
		return err
	}
	page := func(name string, build func(b base) (content, error)) error {
		b := b
		b.location = copyAt(name)
		c, err := build(b)
		if err != nil {
			return fmt.Errorf("render %s: %w", name, err)
		}
		return files.add(name, c, b)
	}
	index := func(name string) string { return path.Join(name, "index.html") }

	err = errors.Join(
		page(index(""), func(b base) (content, error) { return s.frontContent(ctx, b) }),
		page(jsonName, func(b base) (content, error) { return s.jsonContent(ctx, b) }),
		page(rssName, func(b base) (content, error) { return s.rssContent(ctx, b) }),
		page(atomName, func(b base) (content, error) { return s.atomContent(ctx, b) }),
		page(index("history"), func(b base) (content, error) { return s.historyContent(ctx, b, "") }),
		page("404.html", func(b base) (content, error) {
			// Hosts show this one at any depth, so its links can't be relative.
			b.location.root = "/"
			if s.PublishedURL != nil {
				b.location.root = strings.TrimRight(s.PublishedURL.EscapedPath(), "/") + "/"
			}
			return s.notFound(b), nil
		}),
		page(styleName, func(b base) (content, error) { return styleContent(b.settings.AccentColor), nil }),
	)
	if err != nil {
		return err
	}
	for name, c := range plainAssets {
		if err := page(name, func(base) (content, error) { return c, nil }); err != nil {
			return err
		}
	}

	incidents, err := s.Store.PublicIncidentIndex(ctx)
	if err != nil {
		return err
	}
	for _, ref := range incidents {
		if err := page(index(incidentPage(ref.Number)), func(b base) (content, error) { return s.incidentContent(ctx, b, ref.Number) }); err != nil {
			return err
		}
	}
	merged, err := s.Store.PublicMergedNumbers(ctx)
	if err != nil {
		return err
	}
	for _, n := range merged {
		err := page(index(incidentPage(n)), func(b base) (content, error) { return s.incidentContent(ctx, b, n) })
		if err != nil && !errors.Is(err, domain.ErrNotFound) { // the destination can have become private
			return err
		}
	}
	windows, err := s.Store.PublicMaintenances(ctx)
	if err != nil {
		return err
	}
	finished := windows[:0:0]
	for _, m := range windows {
		if err := page(index(maintenancePage(m.ID)), func(b base) (content, error) { return s.maintenanceContent(ctx, b, m.ID) }); err != nil {
			return err
		}
		if m.Status == domain.MaintenanceCompleted {
			finished = append(finished, m)
		}
	}
	for _, month := range b.months(incidents, finished) {
		if err := page(index(historyPage(month)), func(b base) (content, error) { return s.historyContent(ctx, b, month) }); err != nil {
			return err
		}
	}
	return nil
}

// staticCopy collects files in an uncompressed zip archive, because the standard
// library can read one of those as an fs.FS.
type staticCopy struct {
	stamps  map[string]store.PageStamp
	changed []store.PageStamp
	buffer  bytes.Buffer
	archive *zip.Writer
}

func newCopy() *staticCopy {
	c := &staticCopy{}
	c.archive = zip.NewWriter(&c.buffer)
	return c
}

func (c *staticCopy) add(name string, file content, b base) error {
	// Try the previous stamp first. If the page still matches, the upload
	// manifest can skip it, even after another replica takes over.
	old, ok := c.stamps[name]
	at := b.now
	if ok {
		at = old.At
	}
	body, err := file.write(&at)
	if err != nil {
		return err
	}
	if name != "index.html" && path.Ext(name) == ".html" && (!ok || hashOf(body) != old.Digest) {
		at = b.now
		if ok {
			body, err = file.write(&at)
			if err != nil {
				return err
			}
		}
		c.changed = append(c.changed, store.PageStamp{Path: name, Digest: hashOf(body), At: at})
	}
	w, err := c.archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: at})
	if err != nil {
		return err
	}
	_, err = w.Write(body)
	return err
}

func (c *staticCopy) open() (fs.FS, error) {
	if err := c.archive.Close(); err != nil {
		return nil, err
	}
	return zip.NewReader(bytes.NewReader(c.buffer.Bytes()), int64(c.buffer.Len()))
}
