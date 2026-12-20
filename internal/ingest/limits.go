package ingest

import (
	"context"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
)

const (
	sourceCheckLimit  = 5000
	checkLimitMessage = "This source has reached its limit of 5,000 checks. Alerts for new checks are being dropped. Remove unused checks to make room."
)

// The source lock serializes admission across replicas. Reserve one place per
// new key, even if it changes state several times in the same batch.
func (s *Service) limitChecks(ctx context.Context, src domain.Source, known map[string]domain.Check, signals []domain.Signal) ([]domain.Signal, bool, error) {
	if src.Kind == domain.SourceBuiltin || len(signals) == 0 {
		return signals, false, nil
	}
	var added map[string]bool
	var count int64
	kept := signals[:0]
	for _, sig := range signals {
		key := sig.ExternalKey
		if _, ok := known[key]; ok || added[key] {
			kept = append(kept, sig)
			continue
		}
		if added == nil {
			var err error
			count, err = s.Store.SourceCheckCount(ctx, src.ID)
			if err != nil {
				return nil, false, err
			}
			added = make(map[string]bool)
		}
		if count < sourceCheckLimit {
			added[key] = true
			count++
			kept = append(kept, sig)
		}
	}
	if added == nil {
		return kept, false, nil
	}
	problem := ""
	if len(kept) < len(signals) {
		problem = checkLimitMessage
	}
	droppedAll := len(kept) == 0
	changed, err := s.Store.SetSourceProblem(ctx, src.ID, problem)
	if err != nil || !changed {
		return kept, droppedAll, err
	}
	if problem != "" {
		s.Store.AfterCommit(ctx, func() { s.Log.Warn(problem, "source", src.ID) })
	}
	if src.LastSeenAt != nil { // touch announces the first request
		err = s.Publisher.Publish(ctx, core.EventSettingsChanged, "", src.ID, nil)
	}
	return kept, droppedAll, err
}
