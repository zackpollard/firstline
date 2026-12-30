package tools

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// appMonitor stores an app monitor with its own check, a request name and help.
func (e *env) appMonitor(name, request, help string) domain.Monitor {
	e.t.Helper()
	must(e.t, e.s.EnsureBuiltinSource(bg))
	mon := domain.Monitor{ID: id.New("mon"), Kind: domain.MonitorApp, Name: name, Enabled: true,
		IntervalSeconds: 600, FailuresToFire: 2, NextRunAt: e.clk.Now().Add(time.Hour),
		Config: domain.MonitorConfig{Request: request, Help: help}}
	own := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: mon.ID, Name: name, Configured: true}
	must(e.t, e.s.CreateCheck(bg, &own))
	mon.CheckID = own.ID
	must(e.t, e.s.CreateMonitor(bg, mon, nil))
	return mon
}

// problem stores a problem's row and puts its firing check on the incident.
func (e *env) problem(mon domain.Monitor, key, text, link string) domain.Check {
	e.t.Helper()
	c := domain.Check{ID: id.New("chk"), SourceID: domain.BuiltinSourceID, ExternalKey: mon.ProblemKey(key),
		Name: mon.ProblemName(text), Summary: text, ReportedImpact: domain.ImpactDegraded, Labels: mon.ProblemLabels(), Configured: true,
		State: domain.CheckFiring, StateSince: e.clk.Now(), LastSeenAt: e.clk.Now()}
	must(e.t, e.s.CreateCheck(bg, &c))
	must(e.t, e.s.PutAppProblem(bg, mon.ID, domain.AppProblem{Key: key, CheckID: &c.ID, Text: text, Link: link,
		FirstSeenAt: e.clk.Now(), LastSeenAt: e.clk.Now(), Seen: 2}))
	e.join(c)
	return c
}

// join puts an existing check on the incident, firing.
func (e *env) join(c domain.Check) {
	e.t.Helper()
	c.State, c.StateSince, c.LastSeenAt = domain.CheckFiring, e.clk.Now(), e.clk.Now()
	must(e.t, e.s.ObserveCheck(bg, &c))
	must(e.t, e.s.LinkCheck(bg, c.ID, e.incident.ID))
	must(e.t, e.s.JoinIncidentCheck(bg, e.incident.ID, c.ID))
}

// rowNamed finds a get_checks row by the check's name.
func rowNamed(t *testing.T, rows []object, name string) object {
	t.Helper()
	for _, r := range rows {
		if r["name"] == name {
			return r
		}
	}
	t.Fatalf("no row named %q in %v", name, rows)
	return nil
}

func TestGetChecksSaysWhatAnAppReported(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "Free space on atlas, or move the originals to the pool.")
		e.problem(mon, "9f2c4a71e0b3d585", "Storage for originals is almost full", "https://wiki.example.org/storage")
		e.problem(mon, "b7e19c04d2a8f653", "The map tiles can't be reached", "")
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		// The monitor's details stand on its first row only; the other names that row.
		var withDetails, withoutDetails object
		for _, r := range rows {
			if r["monitor"] != nil {
				withDetails = r
			} else if r["monitorDetailsOn"] != nil {
				withoutDetails = r
			}
		}
		if withDetails == nil || withoutDetails == nil {
			t.Fatalf("rows: %v", rows)
		}
		if withoutDetails["monitorDetailsOn"] != withDetails["id"] {
			t.Errorf("monitorDetailsOn: %v, want %v", withoutDetails["monitorDetailsOn"], withDetails["id"])
		}
		// The sentence says where the check comes from, and the app's own link comes with it.
		report, ok := withoutDetails["appReport"].(object)
		if !ok {
			t.Fatalf("no appReport in %v", withoutDetails)
		}
		wants(t, report["sentence"].(string), "An app reported this about itself, through the app report Library health.")
		// The monitor's row has the request, the owner's help and the problems there now.
		view, ok := withDetails["monitor"].(object)
		if !ok {
			t.Fatalf("no monitor in %v", withDetails)
		}
		if view["request"] != "library-health" {
			t.Errorf("request: %v", view["request"])
		}
		wants(t, view["help"].(string), "Free space on atlas")
		problems, ok := view["problems"].([]any)
		if !ok || len(problems) != 2 {
			t.Fatalf("problems: %v", view["problems"])
		}
		first := problems[0].(object)
		if first["text"] != "Storage for originals is almost full" || first["link"] != "https://wiki.example.org/storage" {
			t.Errorf("first problem: %v", first)
		}
		// The whole answer is data, so the app's text and link are inside the marks.
		out := e.call(e.agent(), "get_checks", ``, domain.CallSucceeded)
		if !out.Untrusted {
			t.Error("the answer isn't marked as data")
		}
	})
}

func TestGetChecksSaysTheAppDidntAnswer(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "Free space on atlas.")
		// The monitor's own check fires when the app doesn't answer.
		own, err := e.s.Check(bg, mon.CheckID)
		must(t, err)
		own.Summary = "it didn't answer within 60 seconds"
		e.join(own)
		e.problem(mon, "9f2c4a71e0b3d585", "Storage for originals is almost full", "")
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		// The monitor's details stand on its first row; the problem's row says outOfDate too.
		var withDetails, problemRow object
		for _, r := range rows {
			if r["monitor"] != nil {
				withDetails = r
			}
			if r["appReport"] != nil {
				problemRow = r
			}
		}
		if withDetails == nil || problemRow == nil {
			t.Fatalf("rows: %v", rows)
		}
		view := withDetails["monitor"].(object)
		// The name of the request, and that the problems may be out of date. No address, no secret.
		if view["request"] != "library-health" {
			t.Errorf("request: %v", view["request"])
		}
		if view["outOfDate"] != true {
			t.Errorf("outOfDate: %v", view)
		}
		// The problem's own row says so too, without the monitor's details.
		report := problemRow["appReport"].(object)
		if report["outOfDate"] != true {
			t.Errorf("outOfDate on the problem's appReport: %v", report)
		}
		out := e.call(e.agent(), "get_checks", ``, domain.CallSucceeded)
		if strings.Contains(out.Output, "https://") || strings.Contains(out.Output, "http://") {
			t.Errorf("an address got into the answer:\n%s", out.Output)
		}
	})
}

// While nobody can look at the app report, its problems may be out of date even though the
// monitor's own check doesn't fire: the runner is away, say.
func TestGetChecksSaysNobodyCanLookSoMayBeOutOfDate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "Free space on atlas.")
		now := e.clk.Now()
		e.exec(`UPDATE monitors SET unchecked_since = ? WHERE id = ?`, now.UnixMilli(), mon.ID)
		e.problem(mon, "9f2c4a71e0b3d585", "Storage for originals is almost full", "")
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		var withDetails, problemRow object
		for _, r := range rows {
			if r["monitor"] != nil {
				withDetails = r
			}
			if r["appReport"] != nil {
				problemRow = r
			}
		}
		if withDetails == nil || problemRow == nil {
			t.Fatalf("rows: %v", rows)
		}
		view := withDetails["monitor"].(object)
		if view["outOfDate"] != true {
			t.Errorf("outOfDate while nobody can look: %v", view)
		}
		report := problemRow["appReport"].(object)
		if report["outOfDate"] != true {
			t.Errorf("outOfDate on the problem's appReport while nobody can look: %v", report)
		}
	})
}

// What an answer left out is Firstline's count, not the app's own words.
func TestGetChecksSaysFirstlineCountedTheRest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "")
		e.problem(mon, domain.MoreKey, "3 more problems than the 50 shown", "")
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		var problemRow object
		for _, r := range rows {
			if r["appReport"] != nil {
				problemRow = r
			}
		}
		if problemRow == nil {
			t.Fatalf("rows: %v", rows)
		}
		report := problemRow["appReport"].(object)
		wants(t, report["sentence"].(string), "Firstline counted this: the app report Library health listed more problems than it keeps.")
	})
}

func TestGetChecksListsProblemsTwentyAtMost(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "")
		own, err := e.s.Check(bg, mon.CheckID)
		must(t, err)
		e.join(own)
		for i := 1; i <= 25; i++ {
			k := fmt.Sprintf("%016x", i)
			c := domain.Check{ID: id.New("chk"), SourceID: domain.BuiltinSourceID, ExternalKey: mon.ProblemKey(k),
				Name: mon.ProblemName("Problem " + k), Summary: "Problem " + k, ReportedImpact: domain.ImpactDegraded, Configured: true,
				State: domain.CheckFiring, StateSince: e.clk.Now(), LastSeenAt: e.clk.Now()}
			must(t, e.s.CreateCheck(bg, &c))
			must(t, e.s.PutAppProblem(bg, mon.ID, domain.AppProblem{Key: k, CheckID: &c.ID, Text: "Problem " + k,
				FirstSeenAt: e.clk.Now(), LastSeenAt: e.clk.Now(), Seen: 2}))
		}
		// One problem that's over isn't listed as there now.
		over := domain.Check{ID: id.New("chk"), SourceID: domain.BuiltinSourceID, ExternalKey: mon.ProblemKey("ffffffffffffffff"),
			Name: "Gone", Summary: "Gone", Configured: true}
		must(t, e.s.CreateCheck(bg, &over))
		end := e.clk.Now()
		must(t, e.s.PutAppProblem(bg, mon.ID, domain.AppProblem{Key: "ffffffffffffffff", CheckID: &over.ID, Text: "Gone",
			FirstSeenAt: e.clk.Now(), LastSeenAt: e.clk.Now(), OverSince: &end, Seen: 1}))
		// One muted problem isn't listed either: muting is how the owner says "leave it".
		muted := domain.Check{ID: id.New("chk"), SourceID: domain.BuiltinSourceID, ExternalKey: mon.ProblemKey("eeeeeeeeeeeeeeee"),
			Name: "Muted", Summary: "Muted", ReportedImpact: domain.ImpactDegraded, Configured: true, Muted: true,
			State: domain.CheckFiring, StateSince: e.clk.Now(), LastSeenAt: e.clk.Now()}
		must(t, e.s.CreateCheck(bg, &muted))
		must(t, e.s.PutAppProblem(bg, mon.ID, domain.AppProblem{Key: "eeeeeeeeeeeeeeee", CheckID: &muted.ID, Text: "Muted",
			FirstSeenAt: e.clk.Now(), LastSeenAt: e.clk.Now(), Seen: 2}))
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		row := rowNamed(t, rows, "Library health")
		view := row["monitor"].(object)
		problems, ok := view["problems"].([]any)
		if !ok {
			t.Fatalf("no problems in %v", view)
		}
		if len(problems) != 20 {
			t.Errorf("got %d problems, want 20 at most", len(problems))
		}
		for _, p := range problems {
			if p.(object)["text"] == "Gone" {
				t.Errorf("an over problem is listed as there now: %v", p)
			}
			if p.(object)["text"] == "Muted" {
				t.Errorf("a muted problem is listed as there now: %v", p)
			}
		}
	})
}

// With 50 problems, each with a link, and a note of 2,000 characters, the answer is still
// valid JSON with all 50 checks: the monitor's details stand once, not on every row.
func TestGetChecksStaysReadableWithManyProblems(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", strings.Repeat("Free space on atlas. ", 100))
		for i := 1; i <= 50; i++ {
			k := fmt.Sprintf("%016x", i)
			e.problem(mon, k, "Problem "+k+" with a longer text to take up room", "https://wiki.example.org/problem/"+k)
		}
		// The answer must be valid JSON: read fails when it isn't.
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		if len(rows) != 50 {
			t.Fatalf("got %d rows, want 50", len(rows))
		}
		// The monitor's details stand on one row only; the others name it.
		withDetails := 0
		for _, r := range rows {
			if r["monitor"] != nil {
				withDetails++
			} else if r["monitorDetailsOn"] == nil {
				t.Errorf("a row has neither monitor nor monitorDetailsOn: %v", r)
			}
			if r["appReport"] == nil {
				t.Errorf("a problem's row has no appReport: %v", r)
			}
		}
		if withDetails != 1 {
			t.Errorf("the monitor's details stand on %d rows, want 1", withDetails)
		}
	})
}

// The same stands on a problem's check: while the app doesn't answer, what it said may be out of date.
func TestGetChecksSaysAProblemMayBeOutOfDate(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "Free space on atlas.")
		own, err := e.s.Check(bg, mon.CheckID)
		must(t, err)
		e.join(own)
		e.problem(mon, "9f2c4a71e0b3d585", "Storage for originals is almost full", "")
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		row := rowNamed(t, rows, "Library health – Storage for originals is almost full")
		// The problem's own appReport says so, whether or not its row has the monitor's details.
		report, ok := row["appReport"].(object)
		if !ok {
			t.Fatalf("no appReport in %v", row)
		}
		if report["outOfDate"] != true {
			t.Errorf("outOfDate on the problem's appReport: %v", report)
		}
	})
}

// While the app answers, nothing is out of date.
func TestGetChecksSaysNothingOutOfDateWhenTheAppAnswers(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		mon := e.appMonitor("Library health", "library-health", "Free space on atlas.")
		e.problem(mon, "9f2c4a71e0b3d585", "Storage for originals is almost full", "")
		rows := read[[]object](e, e.agent(), "get_checks", ``)
		row := rowNamed(t, rows, "Library health – Storage for originals is almost full")
		report, ok := row["appReport"].(object)
		if !ok {
			t.Fatalf("no appReport in %v", row)
		}
		if report["outOfDate"] == true {
			t.Errorf("outOfDate while the app answers: %v", report)
		}
	})
}
