package paging

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

// levels answers for ntfy and Pushover, and says how loud everything they got since the last call was.
func (f *fixture) levels() func() string {
	var mu sync.Mutex
	var got []string
	f.route(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Host == "ntfy.sh" {
			got = append(got, "ntfy "+r.Header.Get("Priority"))
			return
		}
		level := "pushover " + r.FormValue("priority")
		if r.FormValue("priority") == "2" {
			level += " for " + r.FormValue("expire")
			fmt.Fprint(w, `{"status":1,"receipt":"rcpt"}`)
		} else {
			fmt.Fprint(w, `{"status":1}`) // only the highest priority has a receipt
		}
		got = append(got, level)
	})
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		slices.Sort(got)
		defer func() { got = nil }()
		return strings.Join(got, ", ")
	}
}

const loudest = "ntfy 5, pushover 2 for 3600"

// A quieter page is only for somebody who's up. Nobody else may sleep through one because of it.
func TestOnlyWhatCanWaitIsQuieter(t *testing.T) {
	every := []int{0, 1, 2, 3, 4, 5, 6}
	day, always := domain.HoursWindow{Days: every, Start: "07:00", End: "23:00"}, domain.HoursWindow{Days: every, Start: "00:00", End: "24:00"}
	for _, c := range []struct {
		name   string
		hours  []domain.HoursWindow
		urgent bool
		want   string
	}{
		{"in their hours", []domain.HoursWindow{day}, false, "ntfy 4, pushover 1"},
		{"urgent in their hours", []domain.HoursWindow{day}, true, loudest},
		{"without hours it can be their night", nil, false, loudest},
		{"hours that never end say nothing either", []domain.HoursWindow{always}, false, loudest},
	} {
		t.Run(c.name, func(t *testing.T) {
			each(t, func(f *fixture) {
				f.u.Hours = c.hours
				must(t, f.db.PutUser(f.ctx, &f.u))
				got := f.levels()
				f.channel(f.u, "ntfy", `{"topic":"pages"}`)
				f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
				f.request(c.urgent)
				f.tick()
				if levels := got(); levels != c.want {
					t.Errorf("got %s, want %s", levels, c.want)
				}
				for _, d := range f.latest().Deliveries {
					if d.Status != domain.DeliverySent {
						t.Error(d.ChannelKind, d.Status, d.Error)
					}
				}
			})
		})
	}
}

// What was quiet gets loud with everything else when the incident gets worse.
func TestAQuietPageGetsLoud(t *testing.T) {
	each(t, func(f *fixture) {
		f.u.Hours = []domain.HoursWindow{{Days: []int{0}, Start: "07:00", End: "23:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		got := f.levels()
		f.channel(f.u, "ntfy", `{"topic":"pages"}`)
		f.channel(f.u, "pushover", `{"token":"app","user":"key"}`)
		f.request(false)
		f.tick()
		if levels := got(); levels != "ntfy 4, pushover 1" {
			t.Fatal(levels)
		}
		f.i.Severity = domain.SeverityCritical
		must(t, f.db.UpdateIncident(f.ctx, &f.i))
		f.tick()
		if levels := got(); levels != loudest {
			t.Error(levels)
		}
	})
}

// The test is for the night, so it's as loud as it gets. Nobody can cancel its repeats, so they end soon.
func TestATestIsAsLoudAsAnUrgentPage(t *testing.T) {
	each(t, func(f *fixture) {
		got := f.levels()
		must(t, f.s.Channels().Test(f.ctx, f.channel(f.u, "ntfy", `{"topic":"pages"}`).ID))
		must(t, f.s.Channels().Test(f.ctx, f.channel(f.u, "pushover", `{"token":"app","user":"key"}`).ID))
		if levels := got(); levels != "ntfy 5, pushover 2 for 120" {
			t.Error(levels)
		}
	})
}
