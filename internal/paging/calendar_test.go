package paging

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// onDuty reads the definition of a weekly window literally: the local clock shows
// a time inside it, or inside one that began the day before.
func onDuty(u domain.User, at time.Time) bool {
	if len(u.Hours) == 0 {
		return true
	}
	loc, err := time.LoadLocation(u.Timezone)
	if err != nil {
		return false
	}
	local := at.In(loc)
	now, today := local.Hour()*60+local.Minute(), int(local.Weekday())
	return slices.ContainsFunc(u.Hours, func(w domain.HoursWindow) bool {
		start, stop := minute(w.Start), minute(w.End)
		return slices.ContainsFunc(w.Days, func(day int) bool {
			if stop > start {
				return day == today && now >= start && now < stop
			}
			return day == today && now >= start || (day+1)%7 == today && now < stop
		})
	})
}

func TestHoursAgainstTheClock(t *testing.T) {
	clock := []string{"00:00", "00:30", "01:15", "02:00", "02:30", "03:00", "09:00", "18:00", "23:30", "24:00"}
	for seed := range uint64(21) {
		rng := rand.New(rand.NewPCG(seed, 1))
		u := domain.User{Timezone: []string{"Europe/London", "America/New_York", "Australia/Lord_Howe", "Asia/Kolkata", "UTC"}[rng.IntN(5)]}
		for range 1 + rng.IntN(2) {
			w := domain.HoursWindow{Start: clock[rng.IntN(len(clock)-1)], End: clock[rng.IntN(len(clock))]}
			for day := range 7 {
				if rng.IntN(3) == 0 || day == int(seed%7) {
					w.Days = append(w.Days, day)
				}
			}
			u.Hours = append(u.Hours, w)
		}
		// Both of 2026's clock changes fall in one of these weeks for every zone above.
		for _, day := range []string{"2026-03-07", "2026-03-27", "2026-04-03", "2026-10-02", "2026-10-23", "2026-10-30"} {
			at := instant(t, day+"T00:00:00Z").Add(time.Duration(rng.IntN(48*60)) * time.Minute)
			for range 4 {
				in, next := hours(u, at)
				if in != onDuty(u, at) {
					t.Fatalf("%+v at %s: in hours %v", u, at, in)
				}
				if !in {
					want := at
					for !onDuty(u, want) && want.Before(at.AddDate(0, 0, 15)) {
						want = want.Add(time.Minute)
					}
					if next == nil || !next.Equal(want) {
						t.Fatalf("%+v at %s: next %v, want %s", u, at, next, want)
					}
				}
				at = at.Add(time.Duration(rng.IntN(300)) * time.Minute)
			}
		}
	}
}

// Walking a year of a rota by its own handovers visits the members in order, each
// for about a shift, and agrees with asking at any moment between.
func TestRotaHandovers(t *testing.T) {
	for _, zone := range []string{"Europe/London", "America/New_York", "Australia/Lord_Howe", "Asia/Kolkata"} {
		for _, days := range []int{1, 7, 14} {
			loc, err := time.LoadLocation(zone)
			must(t, err)
			r := domain.Rota{ID: "r", Timezone: zone, ShiftDays: days, Members: []string{"a", "b", "c"}, StartsAt: time.Date(2026, 1, 4, 2, 15, 0, 0, loc).UTC()}
			at := r.StartsAt
			for n := 0; at.Before(r.StartsAt.AddDate(1, 0, 0)); n++ {
				who, change := shift(r, nil, at)
				length := change.Sub(at)
				if who != r.Members[n%3] || length < time.Duration(days*24-2)*time.Hour || length > time.Duration(days*24+2)*time.Hour {
					t.Fatalf("%s: shift %d of %s from %s lasts %s", zone, n, who, at, length)
				}
				if late, _ := shift(r, nil, change.Add(-time.Millisecond)); late != who {
					t.Fatalf("%s: %s lost the last moment before %s", zone, who, change)
				}
				at = change
			}
		}
	}
}

// back agrees with looking at every minute, whoever has the rota and whoever covers.
func TestHoldEndsWhenSomeoneIsBack(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 2))
		r := roster{users: map[string]domain.User{}, rotas: map[string]domain.Rota{}, channels: map[string][]domain.Channel{}}
		names := []string{"a", "b", "c"}
		for _, name := range names {
			r.users[name] = domain.User{ID: name, Timezone: "Europe/London", Hours: []domain.HoursWindow{{Days: []int{rng.IntN(7), rng.IntN(7)}, Start: []string{"06:00", "09:00", "12:00"}[rng.IntN(3)], End: "17:00"}}}
		}
		at := storetest.Start.Add(time.Duration(rng.IntN(7*24*60)) * time.Minute)
		r.rotas["r"] = domain.Rota{ID: "r", Timezone: "UTC", ShiftDays: 1 + rng.IntN(3), Members: names, StartsAt: storetest.Start.AddDate(0, 0, -9)}
		for n := range rng.IntN(3) {
			from := at.Add(time.Duration(rng.IntN(72)+n) * time.Hour)
			r.overrides = append(r.overrides, domain.RotaOverride{RotaID: "r", UserID: names[rng.IntN(3)], StartsAt: from, EndsAt: from.Add(time.Duration(1+rng.IntN(30)) * time.Hour)})
		}
		slices.SortFunc(r.overrides, func(a, b domain.RotaOverride) int { return a.StartsAt.Compare(b.StartsAt) })
		policy := domain.EscalationPolicy{Repeat: 1, Steps: []domain.EscalationStep{{WaitMinutes: 1, Targets: []domain.PageTarget{{Kind: "rota", ID: "r"}}}}}
		if rng.IntN(2) == 0 {
			policy.Steps = append(policy.Steps, domain.EscalationStep{WaitMinutes: 1, Targets: []domain.PageTarget{{Kind: "user", ID: "c"}}})
		}
		anyone := func(when time.Time) bool {
			return onDuty(r.users[onRota(r.rotas["r"], r.overrides, when)], when) || len(policy.Steps) == 2 && onDuty(r.users["c"], when)
		}
		got := r.onCall(policy, nil, at).HeldUntil
		if anyone(at) {
			if got != nil {
				t.Fatalf("seed %d: held while someone is in hours", seed)
			}
			continue
		}
		want := at
		for !anyone(want) && want.Before(at.AddDate(0, 0, 60)) {
			want = want.Add(time.Minute)
		}
		if got == nil || !got.Equal(want) {
			t.Fatalf("seed %d at %s: held until %v, want %s", seed, at, got, want)
		}
	}
}
