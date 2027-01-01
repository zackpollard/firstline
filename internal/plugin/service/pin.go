package service

import (
	"cmp"
	"context"
	"errors"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/plugin/content"
	"github.com/zackpollard/firstline/internal/plugin/file"
	"github.com/zackpollard/firstline/internal/plugin/run"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// Pinned reports whether an installed plugin is this very file, with nothing changed about it.
func (s *Service) Pinned(p domain.Plugin, raw []byte) bool {
	return p.Enabled && p.SHA256 == file.Digest(raw) && s.open(p).problem != tampered
}

// Pin puts a file in the hands of the config files. Whoever wrote its digest there agreed to it.
// Copies that are here stay as they are, and nothing is added.
func (s *Service) Pin(ctx context.Context, raw []byte, f *file.File, origin string) error {
	p, err := s.Store.Plugin(ctx, f.ID)
	action, old, before := "update", grant{}, (*opened)(nil)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		p, action = domain.Plugin{ID: f.ID}, "install"
	case err != nil:
		return err
	default:
		o := s.open(p)
		old, before = o.grant, &o
	}
	g := s.grantFor(f, file.Digest(raw), content.Lines(f), domain.System)
	if g.Lineage, err = s.lineage(ctx, f, g.SHA256, before); err != nil {
		return err
	}
	g.Lineage = cmp.Or(g.Lineage, id.New("lin"))
	g.Origin, g.Values, g.Secrets = domain.Visible(origin), old.Values, old.Secrets
	p.Version, p.SHA256, p.File, p.Origin = f.Version, g.SHA256, string(raw), g.Origin
	p.BeforeFile, p.BeforeGrantEnc, p.Enabled, p.Managed = "", "", true, true
	if p.GrantEnc, err = s.Box.SealJSON(sealContext(p.ID), g); err != nil {
		return err
	}
	if err := s.Store.PutPlugin(ctx, &p); err != nil {
		return err
	}
	return s.Store.AppendAudit(ctx, domain.System, "plugin."+action, "plugin", p.ID, p.ID, map[string]any{"version": p.Version, "sha256": p.SHA256})
}

// Pinnable says why a file that config files name can't be installed. A computer that can't lock a plugin's process
// can't tell. It's taken there all the same, because its code doesn't run until an admin has allowed that.
func (s *Service) Pinnable(ctx context.Context, f *file.File) error {
	if err := s.fits(ctx, f); err != nil && !errors.Is(err, run.ErrUnlocked) {
		return err
	}
	return nil
}

// Stores are the secret stores of a file that's installed or about to be. It's for saving their settings, so nothing
// can be asked of them.
func (s *Service) Stores(ctx context.Context, f *file.File) ([]secretstores.Definition, error) {
	p, err := s.Store.Plugin(ctx, f.ID)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return nil, err
	}
	return stores(f, s.open(p).grant.Lineage), nil
}

// Suits says which store that somebody set up couldn't go on with a file that's installed now.
func (s *Service) Suits(ctx context.Context, f *file.File) error {
	have, err := s.installed(ctx)
	if err != nil {
		return err
	}
	p, err := s.Store.Plugin(ctx, f.ID)
	if err != nil {
		return err
	}
	return s.suits(have, f, s.open(p).grant.Lineage)
}
