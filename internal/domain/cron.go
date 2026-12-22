package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule is when a job runs, from five cron fields: minute, hour, day of the month, month and
// day of the week. Each is a set of bits.
type Schedule struct {
	minutes, hours, days, months, weekdays uint64
	// bothDays is for a day field that starts with a star. Otherwise either of the two is enough.
	bothDays bool
	// timed schedules run at a time of day, once each, also when the clocks change. The others
	// run whenever the clock shows a minute that matches.
	timed bool
}

type cronField struct {
	name      string
	low, high uint64
	names     string // three letters each, from low on
}

var cronFields = [5]cronField{
	{"minute", 0, 59, ""},
	{"hour", 0, 23, ""},
	{"day of the month", 1, 31, ""},
	{"month", 1, 12, "janfebmaraprmayjunjulaugsepoctnovdec"},
	{"day of the week", 0, 7, "sunmontuewedthufrisat"},
}

var cronWords = map[string]string{
	"@hourly": "0 * * * *", "@daily": "0 0 * * *", "@midnight": "0 0 * * *", "@weekly": "0 0 * * 0",
	"@monthly": "0 0 1 * *", "@yearly": "0 0 1 1 *", "@annually": "0 0 1 1 *",
}

// ParseSchedule reads a schedule the way Debian's cron and Healthchecks do.
func ParseSchedule(text string) (Schedule, error) {
	text = strings.ToLower(strings.TrimSpace(text))
	if strings.HasPrefix(text, "@") {
		long, ok := cronWords[text]
		if !ok {
			return Schedule{}, fmt.Errorf("doesn't know %s, only @hourly, @daily, @weekly, @monthly and @yearly", text)
		}
		text = long
	}
	parts := strings.Fields(text)
	if len(parts) != len(cronFields) {
		return Schedule{}, fmt.Errorf("needs five parts, such as 0 3 * * * for 03:00 every day, but has %d", len(parts))
	}
	var sets [len(cronFields)]uint64
	for i, part := range parts {
		var err error
		if sets[i], err = cronFields[i].parse(part); err != nil {
			return Schedule{}, err
		}
	}
	star := func(i int) bool { return strings.HasPrefix(parts[i], "*") }
	s := Schedule{
		minutes: sets[0], hours: sets[1], days: sets[2], months: sets[3], weekdays: sets[4] | sets[4]>>7, // 7 is Sunday too
		bothDays: star(2) || star(4), timed: !star(0) && !star(1),
	}
	if s.Next(time.Unix(0, 0).UTC()).IsZero() {
		return Schedule{}, errors.New("never comes round, because no month has that day")
	}
	return s, nil
}

func (f cronField) parse(text string) (set uint64, err error) {
	for part := range strings.SplitSeq(text, ",") {
		span, step, stepped := strings.Cut(part, "/")
		first, last, ranged := strings.Cut(span, "-")
		low, high := f.low, f.high
		if span != "*" {
			if low, err = f.value(first); err != nil {
				return 0, err
			}
			if ranged {
				if high, err = f.value(last); err != nil {
					return 0, err
				}
			} else if !stepped {
				high = low
			}
		}
		if low > high {
			return 0, fmt.Errorf("has the %s range %s, which ends before it starts", f.name, span)
		}
		every := uint64(1)
		if stepped {
			if every, err = strconv.ParseUint(step, 10, 8); err != nil || every == 0 {
				return 0, fmt.Errorf("has the step %q, which isn't a number from 1", step)
			}
		}
		for v := low; v <= high; v += every {
			set |= 1 << v
		}
	}
	return set, nil
}

func (f cronField) value(text string) (uint64, error) {
	if at := strings.Index(f.names, text); len(text) == 3 && at >= 0 && at%3 == 0 {
		return f.low + uint64(at/3), nil
	}
	v, err := strconv.ParseUint(text, 10, 8)
	switch {
	case err == nil && v >= f.low && v <= f.high:
		return v, nil
	case strings.ContainsAny(text, "#?") || strings.HasSuffix(text, "l") || strings.HasSuffix(text, "w"):
		return 0, errors.New("uses L, W, # or ?, which Firstline can't work out")
	}
	return 0, fmt.Errorf("has the %s %q, which isn't between %d and %d", f.name, text, f.low, f.high)
}

// Next is the first time after a moment, in the time zone that the moment is given in. It's zero
// when there is none in the next 50 years.
func (s Schedule) Next(after time.Time) time.Time {
	if !s.timed {
		return s.match(after)
	}
	zone := after.Location()
	_, offset := after.Zone()
	wall := after.UTC().Add(time.Duration(offset) * time.Second)
	for {
		if wall = s.match(wall); wall.IsZero() {
			return wall
		}
		// In autumn this can be before the moment: the clock shows 01:10 again, and what runs
		// at 01:30 ran the first time round.
		if at := firstShown(wall, zone); at.After(after) {
			return at
		}
	}
}

// match is the first minute after a moment whose local time matches.
func (s Schedule) match(after time.Time) time.Time {
	at := after.Truncate(time.Minute).Add(time.Minute)
	for end := after.Year() + 50; at.Year() <= end; {
		year, month, day := at.Date()
		hour, minute := at.Hour(), at.Minute()
		switch {
		case !has(s.months, int(month)):
			month, day, hour, minute = month+1, 1, 0, 0
		case !s.runsOn(day, at.Weekday()):
			day, hour, minute = day+1, 0, 0
		case !has(s.hours, hour):
			hour, minute = hour+1, 0
		case !has(s.minutes, minute):
			minute++
		default:
			return at
		}
		// The clock runs evenly until its zone changes. Look again there.
		_, offset := at.Zone()
		_, change := at.ZoneBounds()
		at = time.Date(year, month, day, hour, minute, 0, 0, time.UTC).Add(-time.Duration(offset) * time.Second).In(at.Location())
		if !change.IsZero() && change.Before(at) {
			at = change
		}
	}
	return time.Time{}
}

func (s Schedule) runsOn(day int, weekday time.Weekday) bool {
	date, week := has(s.days, day), has(s.weekdays, int(weekday))
	if s.bothDays {
		return date && week
	}
	return date || week
}

func has(set uint64, v int) bool { return set>>v&1 == 1 }

// firstShown is the first moment when the clock in a zone shows a time or a later one. wall is
// that time as if it were UTC.
func firstShown(wall time.Time, zone *time.Location) time.Time {
	at := wall.Add(-24 * time.Hour).In(zone) // no clock shows it that early
	for {
		_, offset := at.Zone()
		_, change := at.ZoneBounds()
		shown := wall.Add(-time.Duration(offset) * time.Second).In(zone)
		if shown.Before(at) { // the change to this offset skipped it
			shown = at
		}
		if change.IsZero() || shown.Before(change) {
			return shown
		}
		at = change
	}
}
