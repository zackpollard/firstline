package monitor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// aTry is a monitor as the console's try sends it: an app report, with or without a name.
func aTry(name string) domain.Monitor {
	return domain.Monitor{
		Name: name, Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: 30,
		Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}}},
	}
}

// Trying a monitor before it's saved asks once, answers what came of it, and stores nothing.
func TestTryAsksOnceAndStoresNothing(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		apps.sayBody([]byte(`[{"id":"1","message":"Disk full"}]`))
		before, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)

		// No name: somebody tries before they think of one.
		answer, err := s.Try(ctx, domain.UserActor("ada"), aTry(""))
		must(t, err)
		if answer.NotAsked != "" || answer.Problem != "" {
			t.Fatalf("answer: %+v", answer)
		}
		if answer.Report == nil || len(answer.Report.Problems) != 1 || answer.Report.Problems[0].Text != "Disk full" || answer.Report.Entries != 1 {
			t.Fatalf("report: %+v", answer.Report)
		}
		if appsOf(s).calls != 1 {
			t.Errorf("asked %d times, want once", appsOf(s).calls)
		}

		// The try is in the audit log by who tried.
		entries, err := db.Audit(ctx, 0, 100)
		must(t, err)
		var tried []domain.AuditEntry
		for _, e := range entries {
			if e.Action == "monitor.try" {
				tried = append(tried, e)
			}
		}
		if len(tried) != 1 || tried[0].Actor != domain.UserActor("ada") || tried[0].ObjectKind != "monitor" {
			t.Errorf("audit: %+v", entries)
		}

		// Nothing is stored: no monitor, no check, and with no monitor no problem or run.
		monitors, err := db.Monitors(ctx)
		must(t, err)
		if len(monitors) != 0 {
			t.Errorf("a monitor was stored: %+v", monitors)
		}
		after, err := db.Checks(ctx, store.CheckFilter{})
		must(t, err)
		if len(after) != len(before) {
			t.Errorf("checks went from %d to %d", len(before), len(after))
		}
	})
}

// Only an app report can be tried; any other kind is refused for kind.
func TestTryRefusesOtherKinds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		for _, kind := range []domain.MonitorKind{domain.MonitorHTTP, domain.MonitorHeartbeat, ""} {
			m := aTry("Web")
			m.Kind = kind
			_, err := s.Try(t.Context(), domain.UserActor("ada"), m)
			var invalid *domain.InvalidError
			if !errors.As(err, &invalid) || invalid.Field != "kind" || invalid.Message != "only an app report can be tried before it's saved" {
				t.Errorf("kind %q: got %v", kind, err)
			}
		}
		if appsOf(s).calls != 0 {
			t.Errorf("a refused kind was asked %d times", appsOf(s).calls)
		}
	})
}

// The settings are checked as when saving, on the same fields, but a name isn't needed.
func TestTryChecksSettingsAsSaving(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		for _, tc := range []struct {
			name  string
			edit  func(*domain.Monitor)
			field string
		}{
			{"request named badly", func(m *domain.Monitor) { m.Config.Request = "Bad Request" }, "config.request"},
			{"no read rules", func(m *domain.Monitor) { m.Config.Read = nil }, "config.read.text"},
			{"interval under five minutes", func(m *domain.Monitor) { m.IntervalSeconds = 60 }, "intervalSeconds"},
			{"timeout over 300", func(m *domain.Monitor) { m.TimeoutSeconds = 301 }, "timeoutSeconds"},
			{"help too long", func(m *domain.Monitor) { m.Config.Help = strings.Repeat("x", 2001) }, "config.help"},
			{"a runner, which the request names", func(m *domain.Monitor) { m.RunnerID = new(string) }, "runnerId"},
		} {
			m := aTry("")
			tc.edit(&m)
			_, err := s.Try(t.Context(), domain.UserActor("ada"), m)
			var invalid *domain.InvalidError
			if !errors.As(err, &invalid) || invalid.Field != tc.field {
				t.Errorf("%s: got %v, want an invalid %s", tc.name, err, tc.field)
			}
		}
		if appsOf(s).calls != 0 {
			t.Errorf("refused settings were asked %d times", appsOf(s).calls)
		}
	})
}

// The request the settings name is checked as when saving, Usable included.
func TestTryChecksTheRequestIsUsable(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		apps := appsOf(s)
		apps.usable = domain.Invalid("config.request", "there's no request called status")
		_, err := s.Try(t.Context(), domain.UserActor("ada"), aTry(""))
		var invalid *domain.InvalidError
		if !errors.As(err, &invalid) || invalid.Field != "config.request" {
			t.Errorf("got %v", err)
		}
		if apps.calls != 0 {
			t.Errorf("an unusable request was asked %d times", apps.calls)
		}
	})
}

// What the ask gave — nobody could ask, or the app gave no answer to read — is an answer,
// not an error.
func TestTryAnswersWhatTheAskGave(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		apps := appsOf(s)
		apps.say(core.AppAnswer{NotAsked: "the runner web-1 is offline"})
		answer, err := s.Try(t.Context(), domain.UserActor("ada"), aTry(""))
		must(t, err)
		if answer.NotAsked != "the runner web-1 is offline" || answer.Problem != "" || answer.Report != nil {
			t.Errorf("answer: %+v", answer)
		}
		apps.say(core.AppAnswer{Problem: "it answered HTTP 401", LatencyMS: 42})
		answer, err = s.Try(t.Context(), domain.UserActor("ada"), aTry(""))
		must(t, err)
		if answer.Problem != "it answered HTTP 401" || answer.LatencyMS != 42 || answer.NotAsked != "" || answer.Report != nil {
			t.Errorf("answer: %+v", answer)
		}
	})
}

// slowTryApps holds every ask until its context ends, as an app that never answers does,
// and gives back the caller's own error, as the real service does.
type slowTryApps struct{ asked atomic.Int32 }

func (f *slowTryApps) Ask(ctx context.Context, m domain.Monitor) (core.AppAnswer, error) {
	return f.TryAsk(ctx, domain.System, "", m)
}

func (f *slowTryApps) TryAsk(ctx context.Context, _ domain.Actor, _ string, _ domain.Monitor) (core.AppAnswer, error) {
	f.asked.Add(1)
	<-ctx.Done()
	return core.AppAnswer{}, ctx.Err()
}

func (f *slowTryApps) Usable(context.Context, domain.Monitor) error { return nil }

// The try waits for 50 seconds at most, whatever timeoutSeconds says. An app that had less
// time than its own setting because of that says so, with the real number.
func TestTryWaitsAtMostItsLimit(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		s.Apps = &slowTryApps{}
		s.TryWait = time.Second // a test doesn't wait out a minute

		m := aTry("")
		m.TimeoutSeconds = 300
		start := time.Now()
		answer, err := s.Try(t.Context(), domain.UserActor("ada"), m)
		must(t, err)
		if answer.Problem != "it didn't answer within 1 seconds. Once it's saved, it has 300" {
			t.Errorf("problem: %q", answer.Problem)
		}
		if answer.LatencyMS != 1000 || answer.Report != nil || answer.NotAsked != "" {
			t.Errorf("answer: %+v", answer)
		}
		if waited := time.Since(start); waited > 5*time.Second {
			t.Errorf("waited %s", waited)
		}

		// Within its own setting, the app keeps its whole time and no note is added.
		m.TimeoutSeconds = 1
		answer, err = s.Try(t.Context(), domain.UserActor("ada"), m)
		must(t, err)
		if answer.Problem != "it didn't answer within 1 seconds" {
			t.Errorf("problem: %q", answer.Problem)
		}
	})
}

// timedApps notes how long an app was given, and says it took too long.
type timedApps struct {
	core.AppReports
	given int64
}

func (f *timedApps) Usable(context.Context, domain.Monitor) error { return nil }

func (f *timedApps) TryAsk(_ context.Context, _ domain.Actor, _ string, m domain.Monitor) (core.AppAnswer, error) {
	f.given = m.TimeoutSeconds
	return core.AppAnswer{Problem: fmt.Sprintf("it didn't answer within %d seconds", m.TimeoutSeconds)}, nil
}

// A runner goes on asking when nobody waits any more, so a try never gives an app longer than
// it waits itself. The words are the same whoever notices first.
func TestTryGivesTheAppNoLongerThanItWaits(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		apps := &timedApps{}
		s.Apps = apps
		for _, c := range []struct {
			setting, given int64
			problem        string
		}{
			{300, 50, "it didn't answer within 50 seconds. Once it's saved, it has 300"},
			{60, 50, "it didn't answer within 50 seconds. Once it's saved, it has 60"},
			{20, 20, "it didn't answer within 20 seconds"},
		} {
			m := aTry("")
			m.TimeoutSeconds = c.setting
			answer, err := s.Try(t.Context(), domain.UserActor("ada"), m)
			must(t, err)
			if apps.given != c.given || answer.Problem != c.problem {
				t.Errorf("set to %d: given %d, %q", c.setting, apps.given, answer.Problem)
			}
		}
	})
}

// When the browser goes away, the ask is given up: the try ends with the caller's own error.
func TestTryBrowserGoesAway(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		s.Apps = &slowTryApps{}
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()
		_, err := s.Try(ctx, domain.UserActor("ada"), aTry(""))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got %v, want the caller's own cancel", err)
		}
	})
}

// A second try of the same request is refused while the first runs, and so are more than two
// in all. Four tries through one runner used to hold all its slots for a minute.
func TestTryRefusesASecondTryOfTheSameRequest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		s.Apps = &slowTryApps{}
		s.TryWait = 5 * time.Second
		m := aTry("")
		// The first try holds the request.
		done := make(chan error, 1)
		go func() { _, err := s.Try(t.Context(), domain.UserActor("ada"), m); done <- err }()
		time.Sleep(100 * time.Millisecond)
		// A second try of the same request is refused.
		_, err := s.Try(t.Context(), domain.UserActor("ada"), m)
		var conflict *domain.ConflictError
		if !errors.As(err, &conflict) || conflict.Message != "This request is being tried already. Wait for its answer." {
			t.Errorf("got %v, want a conflict", err)
		}
		// A different request can be tried.
		other := aTry("")
		other.Config.Request = "other"
		go func() { _, err := s.Try(t.Context(), domain.UserActor("ada"), other); done <- err }()
		time.Sleep(100 * time.Millisecond)
		// A third try in all is refused.
		third := aTry("")
		third.Config.Request = "third"
		_, err = s.Try(t.Context(), domain.UserActor("ada"), third)
		if !errors.As(err, &conflict) || conflict.Message != "Two tries are running already. Wait for one of them." {
			t.Errorf("got %v, want a conflict", err)
		}
		<-done
		<-done
		// Once they're done, a new try goes through.
		s.Apps = new(fakeApps)
		appsOf(s).sayBody([]byte(`[{"id":"1","message":"Disk full"}]`))
		answer, err := s.Try(t.Context(), domain.UserActor("ada"), m)
		must(t, err)
		if answer.Report == nil {
			t.Errorf("after the tries ended: %+v", answer)
		}
	})
}

// The audit entry names the request the try sent, like trying a request does.
func TestTryAuditNamesTheRequest(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		appsOf(s).sayBody([]byte(`[{"id":"1","message":"Disk full"}]`))
		_, err := s.Try(t.Context(), domain.UserActor("ada"), aTry(""))
		must(t, err)
		entries, err := db.Audit(t.Context(), 0, 100)
		must(t, err)
		for _, e := range entries {
			if e.Action == "monitor.try" {
				var data map[string]string
				must(t, json.Unmarshal(e.Data, &data))
				if data["request"] != "status" {
					t.Errorf("audit data: %s", e.Data)
				}
				return
			}
		}
		t.Error("no monitor.try entry")
	})
}
