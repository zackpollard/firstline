package store_test

import (
	"strconv"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestCorrelationBlockedByPendingApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		for _, status := range []domain.ToolCallStatus{domain.CallPendingApproval, domain.CallApproved, domain.CallRunning, domain.CallRejected} {
			inc := domain.Incident{Status: domain.IncidentMonitoring, Automatic: true, Severity: domain.SeverityMinor}
			must(t, s.CreateIncident(t.Context(), &inc))
			must(t, s.InsertCorrelationCallForTest(t.Context(), inc.ID, status))
			got, err := s.CorrelationBlocked(t.Context(), inc.ID)
			must(t, err)
			if got != (status == domain.CallPendingApproval) {
				t.Errorf("%s blocked resolution: %v", status, got)
			}
		}
	})
}

// A webhook may carry more alerts than a statement may have parameters.
func TestLockSourceChecksForHugePayload(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		src := domain.Source{Kind: domain.SourceWebhook, Name: "Example"}
		must(t, s.CreateSource(t.Context(), &src, "hash"))
		must(t, s.CreateCheck(t.Context(), &domain.Check{SourceID: src.ID, ExternalKey: "7", Name: "web"}))
		keys := make([]string, 70_000)
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
		got, err := s.LockSourceChecks(t.Context(), src.ID, keys...)
		must(t, err)
		if len(got) != 1 {
			t.Fatal(got)
		}
	})
}
