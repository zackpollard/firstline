package statuspage

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

var componentWords = map[domain.ComponentStatus]string{
	domain.StatusOperational: "Working",
	domain.StatusDegraded:    "Having problems",
	domain.StatusOutage:      "Unavailable",
	domain.StatusMaintenance: "Maintenance",
}

var incidentWords = map[domain.IncidentStatus]string{
	domain.IncidentInvestigating: "Investigating",
	domain.IncidentIdentified:    "Identified",
	domain.IncidentMonitoring:    "Monitoring",
	domain.IncidentResolved:      "Resolved",
}

var maintenanceWords = map[domain.MaintenanceStatus]string{
	domain.MaintenanceScheduled: "Planned",
	domain.MaintenanceActive:    "In progress",
	domain.MaintenanceCompleted: "Finished",
	domain.MaintenanceCancelled: "Cancelled",
}

// moment writes a time in the page's time zone. The year is left out when it's this one.
func (b base) moment(t time.Time) moment {
	local := t.In(b.zone)
	layout := "2 Jan, 15:04"
	if local.Year() != b.now.In(b.zone).Year() {
		layout = "2 Jan 2006, 15:04"
	}
	return moment{ISO: t.UTC().Format(time.RFC3339), Text: local.Format(layout) + " " + zoneName(local)}
}

func (b base) momentPtr(t *time.Time) *moment {
	if t == nil {
		return nil
	}
	m := b.moment(*t)
	return &m
}

// window writes a stretch of time, naming the day twice only when it spans two.
func (b base) window(from, to time.Time) string {
	from, to = from.In(b.zone), to.In(b.zone)
	full := "Monday 2 January, 15:04"
	if from.Year() != b.now.In(b.zone).Year() {
		full = "Monday 2 January 2006, 15:04"
	}
	end := full
	if from.Format(time.DateOnly) == to.Format(time.DateOnly) {
		end = "15:04"
	}
	start := from.Format(full)
	if zoneName(from) != zoneName(to) {
		start += " " + zoneName(from) // the clocks change in between
	}
	return start + " to " + to.Format(end) + " " + zoneName(to)
}

// zoneName is a zone's abbreviation, or its offset where it has none.
func zoneName(t time.Time) string {
	name := t.Format("MST")
	if strings.HasPrefix(name, "+") || strings.HasPrefix(name, "-") {
		return "UTC" + name
	}
	return name
}

// lasting writes a duration the way people say it.
func lasting(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	hours := minutes / 60
	switch {
	case minutes < 1:
		return "less than a minute"
	case hours < 1:
		return count(minutes, "minute")
	case hours >= 48:
		return count(hours/24, "day")
	case minutes%60 == 0:
		return count(hours, "hour")
	default:
		return count(hours, "hour") + " " + count(minutes%60, "minute")
	}
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// percent never rounds up, so 100% means 100%.
func percent(v float64) string {
	// The small nudge keeps 99.99 from becoming 99.98 in binary.
	floored := math.Floor(v*100+1e-6) / 100
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", floored), "0"), ".") + "%"
}
