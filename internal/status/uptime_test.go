package status

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestCalendarDays(t *testing.T) {
	for _, tc := range []struct {
		date    string
		hours   int
		percent float64
	}{
		{"2026-03-08", 23, 95.652},
		{"2026-11-01", 25, 96},
	} {
		t.Run(tc.date, func(t *testing.T) {
			storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
				ctx := t.Context()
				const zone = "America/New_York"
				loc, err := time.LoadLocation(zone)
				require(t, err)
				start, err := time.ParseInLocation(time.DateOnly, tc.date, loc)
				require(t, err)
				clk.Set(start)
				require(t, db.PutSetting(ctx, "statusPage", map[string]string{"timezone": zone}, false))
				p := component(t, db, "photos")
				_, err = db.SetComponentStatus(ctx, p.ID, domain.StatusOutage, clk.Now())
				require(t, err)
				_, err = db.SetComponentStatus(ctx, p.ID, domain.StatusDegraded, clk.Advance(time.Hour))
				require(t, err)
				clk.Set(start.AddDate(0, 0, 1))
				rows, err := service(db, clk).Uptime(ctx, 3, p.ID)
				require(t, err)
				u := rows[0]
				if len(u.Days) != 3 || u.Days[0].HasData || u.Days[2].HasData || u.Percent == nil || *u.Percent != tc.percent {
					t.Fatalf("%+v, want %v", u, tc.percent)
				}
				day := u.Days[1]
				if !day.HasData || day.Date != tc.date || day.Worst != domain.StatusOutage || day.OutageSeconds != 3600 || day.DegradedSecs != int64(tc.hours-1)*3600 {
					t.Fatal(day)
				}
			})
		})
	}
}

// In these places the clocks go forward at midnight, so one day a year has no 00:00.
func TestDaysWithoutMidnight(t *testing.T) {
	for zone, date := range map[string]string{
		"America/Santiago": "2026-09-06", "America/Havana": "2026-03-08", "Atlantic/Azores": "2026-03-29", "Africa/Cairo": "2026-04-24",
	} {
		t.Run(zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			require(t, err)
			short, err := time.Parse(time.DateOnly, date)
			require(t, err)
			for days := 1; days <= 4; days++ {
				now := time.Date(short.Year(), short.Month(), short.Day()+2, 12, 0, 0, 0, loc)
				got := dayBoundaries(now, days, loc)
				if len(got) != days+1 || !got[days].Equal(now) {
					t.Fatal(got)
				}
				for n, start := range got[:days] {
					want := short.AddDate(0, 0, 3-days+n).Format(time.DateOnly)
					before := start.Add(-time.Millisecond).Format(time.DateOnly)
					if start.Format(time.DateOnly) != want || before >= want {
						t.Errorf("day %d of %d starts at %s, want the start of %s", n, days, start, want)
					}
				}
			}
		})
	}
}

func TestUptimeWeightsAndIncidentDays(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		p := component(t, db, "photos")
		m := component(t, db, "mail")
		for _, public := range []bool{true, false} {
			inc := domain.Incident{Status: domain.IncidentResolved, Public: public, ResolvedAt: new(clk.Now().Add(16 * time.Hour)),
				Components: []domain.IncidentComponent{
					{ComponentID: p.ID, Impact: domain.ImpactOutage, AddedAt: clk.Now(), RecoveredAt: new(clk.Now().Add(12 * time.Hour))},
					{ComponentID: m.ID, Impact: domain.ImpactDegraded, AddedAt: clk.Now().Add(12 * time.Hour)},
				}}
			require(t, db.CreateIncident(ctx, &inc))
		}
		set := func(id string, status domain.ComponentStatus) {
			t.Helper()
			_, err := db.SetComponentStatus(ctx, id, status, clk.Now())
			require(t, err)
		}
		set(p.ID, domain.StatusMaintenance)
		set(m.ID, domain.StatusDegraded)
		clk.Advance(4 * time.Hour)
		set(p.ID, domain.StatusOperational)
		clk.Advance(7 * time.Hour)
		set(p.ID, domain.StatusOutage)
		clk.Advance(3 * time.Hour)
		set(p.ID, domain.StatusDegraded)
		clk.Advance(2 * time.Hour)
		rows, err := s.Uptime(ctx, 3, m.ID, p.ID)
		require(t, err)
		if len(rows) != 2 || rows[0].ComponentID != m.ID || *rows[0].Percent != 100 || *rows[1].Percent != 75 {
			t.Fatal(rows)
		}
		days := rows[1].Days
		if days[0].HasData || !days[1].HasData || days[1].OutageSeconds != 3600 || days[2].OutageSeconds != 7200 || days[2].DegradedSecs != 7200 {
			t.Fatal(days)
		}
		if !slices.Equal(days[1].IncidentNumber, []int64{1}) || len(days[2].IncidentNumber) != 0 || len(rows[0].Days[1].IncidentNumber) != 0 || !slices.Equal(rows[0].Days[2].IncidentNumber, []int64{1}) {
			t.Fatal(rows)
		}
		if _, err := s.Uptime(ctx, 1, "missing"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatal(err)
		}
		for _, n := range []int{-1, 0, 366} {
			if _, err := s.Uptime(ctx, n); err == nil {
				t.Fatal(n)
			}
		}
	})
}

func TestNoDataAndRounding(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(db, clk)
		p := component(t, db, "photos")
		_, err := db.SetComponentStatus(ctx, p.ID, domain.StatusMaintenance, clk.Now())
		require(t, err)
		clk.Advance(time.Hour)
		rows, err := s.Uptime(ctx, 1)
		require(t, err)
		if len(rows) != 1 || rows[0].Percent != nil || rows[0].Days[0].Worst != domain.StatusMaintenance {
			t.Fatal(rows)
		}
		_, err = db.SetComponentStatus(ctx, p.ID, domain.StatusOutage, clk.Now())
		require(t, err)
		_, err = db.SetComponentStatus(ctx, p.ID, domain.StatusOperational, clk.Advance(time.Millisecond))
		require(t, err)
		clk.Advance(5 * time.Hour)
		rows, err = s.Uptime(ctx, 1)
		require(t, err)
		if *rows[0].Percent != 99.999 || rows[0].Days[0].Worst != domain.StatusOutage {
			t.Fatal(rows)
		}
	})
}
