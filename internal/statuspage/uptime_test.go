package statuspage

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

func day(worst domain.ComponentStatus, seconds int64, incidents ...int64) domain.DayUptime {
	d := domain.DayUptime{Worst: worst, HasData: true, IncidentNumber: incidents}
	if worst == domain.StatusOutage {
		d.OutageSeconds = seconds
	}
	if worst == domain.StatusDegraded {
		d.DegradedSecs = seconds
	}
	return d
}

// drawn reads the state of every bar back from its path.
func drawn(t *testing.T, v *uptimeView) map[int]string {
	t.Helper()
	run := regexp.MustCompile(`M(\d+) [\d.]+H(\d+)`)
	out := map[int]string{}
	for _, b := range v.Bars {
		for _, m := range run.FindAllStringSubmatch(b.Path, -1) {
			from, _ := strconv.Atoi(m[1])
			to, _ := strconv.Atoi(m[2])
			for x := from; x < to; x += barUnit {
				if out[x/barUnit] != "" {
					t.Fatalf("bar %d is drawn twice", x/barUnit)
				}
				out[x/barUnit] = b.State
			}
		}
	}
	return out
}

func TestUptimeBars(t *testing.T) {
	half := 99.994
	days := history(90, map[int]domain.DayUptime{
		0: day(domain.StatusOutage, 7800, 4, 5), 1: day(domain.StatusOutage, 20), 10: day(domain.StatusDegraded, 1200), 20: day(domain.StatusMaintenance, 0),
	})
	for i := range 30 {
		days[i].HasData = false
	}
	v := newUptime(domain.Uptime{Percent: &half, Days: days}, map[int64]bool{4: true})

	bars := drawn(t, v)
	if len(bars) != 90 || v.Width != 359 {
		t.Fatalf("%d bars over %d units", len(bars), v.Width)
	}
	for i, want := range map[int]string{0: "none", 29: "none", 30: "operational", 69: "maintenance", 79: "degraded", 87: "operational", 88: "outage", 89: "outage"} {
		if bars[i] != want {
			t.Errorf("bar %d is %s, want %s", i, bars[i], want)
		}
	}
	if v.Caption != "99.99% uptime over 60 days" || v.Days != 60 {
		t.Error(v.Caption, v.Days)
	}
	if want := "The last 90 days: 56 working, 1 maintenance, 1 having problems, 2 unavailable, 30 with no data"; v.Summary != want {
		t.Error(v.Summary)
	}
	if v.BadDays() != 3 || v.Problems[0].Text != "unavailable for 2 hours 10 minutes" || v.Problems[1].Text != "unavailable for less than a minute" || v.Problems[2].Text != "having problems for 20 minutes" {
		t.Errorf("%+v", v.Problems)
	}
	if links := v.Problems[0].Incidents; len(links) != 1 || links[0].Number != 4 {
		t.Errorf("want only the public incident, got %v", links)
	}
	if v.Problems[0].Date != "20 December" {
		t.Error(v.Problems[0].Date)
	}
}

func TestLongHistorySharesBars(t *testing.T) {
	full := 100.0
	days := history(365, map[int]domain.DayUptime{0: day(domain.StatusDegraded, 60), 7: day(domain.StatusOutage, 60), 8: day(domain.StatusDegraded, 60)})
	v := newUptime(domain.Uptime{Percent: &full, Days: days}, nil)
	bars := drawn(t, v)
	if len(bars) != 73 || bars[72] != "degraded" || bars[71] != "outage" || bars[70] != "operational" {
		t.Fatalf("%d bars ending %s %s %s", len(bars), bars[70], bars[71], bars[72])
	}
	if !strings.Contains(v.Summary, "The last 365 days, 5 days to a bar") {
		t.Error(v.Summary)
	}
	labels := ""
	for _, b := range v.Bars {
		labels += b.Label + "\n"
	}
	if !strings.Contains(labels, "11 December to 15 December: unavailable") {
		t.Error(labels)
	}
}

func TestNoHistoryYet(t *testing.T) {
	days := history(7, nil)
	for i := range days {
		days[i].HasData = false
	}
	today := history(90, map[int]domain.DayUptime{0: day(domain.StatusOutage, 60)})
	for i := range 89 {
		today[i].HasData = false
	}
	if v := newUptime(domain.Uptime{Percent: new(33.17), Days: today}, nil); v.Caption != "History starts today" || v.Percent != nil {
		t.Errorf("a few minutes of data gave %q", v.Caption)
	}
	if v := newUptime(domain.Uptime{Days: days}, nil); v.Caption != "No history yet" || v.BadDays() != 0 {
		t.Fatalf("%+v", v)
	}
}

func TestManyBadDaysAreCut(t *testing.T) {
	bad, zero := map[int]domain.DayUptime{}, 0.0
	for i := range 90 {
		bad[i] = day(domain.StatusOutage, 86400)
	}
	v := newUptime(domain.Uptime{Percent: &zero, Days: history(90, bad)}, nil)
	if len(v.Problems) != mostProblems || v.BadDays() != 90 || v.Caption != "0% uptime over 90 days" {
		t.Fatalf("%d listed, %d in all, %s", len(v.Problems), v.BadDays(), v.Caption)
	}
}

func TestUptimeSettings(t *testing.T) {
	each(t, func(f *fixture) {
		f.component("Photos", true, domain.StatusOperational)
		if body := f.page("/"); !strings.Contains(body, `class="bars"`) || !strings.Contains(body, "Each bar is a day") {
			f.t.Error("no bars")
		}
		f.settings.StatusPage.HistoryDays = 365
		if body := f.page("/"); !strings.Contains(body, "Each bar is 5 days") {
			f.t.Error("doesn't say what a bar is")
		}
		f.settings.StatusPage.ShowUptime = false
		if body := f.page("/"); strings.Contains(body, "Each bar") || strings.Contains(body, "uptime") {
			f.t.Error("uptime is shown although it's switched off")
		}
	})
}

func TestPercentNeverRoundsUp(t *testing.T) {
	for v, want := range map[float64]string{100: "100%", 99.9999: "99.99%", 99.99: "99.99%", 99.5: "99.5%", 99: "99%", 0: "0%", 90: "90%"} {
		if got := percent(v); got != want {
			t.Errorf("%v: %s, want %s", v, got, want)
		}
	}
}

func TestLasting(t *testing.T) {
	for d, want := range map[time.Duration]string{
		20 * time.Second: "less than a minute", time.Minute: "1 minute", 59 * time.Minute: "59 minutes", time.Hour: "1 hour",
		61 * time.Minute: "1 hour 1 minute", 3 * time.Hour: "3 hours", 47*time.Hour + 30*time.Minute: "47 hours 30 minutes", 49 * time.Hour: "2 days",
	} {
		if got := lasting(d); got != want {
			t.Errorf("%v: %s, want %s", d, got, want)
		}
	}
}
