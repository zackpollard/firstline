package monitor

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

const (
	// maxProblemChecks is how many problem checks one monitor has at most. The check for what an
	// answer left out isn't counted, so that there is always room for it.
	maxProblemChecks = 200
	// maxChecklessRows is how many rows without a check one monitor keeps, those seen last.
	maxChecklessRows = 200
	// overProblemLimit is how long a problem check stays once it's over; a muted one stays a year.
	overProblemLimit = 30 * 24 * time.Hour
	overMutedLimit   = 365 * 24 * time.Hour
)

// problems turns one readable answer into checks of the problems it names, and stores what it
// changes about the problems the monitor had. It runs in the transaction of the look, after the
// result is stored, so a result that was superseded changes nothing here either.
func (s *Service) problems(ctx context.Context, m domain.Monitor, report appreport.Report, at time.Time) ([]domain.Signal, error) {
	// The built-in source first and then the monitor's checks in ID order, as everything that
	// changes several checks at once does: expiry must not deadlock with an incident on Postgres.
	if _, err := s.Store.LockSource(ctx, domain.BuiltinSourceID); err != nil {
		return nil, err
	}
	checks, err := s.Store.LockMonitorChecks(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	own, ok := checks[m.ID]
	if !ok {
		return nil, fmt.Errorf("monitor %s has no check of its own", m.ID)
	}
	list, err := s.Store.AppProblems(ctx, m.ID)
	if err != nil {
		return nil, err
	}
	rows := make(map[string]domain.AppProblem, len(list))
	problemChecks := 0
	for _, p := range list {
		rows[p.Key] = p
		if p.CheckID != nil && p.Key != domain.MoreKey {
			problemChecks++
		}
	}
	// Under an hour, a problem has to be in two readable answers in a row before it counts.
	needed := 1
	if interval(m) < time.Hour {
		needed = 2
	}
	// A cut list says nothing about the problems it didn't return, so they keep what they had.
	complete := report.LeftOut == 0 && report.Unread == 0
	returned := make(map[string]bool, len(report.Problems))
	for _, problem := range report.Problems {
		returned[problem.Key] = true
	}
	var signals []domain.Signal
	dirty := make(map[string]domain.AppProblem)
	var forgotten []string
	noRoom := 0

	// heard says whether a check hears the signal: when something changed, or an incident waits
	// for it, as with the certificate. A check made now always hears it.
	heard := func(c domain.Check, sig domain.Signal) bool {
		return !nothingNew(c, sig) || c.InIncident()
	}
	forget := func(key string) {
		forgotten = append(forgotten, key)
		delete(rows, key)
		delete(dirty, key)
	}
	// checkOf is the check a row has, by its key: a check that an incident's record kept outlives
	// its row, and a row never names a check that is gone.
	checkOf := func(key string) (domain.Check, error) {
		if c, ok := checks[m.ProblemKey(key)]; ok {
			return c, nil
		}
		return domain.Check{}, fmt.Errorf("the problem %q of monitor %s has no check", key, m.ID)
	}

	// Problem checks that have been over too long go first, before any signal is made: a signal
	// for a check that is deleted right after would make ingest create it anew, without its row
	// or settings. What this answer returned stays. The check for what an answer left out is
	// dealt with below, where it is known whether this answer leaves something out.
	for key, row := range rows {
		if key == domain.MoreKey || returned[key] || row.CheckID == nil || row.OverSince == nil {
			continue
		}
		c, err := checkOf(key)
		if err != nil {
			return nil, err
		}
		limit := overProblemLimit
		if c.Muted {
			limit = overMutedLimit
		}
		if at.Sub(*row.OverSince) < limit {
			continue
		}
		if err := s.Store.DropDerivedCheck(ctx, c, at); err != nil {
			return nil, err
		}
		// The row goes with the drop, also when the check stays as an incident's history.
		if err := s.Store.DeleteAppProblem(ctx, m.ID, key); err != nil {
			return nil, err
		}
		delete(rows, key)
		delete(dirty, key)
		delete(checks, m.ProblemKey(key))
		problemChecks--
	}

	// A whole answer without a problem ends it, and Seen starts again from nothing: Seen counts
	// readable answers in a row that had it. One that left things out says nothing about the
	// problems it didn't return, and a look that reached nothing says nothing at all. What ends
	// here counts as over before room is made below.
	for key, row := range rows {
		if key == domain.MoreKey || returned[key] {
			continue
		}
		if row.CheckID == nil {
			if complete {
				// It never counted, and a whole answer without it forgets it.
				forget(key)
			}
			continue
		}
		if !complete {
			continue
		}
		if row.Seen != 0 || row.OverSince == nil {
			row.Seen = 0
			if row.OverSince == nil {
				row.OverSince = &at
			}
			rows[key] = row
			dirty[key] = row
		}
	}

	// Room is made by dropping the problem checks that have been over the longest, collected once
	// per answer with one query for their history, so that making room for several new problems
	// asks once. What this answer returned is never pushed out. Neither is one that's muted, nor one
	// that an open incident waits for: it hears that it's over first, and can go with the next answer.
	// The check of one that an incident's record needs stays, without its row.
	collected := false
	var candidates []domain.AppProblem
	var history map[string]bool
	makeRoom := func() (bool, error) {
		if !collected {
			collected = true
			var err error
			if history, err = s.Store.MonitorChecksInIncidents(ctx, m.ID); err != nil {
				return false, err
			}
			for key, row := range rows {
				if key == domain.MoreKey || returned[key] || row.CheckID == nil || row.OverSince == nil {
					continue
				}
				if c, ok := checks[m.ProblemKey(key)]; !ok || c.Muted || c.InIncident() {
					continue
				}
				candidates = append(candidates, row)
			}
			slices.SortFunc(candidates, func(a, b domain.AppProblem) int {
				if c := a.OverSince.Compare(*b.OverSince); c != 0 {
					return c
				}
				return strings.Compare(a.Key, b.Key)
			})
		}
		for len(candidates) > 0 {
			row := candidates[0]
			candidates = candidates[1:]
			c, ok := checks[m.ProblemKey(row.Key)]
			if !ok {
				continue
			}
			if err := s.Store.DropDerivedCheckKnown(ctx, c, at, history[c.ID]); err != nil {
				return false, err
			}
			if err := s.Store.DeleteAppProblem(ctx, m.ID, row.Key); err != nil {
				return false, err
			}
			delete(rows, row.Key)
			delete(dirty, row.Key)
			delete(checks, m.ProblemKey(row.Key))
			return true, nil
		}
		return false, nil
	}

	for _, problem := range report.Problems {
		row, ok := rows[problem.Key]
		if !ok {
			row = domain.AppProblem{Key: problem.Key, FirstSeenAt: at}
		}
		// The text comes from the app, so what looks like a credential is masked before it's
		// stored, logged or put into a name. A link redact would change is no link.
		row.Text = redact.StoredText(problem.Text)
		row.Link = problem.Link
		if redact.StoredText(row.Link) != row.Link {
			row.Link = ""
		}
		row.LastSeenAt, row.OverSince = at, nil
		row.Seen++
		rows[problem.Key] = row
		if row.CheckID == nil {
			if row.Seen < needed {
				dirty[problem.Key] = row
				continue
			}
			// It counts now, so it gets a check of its own, if there is room.
			for problemChecks >= maxProblemChecks {
				freed, err := makeRoom()
				if err != nil {
					return nil, err
				}
				if !freed {
					break
				}
				problemChecks--
			}
			if problemChecks >= maxProblemChecks {
				// No room: it counts as left out, and keeps its row until there is room.
				noRoom++
				dirty[problem.Key] = row
				continue
			}
			if c, ok := checks[m.ProblemKey(problem.Key)]; ok {
				// A check that an incident's record kept outlives its row: adopt it, with its
				// name, settings and mute, rather than make one that clashes with it.
				if own.Muted && !c.Muted {
					c.Muted = true
					if err := s.Store.ConfigureCheck(ctx, &c); err != nil {
						return nil, err
					}
					row.MutedWithMonitor = true
				}
				row.CheckID = &c.ID
				rows[problem.Key] = row
				dirty[problem.Key] = row
				problemChecks++
				if sig := withName(c, problemSignal(m, row, domain.CheckFiring)); heard(c, sig) {
					signals = append(signals, sig)
				}
				continue
			}
			sig := problemSignal(m, row, domain.CheckFiring)
			made := ownCheck(sig)
			made.Muted = own.Muted
			if err := s.Store.CreateCheck(ctx, &made); err != nil {
				return nil, err
			}
			row.CheckID = &made.ID
			row.MutedWithMonitor = own.Muted
			rows[problem.Key] = row
			dirty[problem.Key] = row
			checks[m.ProblemKey(problem.Key)] = made
			problemChecks++
			signals = append(signals, sig)
			continue
		}
		dirty[problem.Key] = row
		if row.Seen < needed {
			// It has to be in as many readable answers in a row again before it fires.
			continue
		}
		c, err := checkOf(problem.Key)
		if err != nil {
			return nil, err
		}
		if sig := withName(c, problemSignal(m, row, domain.CheckFiring)); heard(c, sig) {
			signals = append(signals, sig)
		}
	}

	// What a whole answer ended hears that it is over, unless room was made by dropping it.
	if complete {
		for key, row := range rows {
			if key == domain.MoreKey || returned[key] || row.CheckID == nil {
				continue
			}
			c, err := checkOf(key)
			if err != nil {
				return nil, err
			}
			if sig := withName(c, problemSignal(m, row, domain.CheckOK)); heard(c, sig) {
				signals = append(signals, sig)
			}
		}
	}

	// What the answer left out gets a check of its own, and the first whole answer ends it.
	leftOut := report.LeftOut + noRoom
	more, hasMore := rows[domain.MoreKey]
	if leftOut > 0 || report.Unread > 0 {
		if !hasMore {
			more = domain.AppProblem{Key: domain.MoreKey, FirstSeenAt: at}
		}
		more.Text = moreSummary(leftOut, report.Unread, len(report.Problems)-noRoom)
		more.LastSeenAt, more.OverSince = at, nil
		more.Seen++
		rows[domain.MoreKey] = more
		if more.CheckID == nil {
			if more.Seen < needed {
				dirty[domain.MoreKey] = more
			} else if c, ok := checks[m.ProblemKey(domain.MoreKey)]; ok {
				// Adopt a check that an incident's record kept, as for a problem. Room for this
				// check is always there: it isn't counted in the 200.
				if own.Muted && !c.Muted {
					c.Muted = true
					if err := s.Store.ConfigureCheck(ctx, &c); err != nil {
						return nil, err
					}
					more.MutedWithMonitor = true
				}
				more.CheckID = &c.ID
				rows[domain.MoreKey] = more
				dirty[domain.MoreKey] = more
				if sig := withName(c, moreSignal(m, more, domain.CheckFiring)); heard(c, sig) {
					signals = append(signals, sig)
				}
			} else {
				sig := moreSignal(m, more, domain.CheckFiring)
				made := ownCheck(sig)
				made.Muted = own.Muted
				if err := s.Store.CreateCheck(ctx, &made); err != nil {
					return nil, err
				}
				more.CheckID = &made.ID
				more.MutedWithMonitor = own.Muted
				rows[domain.MoreKey] = more
				dirty[domain.MoreKey] = more
				checks[m.ProblemKey(domain.MoreKey)] = made
				signals = append(signals, sig)
			}
		} else {
			dirty[domain.MoreKey] = more
			if more.Seen >= needed {
				c, err := checkOf(domain.MoreKey)
				if err != nil {
					return nil, err
				}
				if sig := withName(c, moreSignal(m, more, domain.CheckFiring)); heard(c, sig) {
					signals = append(signals, sig)
				}
			}
		}
	} else if hasMore {
		if more.CheckID == nil {
			forget(domain.MoreKey)
		} else {
			c, err := checkOf(domain.MoreKey)
			if err != nil {
				return nil, err
			}
			limit := overProblemLimit
			if c.Muted {
				limit = overMutedLimit
			}
			if more.OverSince != nil && at.Sub(*more.OverSince) >= limit {
				// It has been over too long: it goes before any signal is made for it.
				if err := s.Store.DropDerivedCheck(ctx, c, at); err != nil {
					return nil, err
				}
				if err := s.Store.DeleteAppProblem(ctx, m.ID, domain.MoreKey); err != nil {
					return nil, err
				}
				delete(rows, domain.MoreKey)
				delete(dirty, domain.MoreKey)
				delete(checks, m.ProblemKey(domain.MoreKey))
			} else {
				if more.Seen != 0 || more.OverSince == nil {
					more.Seen = 0
					if more.OverSince == nil {
						more.OverSince = &at
					}
					rows[domain.MoreKey] = more
					dirty[domain.MoreKey] = more
				}
				if sig := withName(c, moreSignal(m, more, domain.CheckOK)); heard(c, sig) {
					signals = append(signals, sig)
				}
			}
		}
	}

	// Rows without a check are kept for when there is room, but not for ever: at most
	// maxChecklessRows of them, those seen last.
	var checkless []domain.AppProblem
	for _, row := range rows {
		if row.CheckID == nil {
			checkless = append(checkless, row)
		}
	}
	if len(checkless) > maxChecklessRows {
		slices.SortFunc(checkless, func(a, b domain.AppProblem) int {
			if c := a.LastSeenAt.Compare(b.LastSeenAt); c != 0 {
				return c
			}
			if c := a.FirstSeenAt.Compare(b.FirstSeenAt); c != 0 {
				return c
			}
			return strings.Compare(a.Key, b.Key)
		})
		for _, row := range checkless[:len(checkless)-maxChecklessRows] {
			forget(row.Key)
		}
	}

	for _, p := range dirty {
		if err := s.Store.PutAppProblem(ctx, m.ID, p); err != nil {
			return nil, err
		}
	}
	for _, key := range forgotten {
		if err := s.Store.DeleteAppProblem(ctx, m.ID, key); err != nil {
			return nil, err
		}
	}
	return signals, nil
}

// problemSignal is what a problem's check hears from one readable answer.
func problemSignal(m domain.Monitor, p domain.AppProblem, state domain.CheckState) domain.Signal {
	return domain.Signal{
		ExternalKey: m.ProblemKey(p.Key), Name: m.ProblemName(p.Text), State: state, Impact: domain.ImpactDegraded,
		Summary: p.Text, Labels: m.ProblemLabels(),
	}
}

// withName keeps the name a check was made with; only its summary follows the text.
func withName(c domain.Check, sig domain.Signal) domain.Signal {
	sig.Name = c.Name
	return sig
}

// moreSignal is what the check for what an answer left out hears; its name doesn't follow the text.
func moreSignal(m domain.Monitor, p domain.AppProblem, state domain.CheckState) domain.Signal {
	sig := problemSignal(m, p, state)
	sig.Name = m.MoreProblemsName()
	return sig
}

// moreSummary says how much one answer left out, and how many of its problems found room.
func moreSummary(leftOut, unread, shown int) string {
	var parts []string
	switch {
	case leftOut == 1 && shown == 0:
		parts = append(parts, "1 problem isn't shown")
	case leftOut > 0 && shown == 0:
		parts = append(parts, fmt.Sprintf("%d problems aren't shown", leftOut))
	case leftOut == 1:
		parts = append(parts, fmt.Sprintf("1 more problem than the %d shown", shown))
	case leftOut > 0:
		parts = append(parts, fmt.Sprintf("%d more problems than the %d shown", leftOut, shown))
	}
	if unread == 1 {
		parts = append(parts, "1 entry wasn't looked at")
	} else if unread > 0 {
		parts = append(parts, fmt.Sprintf("%d entries weren't looked at", unread))
	}
	return strings.Join(parts, "; ")
}
