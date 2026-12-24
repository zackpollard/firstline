package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

// ReplaceConsoleCheckRules leaves the file-owned prefix in place, even when
// the console sends back a copy of it. The rules get their IDs.
func (s *Store) ReplaceConsoleCheckRules(ctx context.Context, rules []domain.CheckRule) error {
	return s.Tx(ctx, func(ctx context.Context) error {
		if err := s.LockConfigApply(ctx); err != nil {
			return err
		}
		have, err := s.CheckRules(ctx)
		if err != nil {
			return err
		}
		start := 0
		byID := make(map[string]domain.CheckRule, len(have))
		for _, r := range have {
			byID[r.ID] = r
			if r.Managed {
				start = max(start, r.Position+1)
			}
		}
		console, at := make([]domain.CheckRule, 0, len(rules)), make([]int, 0, len(rules))
		for i, r := range rules {
			old := byID[r.ID]
			if old.Managed {
				continue
			}
			at = append(at, i)
			r.ID, r.CreatedAt, r.Managed = old.ID, old.CreatedAt, false
			console = append(console, r)
		}
		if _, err := s.exec(ctx, `DELETE FROM check_rules WHERE NOT managed`); err != nil {
			return err
		}
		err = s.insertCheckRules(ctx, console, start)
		for i, r := range console {
			rules[at[i]].ID = r.ID
		}
		return err
	})
}
