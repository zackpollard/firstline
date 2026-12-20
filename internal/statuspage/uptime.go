package statuspage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
)

const (
	// mostBars is how many bars still read as separate days on a phone. A longer
	// history puts several days in each bar.
	mostBars = 90
	// mostProblems limits the written list of bad days.
	mostProblems = 20
)

func daysPerBar(days int) int { return max(1, (days+mostBars-1)/mostBars) }

// uptimes returns a view for each listed component. The page is worth showing without
// its history, so failing to work that out is logged and leaves it off.
func (s *Service) uptimes(ctx context.Context, b base) (map[string]*uptimeView, error) {
	if !b.settings.ShowUptime || len(b.listed) == 0 {
		return nil, nil
	}
	ids := make([]string, len(b.listed))
	for i, c := range b.listed {
		ids[i] = c.ID
	}
	list, err := s.Uptime.Uptime(ctx, b.settings.HistoryDays, ids...)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		s.Log.Error("status page: uptime left out", "error", err)
		return nil, nil
	}
	// A day lists every incident that touched it, internal ones too.
	index, err := s.Store.PublicIncidentIndex(ctx)
	if err != nil {
		return nil, err
	}
	public := make(map[int64]bool, len(index))
	for _, ref := range index {
		public[ref.Number] = true
	}
	out := make(map[string]*uptimeView, len(list))
	for _, u := range list {
		c := b.byID[u.ComponentID]
		if c.Public && len(u.Days) > 0 {
			out[c.ID] = newUptime(u, public)
		}
	}
	return out, nil
}

func newUptime(u domain.Uptime, public map[int64]bool) *uptimeView {
	v := &uptimeView{Percent: u.Percent, Days: len(u.Days), Caption: "No history yet"}
	firstData := len(u.Days)
	for i := len(u.Days) - 1; i >= 0; i-- {
		d := u.Days[i]
		if d.HasData {
			firstData = i
		}
		if !d.HasData || (d.Worst != domain.StatusOutage && d.Worst != domain.StatusDegraded) {
			continue
		}
		if len(v.Problems) == mostProblems {
			v.Earlier++
			continue
		}
		p := problemView{Date: dayName(d.Date), Text: dayText(d)}
		for _, n := range d.IncidentNumber {
			if public[n] {
				p.Incidents = append(p.Incidents, incidentLink{Number: n, Page: incidentPage(n)})
			}
		}
		v.Problems = append(v.Problems, p)
	}
	switch {
	case firstData == len(u.Days)-1:
		// Minutes of data make any percentage look absurd.
		v.Percent, v.Caption = nil, "History starts today"
	case u.Percent != nil && firstData < len(u.Days):
		v.Caption = percent(*u.Percent) + " uptime over " + count(len(u.Days)-firstData, "day")
	}
	v.draw(u.Days)
	return v
}

// Bars are drawn as dashed lines: three units of bar and one of gap for each, with one
// subpath for a whole run of good days, so ninety of them take a few bytes. A bar is
// taller the worse the day was, which makes a bad one stand out without colour. The
// stylesheet sets the same heights as stroke widths.
const (
	barUnit   = 4
	barHeight = 28
)

var barTop = map[string]int{
	string(domain.StatusOutage):      28,
	string(domain.StatusDegraded):    21,
	string(domain.StatusMaintenance): 15,
	string(domain.StatusOperational): 10,
	stateNone:                        2,
}

func (v *uptimeView) draw(days []domain.DayUptime) {
	per := daysPerBar(len(days))
	bars := barsOf(days, per)
	v.Width = len(bars)*barUnit - 1

	calm, counts := map[string]*strings.Builder{}, map[string]int{}
	var troubled []barsView
	for i := 0; i < len(bars); {
		state, end := bars[i].state, i+1
		if label := bars[i].label(); label != "" {
			troubled = append(troubled, barsView{State: state, Path: barPath(state, i, end), Label: label})
		} else {
			for end < len(bars) && bars[end].state == state {
				end++
			}
			if calm[state] == nil {
				calm[state] = &strings.Builder{}
			}
			calm[state].WriteString(barPath(state, i, end))
		}
		counts[state] += end - i
		i = end
	}

	var summary []string
	for _, st := range []domain.ComponentStatus{domain.StatusOperational, domain.StatusMaintenance, domain.StatusDegraded, domain.StatusOutage, stateNone} {
		state, word := string(st), strings.ToLower(componentWords[st])
		if state == stateNone {
			word = "with no data"
		}
		if calm[state] != nil {
			v.Bars = append(v.Bars, barsView{State: state, Path: calm[state].String()})
		}
		if counts[state] > 0 {
			summary = append(summary, fmt.Sprintf("%d %s", counts[state], word))
		}
	}
	v.Bars = append(v.Bars, troubled...)
	grouped := ""
	if per > 1 {
		grouped = fmt.Sprintf(", %d days to a bar", per)
	}
	v.Summary = fmt.Sprintf("The last %s%s: %s", count(len(days), "day"), grouped, strings.Join(summary, ", "))
}

func barPath(state string, from, to int) string {
	return fmt.Sprintf("M%d %gH%d", from*barUnit, barHeight-float64(barTop[state])/2, to*barUnit-1)
}

// bar is one or more days drawn as one, in the state of the worst of them.
type bar struct {
	state string
	days  []domain.DayUptime
}

// barsOf fills bars from the newest day back, so that the one with today in it is whole.
func barsOf(days []domain.DayUptime, per int) []bar {
	bars := make([]bar, (len(days)+per-1)/per)
	for i := range bars {
		end := len(days) - (len(bars)-1-i)*per
		some := days[max(0, end-per):end]
		bars[i] = bar{state: worstOf(some), days: some}
	}
	return bars
}

// label describes a bar worth pointing at. Others have none.
func (b bar) label() string {
	if b.state != string(domain.StatusOutage) && b.state != string(domain.StatusDegraded) {
		return ""
	}
	first, last := b.days[0], b.days[len(b.days)-1]
	if len(b.days) == 1 {
		return dayName(first.Date) + ": " + dayText(first)
	}
	return dayName(first.Date) + " to " + dayName(last.Date) + ": " + strings.ToLower(componentWords[domain.ComponentStatus(b.state)])
}

func worstOf(days []domain.DayUptime) string {
	worst, known := domain.StatusOperational, false
	for _, d := range days {
		if d.HasData {
			known, worst = true, domain.WorstStatus(worst, d.Worst)
		}
	}
	if !known {
		return stateNone
	}
	return string(worst)
}

func dayName(date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return t.Format("2 January")
}

func dayText(d domain.DayUptime) string {
	var parts []string
	if d.Worst == domain.StatusOutage {
		parts = append(parts, "unavailable"+lastingFor(d.OutageSeconds))
	}
	if d.Worst == domain.StatusDegraded || d.DegradedSecs > 0 {
		parts = append(parts, "having problems"+lastingFor(d.DegradedSecs))
	}
	return strings.Join(parts, " and ")
}

func lastingFor(seconds int64) string {
	if seconds <= 0 {
		return ""
	}
	return " for " + lasting(time.Duration(seconds)*time.Second)
}
