package store

import (
	"context"
	"slices"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/redact"
)

const runbookCols = `id, slug, title, body, components, checks, draft, managed, created_at, updated_at`

var runbookSelect = `SELECT ` + runbookCols + fromPlugin("runbook", "runbooks") + ` FROM runbooks`

func scanRunbook(r scanner) (v domain.Runbook, err error) {
	err = r.Scan(&v.ID, &v.Slug, &v.Title, &v.Body, jsonCol{&v.Components}, jsonCol{&v.Checks}, &v.Draft, &v.Managed, timeCol{&v.CreatedAt}, timeCol{&v.UpdatedAt}, &v.Plugin, &v.Paused)
	return v, err
}

func (s *Store) Runbooks(ctx context.Context) ([]domain.Runbook, error) {
	return all(ctx, s, scanRunbook, runbookSelect+` ORDER BY title, id`)
}

func (s *Store) Runbook(ctx context.Context, runbookID string) (domain.Runbook, error) {
	return one(ctx, s, scanRunbook, runbookSelect+` WHERE id = ?`, runbookID)
}

func (s *Store) RunbookBySlug(ctx context.Context, slug string) (domain.Runbook, error) {
	return one(ctx, s, scanRunbook, runbookSelect+` WHERE slug = ?`, slug)
}

// RunbooksFor returns runbooks that name one of the component slugs, or whose
// check globs match one of the check names. Drafts, and those of a plugin that's switched off,
// aren't for the responder.
func (s *Store) RunbooksFor(ctx context.Context, componentSlugs, checkNames []string) ([]domain.Runbook, error) {
	list, err := s.Runbooks(ctx)
	if err != nil {
		return nil, err
	}
	out := []domain.Runbook{}
	for _, r := range list {
		byComponent := slices.ContainsFunc(r.Components, func(slug string) bool { return slices.Contains(componentSlugs, slug) })
		byCheck := slices.ContainsFunc(r.Checks, func(glob string) bool {
			return slices.ContainsFunc(checkNames, func(name string) bool {
				return domain.Glob(glob, name)
			})
		})
		if r.Counts() && (byComponent || byCheck) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *Store) PutRunbook(ctx context.Context, v *domain.Runbook) error {
	now := s.clock.Now()
	if v.ID == "" {
		v.ID, v.CreatedAt = id.New("rbk"), now
	}
	v.UpdatedAt = now
	_, err := s.exec(ctx, `INSERT INTO runbooks (`+runbookCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET slug = excluded.slug, title = excluded.title, body = excluded.body, components = excluded.components,
			checks = excluded.checks, draft = excluded.draft, managed = excluded.managed, updated_at = excluded.updated_at`,
		v.ID, v.Slug, v.Title, v.Body, asJSON(v.Components), asJSON(v.Checks), v.Draft, v.Managed, ms(v.CreatedAt), ms(v.UpdatedAt))
	return err
}

func (s *Store) DeleteRunbook(ctx context.Context, runbookID string) error {
	return s.execOne(ctx, `DELETE FROM runbooks WHERE id = ?`, runbookID)
}

// Changes returns what changed between two times, newest first.
func (s *Store) Changes(ctx context.Context, from, to time.Time, limit int) ([]domain.Change, error) {
	return all(ctx, s, func(r scanner) (v domain.Change, err error) {
		err = r.Scan(&v.ID, &v.Kind, &v.Title, &v.Body, &v.URL, jsonCol{&v.Components}, &v.Author, timeCol{&v.OccurredAt}, timeCol{&v.CreatedAt})
		return v, err
	}, `SELECT id, kind, title, body, url, components, author, occurred_at, created_at FROM changes WHERE occurred_at >= ? AND occurred_at < ? ORDER BY occurred_at DESC, id DESC LIMIT ?`, ms(from), ms(to), limit)
}

func (s *Store) InsertChange(ctx context.Context, v *domain.Change) error {
	v.Title, v.Body = redact.StoredText(v.Title), redact.StoredText(v.Body)
	v.URL, v.Author = redact.StoredText(v.URL), redact.StoredText(v.Author)
	v.ID, v.CreatedAt = id.New("chg"), s.clock.Now()
	if v.OccurredAt.IsZero() {
		v.OccurredAt = v.CreatedAt
	}
	_, err := s.exec(ctx, `INSERT INTO changes (id, kind, title, body, url, components, author, occurred_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		v.ID, v.Kind, v.Title, v.Body, v.URL, asJSON(v.Components), v.Author, ms(v.OccurredAt), ms(v.CreatedAt))
	return err
}
