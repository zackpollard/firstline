package paging

import (
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

// appMonitor stores an app monitor with its own check, a request name and help.
func (f *fixture) appMonitor(name, request, help string) domain.Monitor {
	f.t.Helper()
	must(f.t, f.db.EnsureBuiltinSource(f.ctx))
	mon := domain.Monitor{ID: id.New("mon"), Kind: domain.MonitorApp, Name: name, Enabled: true,
		IntervalSeconds: 600, FailuresToFire: 2, NextRunAt: f.clk.Now(),
		Config: domain.MonitorConfig{Request: request, Help: help}}
	own := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: mon.ID, Name: name, Configured: true}
	must(f.t, f.db.CreateCheck(f.ctx, &own))
	mon.CheckID = own.ID
	must(f.t, f.db.CreateMonitor(f.ctx, mon, nil))
	return mon
}

// problem stores a problem's row and puts its firing check on the incident.
func (f *fixture) problem(mon domain.Monitor, key, text, link string) domain.Check {
	f.t.Helper()
	c := domain.Check{ID: id.New("chk"), SourceID: domain.BuiltinSourceID, ExternalKey: mon.ProblemKey(key),
		Name: mon.ProblemName(text), Summary: text, ReportedImpact: domain.ImpactDegraded, Labels: mon.ProblemLabels(), Configured: true,
		State: domain.CheckFiring, StateSince: f.clk.Now(), LastSeenAt: f.clk.Now()}
	must(f.t, f.db.CreateCheck(f.ctx, &c))
	must(f.t, f.db.PutAppProblem(f.ctx, mon.ID, domain.AppProblem{Key: key, CheckID: &c.ID, Text: text, Link: link,
		FirstSeenAt: f.clk.Now(), LastSeenAt: f.clk.Now(), Seen: 2}))
	must(f.t, f.db.LinkCheck(f.ctx, c.ID, f.i.ID))
	must(f.t, f.db.JoinIncidentCheck(f.ctx, f.i.ID, c.ID))
	return c
}

func TestPageSaysWhatAnAppReported(t *testing.T) {
	each(t, func(f *fixture) {
		mon := f.appMonitor("Library health", "library-health", "Free space on atlas, or move the originals to the pool.")
		f.problem(mon, "9f2c4a71e0b3d585", "Storage for originals is almost full", "https://wiki.example.org/storage")
		f.problem(mon, "b7e19c04d2a8f653", "The map tiles can't be reached", "")
		p := f.request(false)
		body := p.Body
		for _, want := range []string{
			"What's wrong, as the app report Library health says:",
			"• Storage for originals is almost full",
			"• The map tiles can't be reached",
			"What to do: Free space on atlas, or move the originals to the pool.",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%q isn't in the page:\n%s", want, body)
			}
		}
		// Several problems of one monitor have the help once, and no link from the app gets in.
		if n := strings.Count(body, "What to do: "); n != 1 {
			t.Errorf("the help appears %d times, want once:\n%s", n, body)
		}
		if strings.Contains(body, "wiki.example.org") {
			t.Errorf("a link from the app got into the page:\n%s", body)
		}
	})
}

func TestPageCutsTheHelpAtAWord(t *testing.T) {
	each(t, func(f *fixture) {
		// Words of ten characters, so the 300th character falls inside a word.
		help := strings.Repeat("aaaaaaaaaa ", 40)
		mon := f.appMonitor("Library health", "library-health", help)
		f.problem(mon, "9f2c4a71e0b3d585", "Storage full", "")
		p := f.request(false)
		want := "What to do: " + strings.TrimSuffix(strings.Repeat("aaaaaaaaaa ", 27), " ") + "..."
		if !strings.Contains(p.Body, want) {
			t.Errorf("want %q in:\n%s", want, p.Body)
		}
		if strings.Contains(p.Body, strings.Repeat("aaaaaaaaaa ", 28)) {
			t.Errorf("the help wasn't cut:\n%s", p.Body)
		}
	})
}

func TestPageSaysNothingWithoutAFiringProblem(t *testing.T) {
	each(t, func(f *fixture) {
		mon := f.appMonitor("Library health", "library-health", "Free space on atlas.")
		// A problem that's over puts no check on the incident.
		c := f.problem(mon, "9f2c4a71e0b3d585", "Storage full", "")
		end := f.clk.Now()
		must(f.t, f.db.PutAppProblem(f.ctx, mon.ID, domain.AppProblem{Key: "9f2c4a71e0b3d585", CheckID: &c.ID, Text: "Storage full",
			FirstSeenAt: f.clk.Now(), LastSeenAt: f.clk.Now(), OverSince: &end, Seen: 1}))
		c.State, c.StateSince = domain.CheckOK, f.clk.Now()
		must(f.t, f.db.ObserveCheck(f.ctx, &c))
		p := f.request(false)
		if strings.Contains(p.Body, "What's wrong") || strings.Contains(p.Body, "What to do: ") {
			t.Errorf("nothing is firing, so nothing is said:\n%s", p.Body)
		}
	})
}

func TestPagePutsTheNotesAtTheEnd(t *testing.T) {
	each(t, func(f *fixture) {
		health := f.appMonitor("Library health", "library-health", "Free space on atlas.")
		mail := f.appMonitor("Mail sign-ins", "mail-sign-ins", "Sign in at the provider.")
		f.problem(health, "9f2c4a71e0b3d585", "Storage full", "")
		f.problem(mail, "b7e19c04d2a8f653", "Sign-in failed", "")
		p := f.request(false)
		body := p.Body
		// Every report with its problems first, then the notes, each naming its report.
		report1 := strings.Index(body, "What's wrong, as the app report Library health says:")
		report2 := strings.Index(body, "What's wrong, as the app report Mail sign-ins says:")
		note1 := strings.Index(body, "What to do about Library health – Free space on atlas.")
		note2 := strings.Index(body, "What to do about Mail sign-ins – Sign in at the provider.")
		if report1 < 0 || report2 < 0 || note1 < 0 || note2 < 0 {
			t.Fatalf("a report or a note is missing:\n%s", body)
		}
		if report1 >= report2 || report2 >= note1 || note1 >= note2 {
			t.Errorf("the notes don't stand at the end, after every report:\n%s", body)
		}
		if !strings.HasSuffix(body, "What to do about Mail sign-ins – Sign in at the provider.") {
			t.Errorf("the body doesn't end with the last note:\n%s", body)
		}
	})
}

func TestPageMasksTheNoteBeforeCutting(t *testing.T) {
	each(t, func(f *fixture) {
		// A secret that the cut would leave half-recognised is masked whole first.
		mon := f.appMonitor("Library health", "library-health", strings.Repeat("a", 280)+" password=planted-secret-123")
		f.problem(mon, "9f2c4a71e0b3d585", "Storage full", "")
		p := f.request(false)
		if strings.Contains(p.Body, "planted") {
			t.Errorf("a secret got into the page:\n%s", p.Body)
		}
		if !strings.Contains(p.Body, "password=[redacted]") {
			t.Errorf("the note wasn't masked before the cut:\n%s", p.Body)
		}
	})
}

// A page held until the morning tells what's true when it goes out, not what was true when
// it was raised: a problem that ended at night is gone, and the one that began is there.
func TestAHeldPageTellsWhatIsTrueWhenItGoesOut(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		// It's night: Ada's day ended at 18:00, and the page is held until nine.
		f.clk.Set(instant(t, "2026-12-20T20:00:00Z"))
		f.u.Hours = []domain.HoursWindow{{Days: []int{0, 1, 2, 3, 4}, Start: "09:00", End: "18:00"}}
		must(t, f.db.PutUser(f.ctx, &f.u))
		f.email(f.u)
		f.policy(1, f.u)
		mon := f.appMonitor("Library health", "library-health", "Free space on atlas.")
		ending := f.problem(mon, "9f2c4a71e0b3d585", "Storage is almost full", "")
		f.request(false)
		f.tick()
		if q := f.latest(); q.Status != domain.PageHeld {
			t.Fatalf("the page isn't held: %+v", q)
		}
		// During the night, one problem ends and another begins.
		end := f.clk.Now()
		must(t, f.db.PutAppProblem(f.ctx, mon.ID, domain.AppProblem{Key: "9f2c4a71e0b3d585", CheckID: &ending.ID, Text: "Storage is almost full",
			FirstSeenAt: f.clk.Now(), LastSeenAt: f.clk.Now(), OverSince: &end, Seen: 2}))
		ending.State, ending.StateSince = domain.CheckOK, f.clk.Now()
		must(t, f.db.ObserveCheck(f.ctx, &ending))
		f.problem(mon, "b7e19c04d2a8f653", "The session expired", "")
		// In the morning the page goes out with what's true now.
		f.clk.Set(instant(t, "2026-12-21T09:00:00Z"))
		f.restart()
		f.tick()
		if f.out.count() != 1 {
			t.Fatalf("sent %d mails, want 1", f.out.count())
		}
		body := f.out.mail[0].Text
		if strings.Contains(body, "Storage is almost full") {
			t.Errorf("a problem that ended is still in the page:\n%s", body)
		}
		if !strings.Contains(body, "The session expired") {
			t.Errorf("the problem that began isn't in the page:\n%s", body)
		}
	})
}

// The next step of an escalation tells what's true when it goes out too.
func TestTheNextStepTellsWhatIsTrueWhenItGoesOut(t *testing.T) {
	each(t, func(f *fixture) {
		t := f.t
		b := f.user("Grace", domain.RoleResponder)
		f.email(f.u)
		f.email(b)
		p := f.policy(1, f.u, b)
		p.Steps[0].WaitMinutes = 5
		must(t, f.db.PutEscalationPolicy(f.ctx, &p))
		mon := f.appMonitor("Library health", "library-health", "Free space on atlas.")
		ending := f.problem(mon, "9f2c4a71e0b3d585", "Storage is almost full", "")
		f.request(false)
		f.tick()
		if f.out.count() != 1 || f.out.mail[0].To != f.u.Email {
			t.Fatalf("the first step went to %v", f.out.mail)
		}
		// Before the second step, the first problem ends and another begins.
		end := f.clk.Now()
		must(t, f.db.PutAppProblem(f.ctx, mon.ID, domain.AppProblem{Key: "9f2c4a71e0b3d585", CheckID: &ending.ID, Text: "Storage is almost full",
			FirstSeenAt: f.clk.Now(), LastSeenAt: f.clk.Now(), OverSince: &end, Seen: 2}))
		ending.State, ending.StateSince = domain.CheckOK, f.clk.Now()
		must(t, f.db.ObserveCheck(f.ctx, &ending))
		f.problem(mon, "b7e19c04d2a8f653", "The session expired", "")
		f.clk.Advance(5 * time.Minute)
		f.tick()
		if f.out.count() != 2 || f.out.mail[1].To != b.Email {
			t.Fatalf("the second step went to %v", f.out.mail)
		}
		body := f.out.mail[1].Text
		if strings.Contains(body, "Storage is almost full") {
			t.Errorf("a problem that ended is still in the second step:\n%s", body)
		}
		if !strings.Contains(body, "The session expired") {
			t.Errorf("the problem that began isn't in the second step:\n%s", body)
		}
	})
}
