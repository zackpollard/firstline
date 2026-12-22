package domain

import (
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func moment(t *testing.T, text string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// The answers are those of cronsim, the library behind Healthchecks, except where it says so.
func TestScheduleNext(t *testing.T) {
	const london = "Europe/London"
	for _, tc := range []struct{ schedule, zone, after, want string }{
		{"0 3 * * *", "", "2027-01-01T03:00:00Z", "2027-01-02T03:00:00Z"},
		{"0 3 * * *", "", "2027-01-01T02:59:59Z", "2027-01-01T03:00:00Z"},
		{"0 3 * * *", "Asia/Kolkata", "2027-01-01T00:00:00Z", "2027-01-01T21:30:00Z"},
		{"*/7 * * * *", london, "2027-01-01T00:50:00Z", "2027-01-01T00:56:00Z"},
		{"*/7 * * * *", london, "2027-01-01T00:56:00Z", "2027-01-01T01:00:00Z"}, // not 01:03
		{"5/20 * * * *", "", "2027-01-01T00:06:00Z", "2027-01-01T00:25:00Z"},
		{"0,30 8-17/4 * * mon-fri", "", "2027-01-01T16:30:00Z", "2027-01-04T08:00:00Z"},
		{"0 9 * JAN,jul Sun", "", "2027-01-31T09:00:00Z", "2027-07-04T09:00:00Z"},
		{"0 9 * * 7", "", "2027-01-01T00:00:00Z", "2027-01-03T09:00:00Z"},
		{"0 9 * * 5-7", "", "2027-01-02T09:00:00Z", "2027-01-03T09:00:00Z"},
		{"@daily", "", "2027-01-01T00:00:00Z", "2027-01-02T00:00:00Z"},
		{"@hourly", "", "2027-01-01T00:00:00Z", "2027-01-01T01:00:00Z"},
		{"@weekly", "", "2027-01-01T00:00:00Z", "2027-01-03T00:00:00Z"},
		{"@monthly", "", "2027-01-01T00:00:00Z", "2027-02-01T00:00:00Z"},
		{"@yearly", "", "2027-01-01T00:00:00Z", "2028-01-01T00:00:00Z"},
		// Days that not every month or year has.
		{"0 0 31 * *", london, "2027-01-31T01:00:00Z", "2027-03-30T23:00:00Z"},
		{"0 0 29 2 *", london, "2027-01-01T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"0 0 29 2 *", london, "2096-03-01T00:00:00Z", "2104-02-29T00:00:00Z"},
		// Both days matter only when one of them starts with a star.
		{"0 0 13 * 5", "", "2027-01-01T01:00:00Z", "2027-01-08T00:00:00Z"},
		{"0 0 13 * 5", "", "2027-01-08T00:00:00Z", "2027-01-13T00:00:00Z"},
		{"0 0 */2 * 1", "", "2027-01-01T01:00:00Z", "2027-01-11T00:00:00Z"},
		// 01:30 doesn't exist when the clocks go forward, so it runs at the change.
		{"30 1 * * *", london, "2027-03-27T01:40:00Z", "2027-03-28T01:00:00Z"},
		{"30 1 * * *", london, "2027-03-28T01:00:00Z", "2027-03-29T00:30:00Z"},
		{"0 3 * * *", london, "2027-03-27T03:20:00Z", "2027-03-28T02:00:00Z"},
		{"*/30 * * * *", london, "2027-03-28T00:31:00Z", "2027-03-28T01:00:00Z"},
		{"*/15 1 * * *", london, "2027-03-27T01:50:00Z", "2027-03-29T00:00:00Z"},
		{"0 2 * * *", "Australia/Lord_Howe", "2027-10-02T00:00:00Z", "2027-10-02T15:30:00Z"},
		{"30 0 * * *", "America/Santiago", "2027-09-04T12:00:00Z", "2027-09-05T04:00:00Z"},
		// It comes twice when they go back. A time of day counts the first, the rest both.
		{"30 1 * * *", london, "2027-10-30T00:40:00Z", "2027-10-31T00:30:00Z"},
		{"30 1 * * *", london, "2027-10-31T00:30:00Z", "2027-11-01T01:30:00Z"},
		{"30 1 * * *", london, "2027-10-31T01:10:00Z", "2027-11-01T01:30:00Z"}, // cronsim answers with the past
		{"*/30 * * * *", london, "2027-10-31T00:31:00Z", "2027-10-31T01:00:00Z"},
		{"0 * * * *", london, "2027-10-31T00:01:00Z", "2027-10-31T01:00:00Z"},
		{"*/30 13 * * *", "Australia/Lord_Howe", "2027-04-03T12:00:00Z", "2027-04-04T02:30:00Z"}, // cronsim skips 13:00 that day
	} {
		s, err := ParseSchedule(tc.schedule)
		if err != nil {
			t.Error(tc.schedule, err)
			continue
		}
		zone, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Next(moment(t, tc.after).In(zone)); !got.Equal(moment(t, tc.want)) {
			t.Errorf("%s in %s after %s: got %s, want %s", tc.schedule, zone, tc.after, got.UTC().Format(time.RFC3339), tc.want)
		}
	}
}

func TestScheduleNames(t *testing.T) {
	for i, name := range strings.Fields("jan feb mar apr may jun jul aug sep oct nov dec") {
		if s, err := ParseSchedule("0 0 1 " + name + " *"); err != nil || s.months != 1<<(i+1) {
			t.Error(name, s.months, err)
		}
	}
	for i, name := range strings.Fields("sun mon tue wed thu fri sat") {
		if s, err := ParseSchedule("0 0 * * " + name); err != nil || s.weekdays != 1<<i {
			t.Error(name, s.weekdays, err)
		}
	}
}

func TestScheduleRefusals(t *testing.T) {
	for text, want := range map[string]string{
		"":                  "five parts",
		"0 3 * *":           "has 4",
		"0 0 3 * * *":       "has 6",
		"@reboot":           "doesn't know @reboot",
		"60 * * * *":        `minute "60"`,
		"* 24 * * *":        `hour "24"`,
		"* * 0 * *":         `day of the month "0"`,
		"* * * 13 *":        `month "13"`,
		"* * * * 8":         `day of the week "8"`,
		"* * * * someday":   "day of the week",
		"-5 * * * *":        "minute",
		"+5 * * * *":        "minute",
		"1,,2 * * * *":      "minute",
		"30-10 * * * *":     "ends before it starts",
		"*/0 * * * *":       "step",
		"*/x * * * *":       "step",
		"0 0 L * *":         "uses L",
		"0 0 15W * *":       "uses L",
		"0 0 * * 5#2":       "uses L",
		"0 0 ? * *":         "uses L",
		"0 0 31 2 *":        "never comes round",
		"0 0 31 4,6,9,11 *": "never comes round",
	} {
		if _, err := ParseSchedule(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", text, err, want)
		}
	}
}

// The table in the design.
func TestHeartbeatDeadlines(t *testing.T) {
	for _, tc := range []struct{ schedule, last, want string }{
		{"30 1 * * *", "2027-03-27T01:40:00Z", "2027-03-28T02:10:00+01:00"},
		{"30 1 * * *", "2027-10-30T01:40:00+01:00", "2027-10-31T01:40:00+01:00"},
		{"30 1 * * *", "2027-10-31T01:10:00Z", "2027-11-01T01:40:00Z"},
		{"*/30 * * * *", "2027-10-31T01:31:00+01:00", "2027-10-31T01:10:00Z"},
		{"*/15 1 * * *", "2027-03-27T01:50:00Z", "2027-03-29T01:10:00+01:00"},
		{"0 3 * * *", "2027-03-27T03:20:00Z", "2027-03-28T03:10:00+01:00"},
		{"0 3 * * *", "2027-06-01T02:59:59+01:00", "2027-06-02T03:10:00+01:00"},
		{"0 0 31 * *", "2027-01-31T01:00:00Z", "2027-03-31T00:10:00+01:00"},
		{"0 0 29 2 *", "2027-01-01T00:00:00Z", "2028-02-29T00:10:00Z"},
	} {
		m := Monitor{Config: MonitorConfig{Schedule: tc.schedule, Timezone: "Europe/London", HeartbeatGrace: 600}}
		if got := m.DueAfter(moment(t, tc.last)); !got.Equal(moment(t, tc.want)) {
			t.Errorf("%s after %s: got %s, want %s", tc.schedule, tc.last, got.In(m.Zone()), tc.want)
		}
	}
	every := Monitor{IntervalSeconds: 60, Config: MonitorConfig{HeartbeatGrace: 15}}
	now := moment(t, "2027-01-01T00:00:00Z")
	if got := every.DueAfter(now); !got.Equal(now.Add(75 * time.Second)) {
		t.Error(got)
	}
	if got := every.DueAfterMiss(now); !got.Equal(now.Add(time.Minute)) {
		t.Error(got)
	}
	// Every hour with three hours of grace: the run of 01:00 is missed at 04:00, that of 02:00 at 05:00.
	hourly := Monitor{Config: MonitorConfig{Schedule: "0 * * * *", HeartbeatGrace: 3 * 3600}}
	if got := hourly.DueAfterMiss(now.Add(4 * time.Hour)); !got.Equal(now.Add(5 * time.Hour)) {
		t.Error(got)
	}
}

func TestDeadlineAfterAnEdit(t *testing.T) {
	last, noon := moment(t, "2027-01-01T03:05:00Z"), moment(t, "2027-01-02T12:00:00Z")
	at := func(schedule string) Monitor {
		return Monitor{Enabled: true, Config: MonitorConfig{Schedule: schedule, HeartbeatGrace: 3600}}
	}
	old := at("0 3 * * *")
	old.LastRunAt, old.NextRunAt = &last, moment(t, "2027-01-03T04:00:00Z")
	// It ran yesterday at 03:00 and today's is about to be reported missed. No edit hides that.
	late := old
	late.NextRunAt = noon.Add(-time.Minute)
	off := old
	off.Enabled = false
	for _, tc := range []struct {
		name string
		old  Monitor
		to   string
		want string
	}{
		{"moved to a time that has passed", old, "0 10 * * *", "2027-01-03T11:00:00Z"},
		{"moved to a time that's still to come", old, "0 3 5 * *", "2027-01-05T04:00:00Z"},
		{"already late", late, "0 10 * * *", "2027-01-01T11:00:00Z"},
		{"switched back on", off, "0 3 * * *", "2027-01-03T04:00:00Z"},
	} {
		if got := at(tc.to).DueAfterEdit(tc.old, noon); !got.Equal(moment(t, tc.want)) {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}

	// At 03:40 it's waiting for the run of 03:00. A change that leaves its times alone can't skip that.
	now := moment(t, "2027-01-02T03:40:00Z")
	old.NextRunAt = moment(t, "2027-01-02T04:00:00Z")
	for grace, want := range map[int64]string{1800: "2027-01-02T04:00:00Z", 3000: "2027-01-02T03:50:00Z", 3600: "2027-01-02T04:00:00Z", 7200: "2027-01-02T05:00:00Z"} {
		m := at("0 3 * * *")
		m.Config.HeartbeatGrace = grace
		if got := m.DueAfterEdit(old, now); !got.Equal(moment(t, want)) {
			t.Errorf("with %d seconds of grace: got %s, want %s", grace, got, want)
		}
	}
	// The same when the deadline had been put off, so that the last report is long ago.
	longAgo := moment(t, "2026-12-30T03:05:00Z")
	old.LastRunAt = &longAgo
	if got := at("0 3 * * *").DueAfterEdit(old, now); !got.Equal(old.NextRunAt) {
		t.Error("an edit after a cut moves the deadline to", got)
	}
	every := Monitor{Enabled: true, IntervalSeconds: 3600, Config: MonitorConfig{HeartbeatGrace: 3600}}
	every.LastRunAt, every.NextRunAt = new(now.Add(-90*time.Minute)), now.Add(30*time.Minute)
	shorter := every
	shorter.Config.HeartbeatGrace = 600
	if got := shorter.DueAfterEdit(every, now); !got.Equal(every.NextRunAt) {
		t.Error("an interval's deadline moves to", got)
	}
}
