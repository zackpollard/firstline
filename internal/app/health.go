package app

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/version"
)

// A loop that keeps failing, or hasn't finished for this long, is unhealthy.
const loopStale = 3 * time.Minute

// watch reports for the watchdog. Any replica can answer: another replica leading is
// healthy too, judged by its lease; loop details are known only to the leader.
func (a *App) watch(r *http.Request) (api.WatchReport, error) {
	report := api.WatchReport{Version: version.Version, Loops: a.health.Snapshot(), Paging: "ok", Monitors: "ok"}
	holder, err := a.store.LeaseHolder(r.Context(), "leader")
	if err != nil {
		return report, err
	}
	report.Leader.Held = holder != ""
	if since := a.leadingSince.Load(); holder == a.replica && since != nil {
		report.Leader.HeldForSeconds = int64(a.clock.Now().Sub(*since).Seconds())
	} else {
		report.Loops = nil
	}
	failing, err := a.paging.Failing(r.Context())
	if err != nil {
		return report, err
	}
	if failing {
		report.Paging = "failing"
	}
	now := a.clock.Now()
	late, err := a.store.ProbesLate(r.Context(), now)
	if err != nil {
		return report, err
	}
	if late {
		report.Monitors = "late"
	}
	report.OK = report.Leader.Held && !failing && !late
	for _, s := range report.Loops {
		if idle := now.Sub(s.LastOK); s.Failures > 0 && idle > loopStale || idle > 2*loopStale {
			report.OK = false
		}
	}
	return report, nil
}

// monitorsStopped is how long the monitors may stand still before a restart is worth it. A server
// that's still catching up after a long outage would otherwise be restarted again and again.
const monitorsStopped = 10 * time.Minute

// alive is false when the monitors have stopped on the leader. One that fails, or that's behind
// but gets somewhere, is left to the watchdog, because a restart doesn't help it.
func (a *App) alive(ctx context.Context) bool {
	since, before := a.leadingSince.Load(), a.clock.Now().Add(-monitorsStopped)
	if since == nil || since.After(before) {
		return true
	}
	if a.health.Snapshot()["monitors"].LastEnd.Before(before) {
		return false
	}
	// Kubernetes waits a second for the answer, and a slow database isn't a reason to restart.
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	stopped, err := a.store.ProbesStopped(ctx, before)
	return err != nil || !stopped
}

func (a *App) metrics(w http.ResponseWriter, r *http.Request) {
	counts, err := a.store.Counts(r.Context())
	if err != nil {
		a.log.Error("couldn't count for metrics", "error", err)
		http.Error(w, "couldn't read the database", http.StatusInternalServerError)
		return
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# HELP firstline_info Build information.\n# TYPE firstline_info gauge\nfirstline_info{version=%q} 1\n", version.Version)
	leading := 0
	if a.elector.Leading() {
		leading = 1
	}
	fmt.Fprintf(&b, "# HELP firstline_leader Whether this replica leads.\n# TYPE firstline_leader gauge\nfirstline_leader %d\n", leading)
	family(&b, "firstline_open_incidents", "Open incidents by severity.", "severity", counts.OpenIncidents)
	family(&b, "firstline_components", "Components by status.", "status", counts.Components)
	family(&b, "firstline_checks", "Checks by state.", "state", counts.Checks)
	family(&b, "firstline_responder_runs", "Live responder runs by status.", "status", counts.Runs)
	family(&b, "firstline_pages", "Unfinished pages by status.", "status", counts.Pages)
	fmt.Fprintf(&b, "# HELP firstline_pending_approvals Actions waiting for a person.\n# TYPE firstline_pending_approvals gauge\nfirstline_pending_approvals %d\n", counts.Approvals)
	failures := map[string]int64{}
	for name, s := range a.health.Snapshot() {
		failures[name] = int64(s.Failures)
	}
	family(&b, "firstline_loop_failures", "Failures in a row of each background loop on this replica.", "loop", failures)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(b.String()))
}

func family[K ~string](b *strings.Builder, name, help, label string, values map[K]int64) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s gauge\n", name, help, name)
	keys := make([]K, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "%s{%s=%q} %d\n", name, label, string(k), values[k])
	}
}

// housekeeping removes what's no longer needed, once an hour.
type housekeeping struct {
	store    *store.Store
	auth     *auth.Service
	settings core.SettingsReader
	clock    clock.Clock
}

const (
	eventsKept = 7 * 24 * time.Hour
	// Uptime goes back a year, worked out from the monitors' own alerts.
	monitorDays = 366
	uptimeDays  = 400
)

func (*housekeeping) Name() string    { return "housekeeping" }
func (*housekeeping) Wakes() []string { return nil }

func (h *housekeeping) Tick(ctx context.Context) (time.Time, error) {
	now := h.clock.Now()
	settings, err := h.settings.Settings(ctx)
	if err != nil {
		return time.Time{}, err
	}
	day := 24 * time.Hour
	for _, prune := range []func() (int64, error){
		func() (int64, error) { return h.store.PruneEvents(ctx, now.Add(-eventsKept)) },
		func() (int64, error) {
			kept := int(settings.Retention.AlertDays)
			return h.store.PruneAlerts(ctx, now.AddDate(0, 0, -kept), now.AddDate(0, 0, -max(kept, uptimeDays)))
		},
		func() (int64, error) { return h.store.PruneMonitorHours(ctx, now.AddDate(0, 0, -monitorDays)) },
		func() (int64, error) {
			return h.store.ClearToolOutput(ctx, now.Add(-time.Duration(settings.Retention.OutputDays)*day))
		},
		func() (int64, error) { return h.store.PruneRunnerCalls(ctx, now.Add(-day)) },
		func() (int64, error) { return h.store.PruneReplicas(ctx, now.Add(-day)) },
		func() (int64, error) { return h.store.PruneChat(ctx, now) },
		func() (int64, error) { return h.store.PrunePairings(ctx, now) },
	} {
		if _, err := prune(); err != nil {
			return time.Time{}, err
		}
	}
	return now.Add(time.Hour), h.auth.Prune(ctx)
}
