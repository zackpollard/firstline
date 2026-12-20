package statuspage

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"github.com/zackpollard/firstline/internal/domain"
)

// Render writes the whole public site as static files, with links that work from any
// static host. Every page says when it was made.
func (s *Service) Render(ctx context.Context) (fs.FS, error) {
	b, err := s.base(ctx)
	if err != nil {
		return nil, err
	}
	b.site = b.site.forCopy(s.BaseURL)
	// There's nothing behind a static copy to take a subscription.
	b.site.CanSubscribe = false

	files := newCopy()
	page := func(name string, build func(b base) (content, error)) error {
		b := b
		b.location = copyAt(name)
		c, err := build(b)
		if errors.Is(err, domain.ErrNotFound) {
			return nil // made internal while this ran
		}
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
			return s.notFound(b), nil
		}),
		page(styleName, func(b base) (content, error) { return styleContent(b.settings.AccentColor), nil }),
	)
	if err != nil {
		return nil, err
	}
	for name, c := range plainAssets {
		if err := page(name, func(base) (content, error) { return c, nil }); err != nil {
			return nil, err
		}
	}

	incidents, err := s.Store.PublicIncidentIndex(ctx)
	if err != nil {
		return nil, err
	}
	for _, ref := range incidents {
		if err := page(index(incidentPage(ref.Number)), func(b base) (content, error) { return s.incidentContent(ctx, b, ref.Number) }); err != nil {
			return nil, err
		}
	}
	windows, err := s.Store.PublicMaintenances(ctx)
	if err != nil {
		return nil, err
	}
	finished := windows[:0:0]
	for _, m := range windows {
		if err := page(index(maintenancePage(m.ID)), func(b base) (content, error) { return s.maintenanceContent(ctx, b, m.ID) }); err != nil {
			return nil, err
		}
		if m.Status == domain.MaintenanceCompleted {
			finished = append(finished, m)
		}
	}
	for _, month := range b.months(incidents, finished) {
		if err := page(index(historyPage(month)), func(b base) (content, error) { return s.historyContent(ctx, b, month) }); err != nil {
			return nil, err
		}
	}
	return files.open()
}

// staticCopy collects files in an uncompressed zip archive, because the standard
// library can read one of those as an fs.FS.
type staticCopy struct {
	buffer  bytes.Buffer
	archive *zip.Writer
}

func newCopy() *staticCopy {
	c := &staticCopy{}
	c.archive = zip.NewWriter(&c.buffer)
	return c
}

func (c *staticCopy) add(name string, file content, b base) error {
	body, err := file.write(&b.now)
	if err != nil {
		return err
	}
	w, err := c.archive.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Modified: b.now})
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
