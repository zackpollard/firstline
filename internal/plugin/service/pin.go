package service

import (
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
)

// Pinned reports whether an installed plugin is this very file, with nothing changed about it.
func (s *Service) Pinned(p domain.Plugin, raw []byte) bool {
	return p.Enabled && p.SHA256 == file.Digest(raw) && s.open(p).problem != tampered
}

// Pin puts a file in the hands of the config files. Whoever wrote its digest there agreed to it.
// Copies that are here stay as they are, and nothing is added.
func (s *Service) Pin(ctx context.Context, raw []byte, f *file.File, origin string) error {
	p, err := s.Store.Plugin(ctx, f.ID)
	action := "update"
	if errors.Is(err, domain.ErrNotFound) {
		p, action, err = domain.Plugin{ID: f.ID}, "install", nil
	}
	if err != nil {
		return err
	}
	_, old, _ := s.check(p.ID, p.File, p.GrantEnc)
	g := grant{SHA256: file.Digest(raw), Lines: content.Lines(f), By: domain.System, At: s.Clock.Now(), Values: old.Values, Secrets: old.Secrets}
	p.Version, p.SHA256, p.File, p.Origin = f.Version, g.SHA256, string(raw), domain.Visible(origin)
	p.BeforeFile, p.BeforeGrantEnc, p.Enabled, p.Managed = "", "", true, true
	if p.GrantEnc, err = s.Box.SealJSON(sealContext(p.ID), g); err != nil {
		return err
	}
	if err := s.Store.PutPlugin(ctx, &p); err != nil {
		return err
	}
	return s.Store.AppendAudit(ctx, domain.System, "plugin."+action, "plugin", p.ID, p.ID, map[string]any{"version": p.Version, "sha256": p.SHA256})
}
