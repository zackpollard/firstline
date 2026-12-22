package store_test

import (
	"strconv"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// Resolving an incident stops an approved command halfway. It doesn't stop a restart.
func TestCorrelationBlockedByToolCalls(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		for _, tool := range []string{"docker_restart", "run_command", "docker_network_connect"} {
			for _, status := range []domain.ToolCallStatus{domain.CallPendingApproval, domain.CallApproved, domain.CallRunning, domain.CallRejected, domain.CallSucceeded, domain.CallFailed} {
				inc := domain.Incident{Status: domain.IncidentMonitoring, Automatic: true, Severity: domain.SeverityMinor}
				must(t, s.CreateIncident(t.Context(), &inc))
				must(t, s.InsertCorrelationCallForTest(t.Context(), inc.ID, tool, status))
				got, err := s.CorrelationBlocked(t.Context(), inc.ID)
				must(t, err)
				underway := domain.IsCommand(tool) && (status == domain.CallApproved || status == domain.CallRunning)
				if got != (status == domain.CallPendingApproval || underway) {
					t.Errorf("%s %s blocked resolution: %v", tool, status, got)
				}
				if got, err := s.CommandUnderway(t.Context(), inc.ID); err != nil || got != underway {
					t.Errorf("%s %s is underway: %v %v", tool, status, got, err)
				}
			}
		}
	})
}

// A webhook may carry more alerts than a statement may have parameters.
func TestLockChecksForHugePayload(t *testing.T) {
	storetest.Each(t, func(t *testing.T, s *store.Store, _ *clock.Fake) {
		src := domain.Source{Kind: "webhook", Name: "Example"}
		must(t, s.CreateSource(t.Context(), &src, "hash"))
		must(t, s.CreateCheck(t.Context(), &domain.Check{SourceID: src.ID, ExternalKey: "7", Name: "web"}))
		keys := make([]string, 70_000)
		for i := range keys {
			keys[i] = strconv.Itoa(i)
		}
		got, err := s.LockChecksByKey(t.Context(), src.ID, keys)
		must(t, err)
		if len(got) != 1 {
			t.Fatal(got)
		}
	})
}
