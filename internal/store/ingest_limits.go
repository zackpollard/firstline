package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

func (s *Store) SourceCheckCount(ctx context.Context, sourceID string) (int64, error) {
	return one(ctx, s, scanInt64, "SELECT COUNT(*) FROM checks WHERE source_id=?", sourceID)
}

func (s *Store) SetSourceProblem(ctx context.Context, sourceID, problem string) (bool, error) {
	n, err := s.exec(ctx, "UPDATE sources SET last_error=? WHERE id=? AND last_error<>?", problem, sourceID, problem)
	return n == 1, err
}

func (s *Store) SourcesWithStatus(ctx context.Context) ([]domain.Source, error) {
	sources, err := s.Sources(ctx)
	if err != nil {
		return nil, err
	}
	problems, err := all(ctx, s, func(row scanner) (v domain.Source, err error) {
		err = row.Scan(&v.ID, &v.LastError)
		return
	}, "SELECT id,last_error FROM sources WHERE last_error<>''")
	if err != nil {
		return nil, err
	}
	byID := make(map[string]string, len(problems))
	for _, src := range problems {
		byID[src.ID] = src.LastError
	}
	for i := range sources {
		sources[i].LastError = byID[sources[i].ID]
	}
	return sources, nil
}
