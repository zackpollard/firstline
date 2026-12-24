package paging

import (
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

// Treat a local calendar as UTC while doing wall-clock arithmetic.
func wall(t time.Time) time.Time {
	y, m, d := t.Date()
	h, min, sec := t.Clock()
	return time.Date(y, m, d, h, min, sec, t.Nanosecond(), time.UTC)
}

func minute(text string) int {
	if text == "24:00" {
		return 1440
	}
	t, err := time.Parse("15:04", text)
	if err != nil {
		return -1
	}
	return t.Hour()*60 + t.Minute()
}

// Within one zone interval wall time advances uniformly. Start again at
// each offset change so missing minutes vanish and repeated minutes count twice.
func hours(u domain.User, now time.Time) (bool, *time.Time) {
	if len(u.Hours) == 0 {
		return true, nil
	}
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		return false, nil
	}
	for at := now; at.Before(now.AddDate(0, 0, 15)); {
		local := at.In(loc)
		_, end := local.ZoneBounds()
		w := wall(local)
		sunday := w.Truncate(24*time.Hour).AddDate(0, 0, -int(w.Weekday()))
		var next time.Time
		for _, window := range u.Hours {
			start, stop := minute(window.Start), minute(window.End)
			if start < 0 || stop < 0 || start >= 1440 {
				continue
			}
			if stop <= start {
				stop += 1440
			}
			for _, day := range window.Days {
				if day < 0 || day > 6 {
					continue
				}
				for _, offset := range []int{-7, 0, 7} {
					d := sunday.AddDate(0, 0, day+offset)
					from, to := d.Add(time.Duration(start)*time.Minute), d.Add(time.Duration(stop)*time.Minute)
					if !w.Before(to) {
						continue
					}
					candidate := at.Add(max(from.Sub(w), 0)).UTC()
					next = earlier(next, candidate)
				}
			}
		}
		if next.IsZero() {
			return false, nil
		}
		if end.IsZero() || next.Before(end) {
			if next.Equal(now) {
				return true, nil
			}
			return false, &next
		}
		at = end
	}
	return false, nil
}

// awake reports whether somebody is within hours that they chose, which says that they're up and
// needn't be woken. Without hours, or with some that cover the whole week, it can be their night.
func awake(u domain.User, now time.Time) bool {
	if in, _ := hours(u, now); !in {
		return false
	}
	for at := now; at.Before(now.AddDate(0, 0, 7)); at = at.Add(15 * time.Minute) {
		if in, _ := hours(u, at); !in {
			return true
		}
	}
	return false
}

// daytime reports whether somebody may be bothered with what isn't a page.
func daytime(u domain.User, now time.Time) bool {
	in, _ := hours(u, now)
	hour := local(u, now).Hour()
	return awake(u, now) || in && hour >= 9 && hour < 21
}

func local(u domain.User, t time.Time) time.Time {
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		loc = time.UTC
	}
	return t.In(loc)
}
