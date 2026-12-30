package monitor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/appreport"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/vault"
)

// fakeApps answers Ask with what a test queued, and says nobody could ask when nothing is queued.
// A queued body is read with the rules of the monitor it's asked for, as the real service does.
type fakeApps struct {
	mu      sync.Mutex
	clk     *clock.Fake
	slow    time.Duration
	answers []core.AppAnswer
	bodies  [][]byte
	err     error
	usable  error
	hook    func()
	calls   int
}

func (f *fakeApps) Ask(_ context.Context, m domain.Monitor) (core.AppAnswer, error) {
	f.mu.Lock()
	f.calls++
	err, slow, clk, hook := f.err, f.slow, f.clk, f.hook
	answer := core.AppAnswer{NotAsked: "App reports can't be asked yet"}
	if len(f.answers) > 0 {
		answer, f.answers = f.answers[0], f.answers[1:]
	} else if len(f.bodies) > 0 {
		body := f.bodies[0]
		f.bodies = f.bodies[1:]
		var rules appreport.Rules
		if m.Config.Read != nil {
			rules = appreport.Rules(*m.Config.Read)
		}
		report, readErr := appreport.Read(body, rules, nil)
		if readErr != nil {
			answer = core.AppAnswer{Problem: "its answer can't be read: " + readErr.Error()}
		} else {
			answer = core.AppAnswer{Report: &report, LatencyMS: slow.Milliseconds()}
		}
	}
	f.mu.Unlock()
	if clk != nil {
		clk.Advance(slow) // the app takes its time over the answer
	}
	if hook != nil {
		hook() // something happens while the app is being asked
	}
	return answer, err
}

func (f *fakeApps) Usable(context.Context, domain.Monitor) error { return f.usable }

// TryAsk answers as Ask does, and gives the caller's own error back when its context has
// ended, as the real service does.
func (f *fakeApps) TryAsk(ctx context.Context, _ domain.Actor, _ string, m domain.Monitor) (core.AppAnswer, error) {
	answer, err := f.Ask(ctx, m)
	if err == nil {
		return answer, nil
	}
	if ctx.Err() != nil {
		return core.AppAnswer{}, ctx.Err()
	}
	return core.AppAnswer{NotAsked: err.Error()}, nil
}

func (f *fakeApps) say(answer core.AppAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers = append(f.answers, answer)
}

// sayBody queues an answer body, which the fake reads with the rules of the monitor it's asked for.
func (f *fakeApps) sayBody(body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies = append(f.bodies, body)
}

func appsOf(s *Service) *fakeApps { return s.Apps.(*fakeApps) }

// anApp creates an app monitor that reads problems out of entries with an id and a message.
func anApp(t *testing.T, s *Service, name string, interval int64) domain.Monitor {
	t.Helper()
	m, _ := add(t, s, domain.Monitor{
		Name: name, Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: interval, FailuresToFire: 1,
		Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}}},
	})
	return m
}

// An app monitor is scheduled and checked like any other probe: a refusal or an unreadable answer
// fails its own check, and what nobody could ask says so without knowing anything.
func TestAnAppReportIsChecked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)

		// It comes due like any other monitor.
		due, _, err := db.ScheduledMonitors(ctx, clk.Now())
		must(t, err)
		if len(due) != 1 || due[0].ID != m.ID {
			t.Fatalf("due: %+v", due)
		}

		// "Check now" asks the app, and a refusal fails the monitor's own check.
		apps.say(core.AppAnswer{Problem: "the app refused", LatencyMS: 12})
		began := clk.Now()
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		got := reload(t, db, m)
		if got.LastError != "the app refused" || got.Failures != 1 || got.LastLatencyMS == nil || *got.LastLatencyMS != 12 {
			t.Fatalf("got %+v", got)
		}
		if got.LastRunAt == nil || !got.LastRunAt.Equal(began) {
			t.Fatalf("last run at %v, began %s", got.LastRunAt, began)
		}
		checkState(t, db, got.CheckID, domain.CheckFiring)

		// The next look is a whole interval after this one began, and the failure doesn't make it sooner.
		if want := began.Add(time.Hour); !got.NextRunAt.Equal(want) {
			t.Fatalf("next run at %s, want %s", got.NextRunAt, want)
		}

		// A slow answer still leaves the next look a whole interval after the look began, not after it ended.
		apps.clk, apps.slow = clk, 30*time.Second
		apps.sayBody([]byte(`[{"id":"1","message":"Disk full"}]`))
		began = clk.Now()
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		got = reload(t, db, m)
		if got.LastError != "" || got.Failures != 0 {
			t.Fatalf("a readable answer isn't a failure: %+v", got)
		}
		checkState(t, db, got.CheckID, domain.CheckOK)
		if want := began.Add(time.Hour); !got.NextRunAt.Equal(want) {
			t.Fatalf("next run at %s, want %s (the look ended 30s later)", got.NextRunAt, want)
		}
		apps.slow = 0

		// What nobody could ask is like any other unchecked look: it says so, and looks again soon.
		apps.say(core.AppAnswer{NotAsked: "the runner is away"})
		began = clk.Now()
		before := reload(t, db, m)
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		got = reload(t, db, m)
		if got.LastError != "the runner is away" || got.UncheckedSince == nil {
			t.Fatalf("got %+v", got)
		}
		if got.LastRunAt == nil || before.LastRunAt == nil || !got.LastRunAt.Equal(*before.LastRunAt) {
			t.Fatalf("a look that reached nothing doesn't move last run: %v, was %v", got.LastRunAt, before.LastRunAt)
		}
		checkState(t, db, got.CheckID, domain.CheckUnknown)
		c, err := db.Check(ctx, got.CheckID)
		must(t, err)
		if c.Summary != "the runner is away" {
			t.Fatalf("got summary %q", c.Summary)
		}
		if want := began.Add(2 * time.Minute); !got.NextRunAt.Equal(want) {
			t.Fatalf("next run at %s, want %s", got.NextRunAt, want)
		}

		// An answer that can't be read fails the check with what reading it said.
		apps.sayBody([]byte(`not json`))
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		got = reload(t, db, m)
		if got.LastError != "its answer can't be read: the answer isn't valid json" {
			t.Fatalf("got %q", got.LastError)
		}
		checkState(t, db, got.CheckID, domain.CheckFiring)

		// An error from asking is like one from looking: the run fails, no result is stored, and
		// the claim decides when the next look may happen.
		apps.err = errors.New("the request isn't known")
		was := reload(t, db, m)
		if _, err := s.RunNow(ctx, m.ID); err == nil {
			t.Fatal("no error")
		}
		after := reload(t, db, m)
		if after.LastError != was.LastError || after.Failures != was.Failures || after.LastRunAt == nil || !after.LastRunAt.Equal(*was.LastRunAt) {
			t.Fatalf("got %+v, was %+v", after, was)
		}
		if want := clk.Now().Add(time.Duration(after.TimeoutSeconds)*time.Second + core.AppReportOverhead + commitTime); !after.NextRunAt.Equal(want) {
			t.Fatalf("next run at %s, want the claim at %s", after.NextRunAt, want)
		}
	})
}

// An answer with nothing in it — NotAsked, Problem and Report all empty — is not a good
// look, whoever gave it: the monitor says nobody could look, and stores that instead of
// turning ok.
func TestAnAnswerWithNothingInItIsNotAGoodLook(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.say(core.AppAnswer{})
		runNow(t, s, m.ID)
		got := reload(t, db, m)
		if got.LastError != "the ask gave no answer" || got.UncheckedSince == nil {
			t.Fatalf("got %+v", got)
		}
		if got.LastRunAt != nil {
			t.Errorf("a look that reached nothing moved last run: %v", got.LastRunAt)
		}
		checkState(t, db, got.CheckID, domain.CheckUnknown)
	})
}

// Nobody could ask is NotAsked, never a bare error, and run stores it: askFromServer returned
// SendReport's error before, run stored nothing for an error, and a daily request went out
// again every minute. Through run with the real ask, the monitor says what kept it from
// looking and looks again when it should.
func TestNobodyCouldAskIsNotAskedThroughRun(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		// The real ask, not the fake. The secret's value has a line break, which no HTTP
		// header can carry, so sending the request fails before anything goes out.
		apps := &requests.Service{DB: db, Secrets: vault.New(db, nil, map[string]string{"key": "pencil\ncactus/934"}), Clock: clk, Log: slog.New(slog.DiscardHandler)}
		s.Apps = apps
		old, err := apps.Load(ctx)
		must(t, err)
		next := old.Catalog
		next.Secrets = []requests.RequestSecret{{Name: "key", Hosts: []string{"app.example:8080"}}}
		next.Requests = []requests.Request{{
			Name: "status", Description: "What is wrong", Method: "GET",
			URL: "http://app.example:8080/health", Class: domain.ClassRead,
			Headers: map[string]string{"X-Key": "{{secret.key}}"},
		}}
		if _, err := apps.Save(ctx, domain.System, old, next); err != nil {
			t.Fatal(err)
		}

		m := anApp(t, s, "Backup", 86400)
		began := clk.Now()
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatalf("a bare error from asking, which run stores nothing for: %v", err)
		}
		got := reload(t, db, m)
		if got.UncheckedSince == nil || got.LastError == "" {
			t.Fatalf("nothing was stored: %+v", got)
		}
		if got.LastError != "a secret cannot be sent in an HTTP header" {
			t.Errorf("last error %q", got.LastError)
		}
		if got.LastRunAt != nil {
			t.Errorf("a look that reached nothing moved last run: %v", got.LastRunAt)
		}
		checkState(t, db, got.CheckID, domain.CheckUnknown)
		// The next look comes when it should: not at the next tick, and not only tomorrow.
		if want := began.Add(2 * time.Minute); !got.NextRunAt.Equal(want) {
			t.Errorf("next run at %s, want %s", got.NextRunAt, want)
		}

		// Still nobody could ask at the next look: it says so again and looks again in
		// two minutes, however long the monitor's own interval is.
		clk.Advance(2 * time.Minute)
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		got = reload(t, db, m)
		if got.LastError != "a secret cannot be sent in an HTTP header" || got.UncheckedSince == nil {
			t.Fatalf("got %+v", got)
		}
		if want := clk.Now().Add(2 * time.Minute); !got.NextRunAt.Equal(want) {
			t.Errorf("next run at %s, want %s", got.NextRunAt, want)
		}
		if !got.UncheckedSince.Equal(began) {
			t.Errorf("unchecked since %v, want the first look at %v", got.UncheckedSince, began)
		}
	})
}

// One missed look must not wake anybody: the next look comes within two minutes, so a
// good look that takes 90 seconds clears the count long before five minutes, when
// "Monitors that can't be checked" goes off.
func TestOneMissedLookWakesNobody(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m, _ := add(t, s, domain.Monitor{
			Name: "Backup", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 300, TimeoutSeconds: 60, FailuresToFire: 1,
			Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}}},
		})
		// The first look: nobody could ask. From then on every answer is good and takes
		// 90 seconds over it.
		apps.say(core.AppAnswer{NotAsked: "the runner is away"})
		quiet := func() {
			t.Helper()
			if c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, domain.UncheckedKey); err == nil && c.State == domain.CheckFiring {
				t.Fatalf("at %s one missed look woke somebody: %+v", clk.Now().Format(time.TimeOnly), c)
			}
		}
		for i := 0; i < 10; i++ {
			clk.Advance(time.Minute)
			if i == 1 {
				apps.clk, apps.slow = clk, 90*time.Second
				for range 8 {
					apps.sayBody(body("1:Disk full"))
				}
			}
			tick(t, s)
			waitForWorkers(t, s)
			quiet()
		}
		got := reload(t, db, m)
		if got.UncheckedSince != nil || got.LastError != "" {
			t.Errorf("the good looks didn't clear it: %+v", got)
		}
		if got.LastRunAt == nil {
			t.Errorf("no good look happened: %+v", got)
		}
		// Well past five minutes since the missed look, nobody hears about it.
		quiet()
		list, err := db.Incidents(ctx, store.IncidentFilter{Limit: 100})
		must(t, err)
		for _, inc := range list {
			if inc.Title == "Monitors that can't be checked" {
				t.Errorf("one missed look opened an incident: %+v", inc)
			}
		}
	})
}

// fourSlots imitates a runner with four slots for app reports: an ask that finds all
// four busy at the same moment is refused, as a runner refuses a report that waited so
// long for a slot that less than its whole time is left before its deadline.
type fourSlots struct {
	mu        sync.Mutex
	clk       *clock.Fake
	whole     time.Duration
	busyUntil [4]time.Time
	asked     map[string]int
	refused   map[string]int
}

func (f *fourSlots) Ask(_ context.Context, m domain.Monitor) (core.AppAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now := f.clk.Now()
	free := -1
	for i, until := range f.busyUntil {
		if !until.After(now) {
			free = i
			break
		}
	}
	if free < 0 {
		f.refused[m.Name]++
		return core.AppAnswer{NotAsked: "the host was busy with other calls, or its clock is wrong"}, nil
	}
	f.busyUntil[free] = now.Add(f.whole)
	f.asked[m.Name]++
	return core.AppAnswer{Report: &appreport.Report{}, LatencyMS: 1}, nil
}

func (f *fourSlots) Usable(context.Context, domain.Monitor) error { return nil }

func (f *fourSlots) TryAsk(ctx context.Context, _ domain.Actor, _ string, m domain.Monitor) (core.AppAnswer, error) {
	return f.Ask(ctx, m)
}

// Five reports every five minutes on one runner with four slots must each get a turn:
// the one that finds all four slots busy looks again within two minutes, before the
// others are due, instead of keeping the same place in the order for ever.
func TestFiveReportsOnFourSlotsEachGetATurn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		slots := &fourSlots{clk: clk, whole: time.Minute, asked: map[string]int{}, refused: map[string]int{}}
		s.Apps = slots
		names := make([]string, 5)
		for i := range names {
			names[i] = fmt.Sprintf("App%d", i)
			anApp(t, s, names[i], 300)
		}
		for i := 0; i < 120; i++ { // two hours, a tick a minute
			clk.Advance(time.Minute)
			tick(t, s)
			waitForWorkers(t, s)
		}
		total := 0
		for _, name := range names {
			total += slots.refused[name]
			if n := slots.asked[name]; n < 15 {
				t.Errorf("%s was asked %d times in two hours, want about as often as the others", name, n)
			}
		}
		if total > 2 {
			t.Errorf("%d refusals in two hours; one missed look should cost one retry, not a turn every time", total)
		}
		for name, n := range slots.asked {
			for other, m := range slots.asked {
				if n > m+3 || m > n+3 {
					t.Errorf("%s asked %d times, %s %d times: not about as often", name, n, other, m)
				}
			}
		}
		if c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, domain.UncheckedKey); err == nil && c.State == domain.CheckFiring {
			t.Errorf("the reports that waited woke somebody: %+v", c)
		}
	})
}

// blockingApps holds every ask until the test releases it, and counts them.
type blockingApps struct {
	release chan struct{}
	asked   atomic.Int32
}

func (f *blockingApps) Ask(ctx context.Context, m domain.Monitor) (core.AppAnswer, error) {
	f.asked.Add(1)
	select {
	case <-f.release:
	case <-ctx.Done():
	}
	return core.AppAnswer{Report: &appreport.Report{}}, nil
}

func (f *blockingApps) Usable(context.Context, domain.Monitor) error { return nil }

func (f *blockingApps) TryAsk(ctx context.Context, _ domain.Actor, _ string, m domain.Monitor) (core.AppAnswer, error) {
	return f.Ask(ctx, m)
}

// App reports have slots of their own in the server: 33 slow ones — also ones that only
// wait for a slot on their runner — must not stop a web check.
func TestSlowAppReportsStopNoWebCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		apps := &blockingApps{release: make(chan struct{})}
		s.Apps = apps
		for i := 0; i < 33; i++ {
			anApp(t, s, fmt.Sprintf("App%02d", i), 300)
		}
		// The web monitor is due after the app reports, so it is last in the order.
		clk.Advance(time.Minute)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "ok")
		}))
		defer server.Close()
		web, _ := add(t, s, domain.Monitor{
			Name: "Web", Kind: domain.MonitorHTTP, Enabled: true, IntervalSeconds: 60,
			Config: domain.MonitorConfig{URL: server.URL},
		})
		tick(t, s)
		// The web check must get a slot even while the app reports hold theirs.
		checked := false
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if reload(t, db, web).LastRunAt != nil {
				checked = true
				break
			}
		}
		close(apps.release)
		waitForWorkers(t, s)
		if !checked {
			t.Errorf("the web check waited for the app reports' slots")
		}
		if n := apps.asked.Load(); n != 33 {
			t.Errorf("%d app reports asked, want 33", n)
		}
	})
}

// While an app is asked, nothing asks it a second time: not Check now, not an action in an incident
// and not an edit. What became due meanwhile stays due.
func TestAnAppIsAskedOnceAtATime(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := &blockingApps{release: make(chan struct{})}
		s.Apps = apps
		m := anApp(t, s, "Backup", 3600)
		first := make(chan error, 1)
		go func() {
			_, err := s.RunNow(ctx, m.ID)
			first <- err
		}()
		for deadline := time.Now().Add(5 * time.Second); apps.asked.Load() == 0; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("never asked")
			}
		}
		clk.Advance(time.Second)
		if _, err := s.RunNow(ctx, m.ID); !errors.Is(err, domain.ErrConflict) || !strings.Contains(err.Error(), "already being checked") {
			t.Fatal(err)
		}
		edited := reload(t, db, m)
		edited.Name = "Backups"
		_, err := s.Update(ctx, domain.UserActor("ada"), edited, nil, nil)
		must(t, err)
		tick(t, s)
		time.Sleep(50 * time.Millisecond)
		if n := apps.asked.Load(); n != 1 {
			t.Fatalf("asked %d times at once", n)
		}
		close(apps.release)
		if err := <-first; !errors.Is(err, domain.ErrConflict) {
			t.Fatal("what was asked before the edit counted:", err)
		}
		waitForWorkers(t, s)
		tick(t, s)
		waitForWorkers(t, s)
		if got := reload(t, db, m); apps.asked.Load() != 2 || got.LastRunAt == nil {
			t.Fatalf("asked %d times, and it should have been asked again after the edit: %+v", apps.asked.Load(), got)
		}
	})
}

// The claim of a run outlasts the ask. An app report needs time beside the app's own:
// reading the secrets, the queue and the answer's travel. If the claim ended first, the
// monitor would be due again while its ask was still running, the request would go out
// twice and the first answer would be thrown away as superseded.
func TestTheClaimOutlastsTheAsk(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m, _ := add(t, s, domain.Monitor{
			Name: "Backup", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, TimeoutSeconds: 30, FailuresToFire: 1,
			Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}}},
		})
		// The ask takes the app's whole 30 seconds plus 25 besides it.
		apps.clk, apps.slow = clk, 55*time.Second
		apps.sayBody(body("1:Disk full"))
		began := clk.Now()
		var midAsk domain.Monitor
		var dueMidAsk []domain.Monitor
		apps.hook = func() {
			midAsk = reload(t, db, m)
			dueMidAsk, _, _ = db.ScheduledMonitors(ctx, clk.Now())
		}
		if _, err := s.RunNow(ctx, m.ID); err != nil {
			t.Fatal(err)
		}
		ended := began.Add(55 * time.Second)
		if !midAsk.NextRunAt.After(ended) {
			t.Errorf("the claim ended at %s, before the ask ended at %s", midAsk.NextRunAt, ended)
		}
		for _, d := range dueMidAsk {
			if d.ID == m.ID {
				t.Errorf("the monitor was due again at %s, while its ask was still running", clk.Now())
			}
		}
		// The answer was stored, not thrown away as superseded.
		got := reload(t, db, m)
		if got.LastRunAt == nil || got.LastError != "" {
			t.Errorf("the answer wasn't stored: %+v", got)
		}
	})
}

// body makes an answer with a list of entries, each written "id:message".
func body(entries ...string) []byte {
	var b strings.Builder
	b.WriteByte('[')
	for i, e := range entries {
		if i > 0 {
			b.WriteByte(',')
		}
		id, msg, _ := strings.Cut(e, ":")
		fmt.Fprintf(&b, `{"id":%q,"message":%q}`, id, msg)
	}
	b.WriteByte(']')
	return []byte(b.String())
}

// readKeys reads an answer the way the monitor does, and returns each problem's key by its text.
func readKeys(t *testing.T, answer []byte) map[string]string {
	t.Helper()
	report, err := appreport.Read(answer, appreport.Rules{ID: []string{"id"}, Text: []string{"message"}}, nil)
	must(t, err)
	out := make(map[string]string, len(report.Problems))
	for _, p := range report.Problems {
		out[p.Text] = p.Key
	}
	return out
}

func runNow(t *testing.T, s *Service, id string) {
	t.Helper()
	if _, err := s.RunNow(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

// Each problem an answer names becomes a check of its own, with the key, name, labels and impact
// it should have, and one answer is enough when the interval is an hour or more.
func TestProblemChecksAreMade(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := body("1:Disk full", "2:Cert soon")
		keys := readKeys(t, answer)
		apps.sayBody(answer)
		runNow(t, s, m.ID)

		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 2 {
			t.Fatalf("got %+v", rows)
		}
		for _, p := range rows {
			if p.CheckID == nil || p.Seen != 1 || p.OverSince != nil {
				t.Errorf("row: %+v", p)
				continue
			}
			if len(p.Key) != 16 {
				t.Errorf("key %q is not 16 characters", p.Key)
			}
			c, err := db.Check(ctx, *p.CheckID)
			must(t, err)
			if c.ExternalKey != m.ProblemKey(p.Key) || c.Name != m.Name+domain.NameSeparator+p.Text || c.Summary != p.Text ||
				c.State != domain.CheckFiring || c.ReportedImpact != domain.ImpactDegraded || !c.Configured ||
				c.ComponentID != nil || len(c.Labels) != 1 || c.Labels["monitor"] != m.Name {
				t.Errorf("check: %+v", c)
			}
			if c.ExternalKey != m.ID+":problem:"+keys[p.Text] {
				t.Errorf("external key %q", c.ExternalKey)
			}
		}

		// A long text cuts the name to 120 characters with an ellipsis; the summary keeps the text.
		long := strings.Repeat("x", 200)
		apps.sayBody(body("3:" + long))
		runNow(t, s, m.ID)
		key := readKeys(t, body("3:"+long))[long]
		c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
		must(t, err)
		if utf8.RuneCountInString(c.Name) != 120 || !strings.HasSuffix(c.Name, "…") || c.Name != m.ProblemName(long) {
			t.Errorf("name %q", c.Name)
		}
		if c.Summary != long {
			t.Errorf("summary has %d characters", utf8.RuneCountInString(c.Summary))
		}

		// The summary follows the text when it changes, and the name stays as it was made.
		apps.sayBody(body("3:" + long + " again"))
		runNow(t, s, m.ID)
		c, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
		must(t, err)
		if c.Summary != long+" again" {
			t.Errorf("summary %q", c.Summary)
		}
		if c.Name != m.ProblemName(long) {
			t.Errorf("the name moved: %q", c.Name)
		}
	})
}

// Under an hour a problem counts only in two readable answers in a row; a look that failed or
// didn't happen in between neither counts nor breaks the row, and a whole answer without a
// problem that never counted forgets it.
func TestProblemCountsInTwoAnswersUnderAnHour(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 300)
		answer := body("1:Disk full")
		key := readKeys(t, answer)["Disk full"]

		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID != nil || rows[0].Seen != 1 {
			t.Fatalf("got %+v", rows)
		}
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key)); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("a check exists after one answer: %v", err)
		}

		// A refusal and a look that reached nothing leave the row as it was.
		apps.say(core.AppAnswer{Problem: "the app refused"})
		runNow(t, s, m.ID)
		apps.say(core.AppAnswer{NotAsked: "away"})
		runNow(t, s, m.ID)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].Seen != 1 || rows[0].CheckID != nil {
			t.Fatalf("got %+v", rows)
		}

		// The second readable answer in a row makes the check.
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil || rows[0].Seen != 2 {
			t.Fatalf("got %+v", rows)
		}
		checkState(t, db, *rows[0].CheckID, domain.CheckFiring)
		seen := rows[0].LastSeenAt

		// A whole answer without it ends it: the check turns ok and the row says since when.
		apps.sayBody(body("2:Other"))
		runNow(t, s, m.ID)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 2 {
			t.Fatalf("got %+v", rows)
		}
		for _, p := range rows {
			if p.Key == key {
				if p.OverSince == nil || p.Seen != 0 {
					t.Errorf("over row: %+v", p)
				}
				checkState(t, db, *p.CheckID, domain.CheckOK)
			} else if p.CheckID != nil || p.Seen != 1 {
				t.Errorf("new row: %+v", p)
			}
		}

		// The next whole answer forgets the one that never counted, and keeps the over one.
		clk.Advance(time.Minute)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].Key != key || rows[0].OverSince == nil {
			t.Fatalf("got %+v", rows)
		}
		if !rows[0].LastSeenAt.Equal(seen) {
			t.Errorf("an absent problem was seen again: %v was %v", rows[0].LastSeenAt, seen)
		}
	})
}

// Silence is no recovery: after a look that reached nothing, a refusal or an unreadable answer,
// and after a cut list that didn't return the problem, it keeps the state it had.
func TestSilenceAndCutListsAreNoRecovery(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 300)
		answer := body("1:Disk full")
		key := readKeys(t, answer)["Disk full"]
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil {
			t.Fatalf("got %+v", rows)
		}
		checkID, seen := *rows[0].CheckID, rows[0].LastSeenAt

		// A look that reached nothing, a refusal and an unreadable answer all leave the row as it was.
		for _, a := range []struct {
			answer core.AppAnswer
			body   []byte
			name   string
		}{
			{answer: core.AppAnswer{NotAsked: "away"}, name: "NotAsked"},
			{answer: core.AppAnswer{Problem: "refused"}, name: "Problem"},
			{body: []byte("not json"), name: "Body"},
		} {
			if a.body != nil {
				apps.sayBody(a.body)
			} else {
				apps.say(a.answer)
			}
			runNow(t, s, m.ID)
			checkState(t, db, checkID, domain.CheckFiring)
			rows, err = db.AppProblems(ctx, m.ID)
			must(t, err)
			if len(rows) != 1 || !rows[0].LastSeenAt.Equal(seen) || rows[0].OverSince != nil {
				t.Fatalf("after %s: %+v", a.name, rows)
			}
		}

		// A cut list that left the problem out keeps it firing and says nothing about it.
		many := make([]string, 0, 51)
		for i := 0; i < 51; i++ {
			many = append(many, fmt.Sprintf("%d:problem %d", i+10, i))
		}
		apps.sayBody(body(many...))
		runNow(t, s, m.ID)
		checkState(t, db, checkID, domain.CheckFiring)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		for _, p := range rows {
			if p.Key == key && (!p.LastSeenAt.Equal(seen) || p.OverSince != nil) {
				t.Errorf("the cut list moved it: %+v", p)
			}
		}

		// A whole answer without it does end it.
		apps.sayBody(body())
		runNow(t, s, m.ID)
		checkState(t, db, checkID, domain.CheckOK)
	})
}

// What an answer left out gets a check of its own, which says how many, and ends with the first
// whole answer.
func TestWhatAnAnswerLeftOutGetsACheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		many := make([]string, 0, 51)
		for i := 0; i < 51; i++ {
			many = append(many, fmt.Sprintf("%d:problem %d", i, i))
		}
		apps.sayBody(body(many...))
		runNow(t, s, m.ID)
		more, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.Name != m.Name+domain.NameSeparator+"more problems" || more.State != domain.CheckFiring ||
			more.Summary != "1 more problem than the 50 shown" || more.ExternalKey != m.ID+":problem:more" {
			t.Fatalf("got %+v", more)
		}

		// Entries beyond the limit are unread, and both counts join in the summary.
		huge := make([]string, 0, 501)
		for i := 0; i < 501; i++ {
			huge = append(huge, fmt.Sprintf("%d:problem %d", i, i))
		}
		apps.sayBody(body(huge...))
		runNow(t, s, m.ID)
		more, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.Summary != "450 more problems than the 50 shown; 1 entry wasn't looked at" {
			t.Fatalf("got %q", more.Summary)
		}

		// The first whole answer ends it.
		apps.sayBody(body("1:Disk full"))
		runNow(t, s, m.ID)
		more, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckOK {
			t.Fatalf("got %+v", more)
		}

		// Under an hour it counts in two readable answers in a row, like a problem does.
		m2 := anApp(t, s, "Queue", 300)
		apps.sayBody(body(many...))
		runNow(t, s, m2.ID)
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m2.ProblemKey(domain.MoreKey)); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("a more check after one answer: %v", err)
		}
		apps.sayBody(body(many...))
		runNow(t, s, m2.ID)
		more, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m2.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckFiring {
			t.Fatalf("got %+v", more)
		}
	})
}

// Outside an incident a problem's check hears only what changed; in one, it hears every readable
// answer, as the certificate's does.
func TestProblemChecksReportAgainInAnIncident(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := body("1:Disk full")
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		checkID := *rows[0].CheckID
		c, err := db.Check(ctx, checkID)
		must(t, err)
		seen := c.LastSeenAt

		clk.Advance(time.Minute)
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		c, err = db.Check(ctx, checkID)
		must(t, err)
		if !c.LastSeenAt.Equal(seen) {
			t.Fatalf("recorded again outside an incident: %v was %v", c.LastSeenAt, seen)
		}

		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &inc))
		must(t, db.LinkCheck(ctx, checkID, inc.ID))
		clk.Advance(time.Minute)
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		c, err = db.Check(ctx, checkID)
		must(t, err)
		if !c.LastSeenAt.After(seen) {
			t.Fatalf("not reported in an incident: %v was %v", c.LastSeenAt, seen)
		}
	})
}

// One monitor has at most 200 problem checks. Room is made by dropping the ones that have been
// over the longest, unless they're muted or an incident's record needs them; a new problem that
// finds no room counts as left out.
func TestProblemChecksAreLimited(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := func(from, to int) []byte {
			entries := make([]string, 0, to-from)
			for i := from; i < to; i++ {
				entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
			}
			return body(entries...)
		}
		count := func() int {
			rows, err := db.AppProblems(ctx, m.ID)
			must(t, err)
			n := 0
			for _, p := range rows {
				if p.CheckID != nil && p.Key != domain.MoreKey {
					n++
				}
			}
			return n
		}
		for from := 0; from < 200; from += 50 {
			apps.sayBody(answer(from, from+50))
			runNow(t, s, m.ID)
			clk.Advance(time.Minute)
		}
		if n := count(); n != 200 {
			t.Fatalf("got %d problem checks", n)
		}

		// The next 50 make room by dropping the 50 that have been over the longest (the first batch).
		apps.sayBody(answer(200, 250))
		runNow(t, s, m.ID)
		if n := count(); n != 200 {
			t.Fatalf("got %d problem checks after making room", n)
		}
		keys := readKeys(t, answer(0, 50))
		for text, key := range keys {
			if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key)); !errors.Is(err, domain.ErrNotFound) {
				t.Errorf("%s still has a check", text)
			}
		}
		keys = readKeys(t, answer(200, 250))
		for text, key := range keys {
			if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key)); err != nil {
				t.Errorf("%s has no check: %v", text, err)
			}
		}

		// Muted ones are never dropped for room, so a new problem then finds no room and counts
		// as left out.
		own, err := db.Check(ctx, m.CheckID)
		must(t, err)
		own.Muted = true
		must(t, db.ConfigureCheck(ctx, &own))
		apps.sayBody(answer(250, 300))
		runNow(t, s, m.ID)
		if n := count(); n != 200 {
			t.Fatalf("muted checks were dropped: %d left", n)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		without := 0
		for _, p := range rows {
			if p.CheckID == nil && p.Key != domain.MoreKey {
				without++
			}
		}
		if without != 50 {
			t.Fatalf("got %d problems without a check", without)
		}
		more, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckFiring || more.Summary != "50 problems aren't shown" {
			t.Fatalf("got %+v", more)
		}
	})
}

// A problem check that has been over for 30 days goes with the next readable answer; a muted one
// stays a year.
func TestOverProblemChecksAreDropped(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.sayBody(body("1:Disk full", "2:Cert soon"))
		runNow(t, s, m.ID)
		keys := readKeys(t, body("1:Disk full", "2:Cert soon"))
		plain := m.ProblemKey(keys["Disk full"])
		muted := m.ProblemKey(keys["Cert soon"])
		c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, muted)
		must(t, err)
		c.Muted = true
		must(t, db.ConfigureCheck(ctx, &c))

		// Both are over now.
		apps.sayBody(body())
		runNow(t, s, m.ID)

		// Just under 30 days: both stay. At 30 days: the unmuted one goes.
		clk.Advance(30*24*time.Hour - time.Second)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		for _, key := range []string{plain, muted} {
			if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, key); err != nil {
				t.Errorf("before 30 days: %v", err)
			}
		}
		clk.Advance(time.Second)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, plain); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("the unmuted one is still there after 30 days: %v", err)
		}
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, muted); err != nil {
			t.Errorf("the muted one went after 30 days: %v", err)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].Key != keys["Cert soon"] {
			t.Fatalf("got %+v", rows)
		}

		// The muted one stays a year, and goes then.
		clk.Advance(335*24*time.Hour - time.Second)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, muted); err != nil {
			t.Errorf("the muted one went before a year: %v", err)
		}
		clk.Advance(time.Second)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, muted); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("the muted one is still there after a year: %v", err)
		}
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 0 {
			t.Fatalf("got %+v", rows)
		}
	})
}

// Muting the monitor's own check mutes its problem checks, and new ones begin muted. Unmuting
// reaches only those that were muted that way, and one that's over and comes back stays muted.
func TestMutingTheMonitorMutesItsProblems(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.sayBody(body("1:Disk full", "2:Cert soon"))
		runNow(t, s, m.ID)
		keys := readKeys(t, body("1:Disk full", "2:Cert soon"))
		checkOf := func(text string) domain.Check {
			c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(keys[text]))
			must(t, err)
			return c
		}
		setMuted := func(c domain.Check, muted bool) {
			c.Muted = muted
			must(t, db.ConfigureCheck(ctx, &c))
		}

		// One problem is muted by itself, before the monitor is.
		setMuted(checkOf("Disk full"), true)
		own, err := db.Check(ctx, m.CheckID)
		must(t, err)
		setMuted(own, true)
		if !checkOf("Disk full").Muted || !checkOf("Cert soon").Muted {
			t.Fatal("muting the monitor didn't mute its problems")
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		for _, p := range rows {
			want := p.Text == "Cert soon" // only the one the monitor muted itself is marked
			if p.MutedWithMonitor != want {
				t.Errorf("row %+v", p)
			}
		}

		// A new problem begins muted, and marked as muted with the monitor.
		apps.sayBody(body("1:Disk full", "2:Cert soon", "3:Queue grows"))
		runNow(t, s, m.ID)
		keys = readKeys(t, body("1:Disk full", "2:Cert soon", "3:Queue grows"))
		if c := checkOf("Queue grows"); !c.Muted {
			t.Errorf("a new problem didn't begin muted: %+v", c)
		}

		// Unmuting the monitor unmutes only those it muted; the self-muted one stays muted.
		own, err = db.Check(ctx, m.CheckID)
		must(t, err)
		setMuted(own, false)
		if checkOf("Disk full").Muted != true {
			t.Error("the self-muted problem was unmuted")
		}
		if checkOf("Cert soon").Muted || checkOf("Queue grows").Muted {
			t.Error("a monitor-muted problem stayed muted")
		}

		// One that's over and comes back is still muted.
		setMuted(own, true)
		apps.sayBody(body("1:Disk full", "3:Queue grows"))
		runNow(t, s, m.ID)
		if c := checkOf("Cert soon"); c.State != domain.CheckOK {
			t.Fatalf("not over: %+v", c)
		}
		apps.sayBody(body("1:Disk full", "2:Cert soon", "3:Queue grows"))
		runNow(t, s, m.ID)
		if c := checkOf("Cert soon"); c.State != domain.CheckFiring || !c.Muted {
			t.Errorf("came back unmuted: %+v", c)
		}
	})
}

// Switching a monitor off turns its problem checks unknown and forgets the problems that never
// counted; deleting takes them all; a rename moves their names, and an edit keeps them until the
// next readable answer.
func TestSwitchingOffRenamingAndDeleting(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 300)
		apps.sayBody(body("1:Disk full"))
		runNow(t, s, m.ID)
		apps.sayBody(body("1:Disk full", "2:Cert soon"))
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 2 || rows[0].CheckID == nil && rows[1].CheckID == nil {
			t.Fatalf("got %+v", rows)
		}
		var counted, once domain.AppProblem
		for _, p := range rows {
			if p.CheckID != nil {
				counted = p
			} else {
				once = p
			}
		}

		// An edit that isn't a rename keeps the problems as they are.
		edited := reload(t, db, m)
		edited.IntervalSeconds = 600
		if _, err := s.Update(ctx, domain.System, edited, nil, nil); err != nil {
			t.Fatal(err)
		}
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 2 {
			t.Fatalf("an edit moved the problems: %+v", rows)
		}

		// A rename moves the names and labels of the checks.
		renamed := reload(t, db, m)
		renamed.Name = "Nightly"
		if _, err := s.Update(ctx, domain.System, renamed, nil, nil); err != nil {
			t.Fatal(err)
		}
		c, err := db.Check(ctx, *counted.CheckID)
		must(t, err)
		if c.Name != "Nightly"+domain.NameSeparator+counted.Text || c.Labels["monitor"] != "Nightly" {
			t.Errorf("the name didn't follow: %+v", c)
		}

		// Switching off turns the checks unknown and forgets the one that never counted.
		off := reload(t, db, m)
		off.Enabled = false
		if _, err := s.Update(ctx, domain.System, off, nil, nil); err != nil {
			t.Fatal(err)
		}
		checkState(t, db, *counted.CheckID, domain.CheckUnknown)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].Key != counted.Key {
			t.Fatalf("got %+v", rows)
		}
		if once.Key == counted.Key {
			t.Fatal("both rows had checks")
		}

		// Coming back on, the next readable answer says what's so again.
		on := reload(t, db, m)
		on.Enabled = true
		if _, err := s.Update(ctx, domain.System, on, nil, nil); err != nil {
			t.Fatal(err)
		}
		apps.sayBody(body("1:Disk full"))
		runNow(t, s, m.ID)
		checkState(t, db, *counted.CheckID, domain.CheckFiring)

		// Deleting takes the problems and their checks too.
		if err := s.Delete(ctx, domain.System, m.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Check(ctx, *counted.CheckID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("the problem check is still there: %v", err)
		}
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 0 {
			t.Fatalf("got %+v", rows)
		}
		if _, err := db.Monitor(ctx, m.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("the monitor is still there: %v", err)
		}
	})
}

// The text comes from the app, so a credential in it is masked before it's stored or named.
func TestProblemTextIsMasked(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.sayBody(body("1:disk full, run --api-key hunter2 to fix"))
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 {
			t.Fatalf("got %+v", rows)
		}
		if strings.Contains(rows[0].Text, "hunter2") || !strings.Contains(rows[0].Text, "[redacted]") {
			t.Errorf("stored text %q", rows[0].Text)
		}
		c, err := db.Check(ctx, *rows[0].CheckID)
		must(t, err)
		if strings.Contains(c.Name, "hunter2") || strings.Contains(c.Summary, "hunter2") {
			t.Errorf("check %+v", c)
		}
		if !strings.Contains(c.Summary, "[redacted]") {
			t.Errorf("summary %q", c.Summary)
		}
	})
}

// What one answer changes is stored with the result of the look in one transaction: an edit while
// the app is being asked supersedes the result, and it changes nothing about problems either.
func TestASupersededAnswerChangesNoProblems(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.hook = func() {
			edited := reload(t, db, m)
			edited.Name = "Nightly"
			if _, err := s.Update(ctx, domain.System, edited, nil, nil); err != nil {
				t.Errorf("edit: %v", err)
			}
		}
		apps.sayBody(body("1:Disk full"))
		if _, err := s.RunNow(ctx, m.ID); err == nil {
			t.Fatal("the superseded result counted")
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 0 {
			t.Fatalf("got %+v", rows)
		}
		key := readKeys(t, body("1:Disk full"))["Disk full"]
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key)); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("a problem check exists: %v", err)
		}
		checkState(t, db, m.CheckID, domain.CheckUnknown)

		// The next answer, after the edit, counts.
		apps.hook = nil
		apps.sayBody(body("1:Disk full"))
		runNow(t, s, m.ID)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil {
			t.Fatalf("got %+v", rows)
		}
	})
}

// A due app report is picked up by the tick and checked like any other probe.
func TestADueAppReportIsCheckedByTheTick(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.sayBody(body("1:Disk full"))
		tick(t, s)
		waitForWorkers(t, s)
		got := reload(t, db, m)
		if got.LastError != "" || got.LastRunAt == nil {
			t.Fatalf("got %+v", got)
		}
		checkState(t, db, got.CheckID, domain.CheckOK)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil {
			t.Fatalf("got %+v", rows)
		}
		checkState(t, db, *rows[0].CheckID, domain.CheckFiring)
	})
}

// A problem whose check an incident's record kept outlives its row: when the problem comes back,
// the kept check is adopted with its name, settings and mute rather than a new one made that
// clashes with it, and it is muted with the monitor when the monitor's own check is. The same
// goes for the check of what an answer left out.
func TestAReturnedProblemAdoptsItsKeptCheck(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := body("1:Disk full")
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil {
			t.Fatalf("got %+v", rows)
		}
		kept := *rows[0].CheckID

		// The problem is over, and an incident's record keeps its check when the row goes after 30 days.
		apps.sayBody(body())
		runNow(t, s, m.ID)
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &inc))
		must(t, db.JoinIncidentCheck(ctx, inc.ID, kept))
		clk.Advance(31 * 24 * time.Hour)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		if c, err := db.Check(ctx, kept); err != nil || c.State != domain.CheckUnknown {
			t.Fatalf("the kept check is gone: %+v, %v", c, err)
		}
		if rows, err = db.AppProblems(ctx, m.ID); err != nil || len(rows) != 0 {
			t.Fatalf("the row is still there: %+v, %v", rows, err)
		}

		// The monitor's own check is muted, and the problem comes back: the kept check is adopted,
		// muted with the monitor, and keeps its name.
		own, err := db.Check(ctx, m.CheckID)
		must(t, err)
		own.Muted = true
		must(t, db.ConfigureCheck(ctx, &own))
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil || *rows[0].CheckID != kept {
			t.Fatalf("the kept check wasn't adopted: %+v", rows)
		}
		if !rows[0].MutedWithMonitor || rows[0].Seen != 1 || rows[0].OverSince != nil {
			t.Errorf("row: %+v", rows[0])
		}
		c, err := db.Check(ctx, kept)
		must(t, err)
		if !c.Muted || c.State != domain.CheckFiring || c.Name != m.Name+domain.NameSeparator+"Disk full" {
			t.Errorf("adopted check: %+v", c)
		}

		// The same goes for the check of what an answer left out.
		m2 := anApp(t, s, "Queue", 3600)
		many := make([]string, 0, 51)
		for i := 100; i < 151; i++ {
			many = append(many, fmt.Sprintf("%d:problem %d", i, i))
		}
		apps.sayBody(body(many...))
		runNow(t, s, m2.ID)
		more, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m2.ProblemKey(domain.MoreKey))
		must(t, err)
		keptMore := more.ID
		apps.sayBody(body())
		runNow(t, s, m2.ID)
		must(t, db.JoinIncidentCheck(ctx, inc.ID, keptMore))
		clk.Advance(31 * 24 * time.Hour)
		apps.sayBody(body())
		runNow(t, s, m2.ID)
		if c, err := db.Check(ctx, keptMore); err != nil || c.State != domain.CheckUnknown {
			t.Fatalf("the kept more check is gone: %+v, %v", c, err)
		}
		if rows, err = db.AppProblems(ctx, m2.ID); err != nil || len(rows) != 0 {
			t.Fatalf("rows of the second monitor: %+v, %v", rows, err)
		}

		// What an answer left out comes back, and the kept check is adopted.
		apps.sayBody(body(many...))
		runNow(t, s, m2.ID)
		rows, err = db.AppProblems(ctx, m2.ID)
		must(t, err)
		var moreRow *domain.AppProblem
		for i := range rows {
			if rows[i].Key == domain.MoreKey {
				moreRow = &rows[i]
			}
		}
		if moreRow == nil || moreRow.CheckID == nil || *moreRow.CheckID != keptMore {
			t.Fatalf("the kept more check wasn't adopted: %+v", rows)
		}
		if c, err = db.Check(ctx, keptMore); err != nil || c.State != domain.CheckFiring {
			t.Errorf("adopted more check: %+v, %v", c, err)
		}
	})
}

// A problem check that has been over too long goes before any signal is made for it: a signal for
// a check that is deleted right after would make ingest create it anew, without its row or settings.
func TestExpiryComesBeforeSignals(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := body("1:Disk full")
		key := readKeys(t, answer)["Disk full"]
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		apps.sayBody(body())
		runNow(t, s, m.ID)

		// The monitor is switched off for a month and then on again.
		off := reload(t, db, m)
		off.Enabled = false
		if _, err := s.Update(ctx, domain.System, off, nil, nil); err != nil {
			t.Fatal(err)
		}
		clk.Advance(31 * 24 * time.Hour)
		on := reload(t, db, m)
		on.Enabled = true
		if _, err := s.Update(ctx, domain.System, on, nil, nil); err != nil {
			t.Fatal(err)
		}

		// The next whole answer expires the problem before it says anything about it.
		apps.sayBody(body())
		runNow(t, s, m.ID)
		if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key)); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("the expired check is still there: %v", err)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 0 {
			t.Errorf("the expired row is still there: %+v", rows)
		}
	})
}

// What this answer returned is never expired, even when it has been over too long.
func TestExpirySkipsWhatTheAnswerReturned(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := body("1:Disk full")
		key := readKeys(t, answer)["Disk full"]
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		apps.sayBody(body())
		runNow(t, s, m.ID)
		off := reload(t, db, m)
		off.Enabled = false
		if _, err := s.Update(ctx, domain.System, off, nil, nil); err != nil {
			t.Fatal(err)
		}
		clk.Advance(31 * 24 * time.Hour)
		on := reload(t, db, m)
		on.Enabled = true
		if _, err := s.Update(ctx, domain.System, on, nil, nil); err != nil {
			t.Fatal(err)
		}

		// The answer returns the problem, so it stays and fires again.
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
		must(t, err)
		if c.State != domain.CheckFiring {
			t.Errorf("the returned problem doesn't fire: %+v", c)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].OverSince != nil {
			t.Errorf("row: %+v", rows)
		}
	})
}

// Under an hour, a problem that was over and comes back needs two readable answers in a row again
// before it fires, and so does the check of what an answer left out. Seen counts readable answers
// in a row that had it.
func TestComingBackNeedsTwoAnswersAgain(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 300)
		answer := body("1:Disk full")
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].CheckID == nil {
			t.Fatalf("got %+v", rows)
		}
		checkID := *rows[0].CheckID

		// A whole answer without it ends it, and Seen starts again from nothing.
		apps.sayBody(body())
		runNow(t, s, m.ID)
		checkState(t, db, checkID, domain.CheckOK)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].Seen != 0 || rows[0].OverSince == nil {
			t.Fatalf("ended row: %+v", rows)
		}

		// One answer with it again is not enough: it stays ok.
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		checkState(t, db, checkID, domain.CheckOK)
		rows, err = db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 1 || rows[0].Seen != 1 || rows[0].OverSince != nil {
			t.Fatalf("row after one answer back: %+v", rows)
		}

		// The second in a row fires it.
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		checkState(t, db, checkID, domain.CheckFiring)

		// The same goes for what an answer left out.
		many := make([]string, 0, 51)
		for i := 100; i < 151; i++ {
			many = append(many, fmt.Sprintf("%d:problem %d", i, i))
		}
		apps.sayBody(body(many...))
		runNow(t, s, m.ID)
		apps.sayBody(body(many...))
		runNow(t, s, m.ID)
		more, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckFiring {
			t.Fatalf("more check: %+v", more)
		}

		// A whole answer ends it, and one cut answer after that is not enough to fire it again.
		apps.sayBody(body())
		runNow(t, s, m.ID)
		more, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckOK {
			t.Fatalf("more check after a whole answer: %+v", more)
		}
		apps.sayBody(body(many...))
		runNow(t, s, m.ID)
		more, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckOK {
			t.Errorf("more fired after one answer back: %+v", more)
		}
		apps.sayBody(body(many...))
		runNow(t, s, m.ID)
		more, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.State != domain.CheckFiring {
			t.Errorf("more didn't fire after two answers back: %+v", more)
		}
	})
}

// Problems that a whole answer ends count as over before room is made, so a new problem can push
// them out in the same answer that ends them.
func TestEndedProblemsMakeRoom(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		// Four cut answers make 200 firing checks; a cut list says nothing about the problems it
		// didn't return, so none of them is over.
		batch := func(from int) []byte {
			entries := make([]string, 0, 51)
			for i := from; i < from+50; i++ {
				entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
			}
			entries = append(entries, fmt.Sprintf("%d:left out", from+1000))
			return body(entries...)
		}
		for from := 0; from < 200; from += 50 {
			apps.sayBody(batch(from))
			runNow(t, s, m.ID)
			clk.Advance(time.Minute)
		}
		count := func() int {
			rows, err := db.AppProblems(ctx, m.ID)
			must(t, err)
			n := 0
			for _, p := range rows {
				if p.CheckID != nil && p.Key != domain.MoreKey {
					n++
				}
			}
			return n
		}
		if n := count(); n != 200 {
			t.Fatalf("got %d problem checks", n)
		}

		// A whole answer with 50 new problems ends the 200 and makes room for the new ones.
		entries := make([]string, 0, 50)
		for i := 200; i < 250; i++ {
			entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
		}
		apps.sayBody(body(entries...))
		runNow(t, s, m.ID)
		if n := count(); n != 200 {
			t.Fatalf("got %d problem checks after the whole answer", n)
		}
		for text, key := range readKeys(t, body(entries...)) {
			if _, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key)); err != nil {
				t.Errorf("%s has no check: %v", text, err)
			}
		}
	})
}

// A problem of an open incident hears that it's over before its check can make room for another one.
func TestAnIncidentsProblemRecoversBeforeItMakesRoom(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		batch := func(from int, more ...string) []byte {
			entries := make([]string, 0, 51)
			for i := from; i < from+50; i++ {
				entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
			}
			return body(append(entries, more...)...)
		}
		for from := 0; from < 200; from += 50 {
			apps.sayBody(batch(from, fmt.Sprintf("%d:left out", from+1000)))
			runNow(t, s, m.ID)
			clk.Advance(time.Minute)
		}
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &inc))
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		var linked []string
		for _, p := range rows {
			if p.CheckID != nil && p.Key != domain.MoreKey {
				must(t, db.LinkCheck(ctx, *p.CheckID, inc.ID))
				linked = append(linked, *p.CheckID)
			}
		}
		// All 200 are over, and 50 others are there: none of the 200 is dropped unheard.
		apps.sayBody(batch(200))
		runNow(t, s, m.ID)
		for _, checkID := range linked {
			if c, err := db.Check(ctx, checkID); err != nil || c.State != domain.CheckOK {
				t.Fatalf("%v: a problem that's over is %q", err, c.State)
			}
		}
	})
}

// Room is never made at the expense of what the same answer returned: a new problem can't push out
// the check of a problem that comes later in the same answer.
func TestRoomNeverPushesOutWhatThisAnswerReturned(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		// Eight whole answers of 25 make 200 checks; each ends the ones before it, so the first
		// batch has been over the longest.
		batch := func(from int) []byte {
			entries := make([]string, 0, 25)
			for i := from; i < from+25; i++ {
				entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
			}
			return body(entries...)
		}
		for from := 0; from < 200; from += 25 {
			apps.sayBody(batch(from))
			runNow(t, s, m.ID)
			clk.Advance(time.Minute)
		}
		first := readKeys(t, batch(0))
		original := make(map[string]string, len(first))
		for text, key := range first {
			c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
			must(t, err)
			original[text] = c.ID
		}

		// An answer with 25 new problems first and the longest-over ones after them.
		entries := make([]string, 0, 50)
		for i := 500; i < 525; i++ {
			entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
		}
		for i := 0; i < 25; i++ {
			entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
		}
		apps.sayBody(body(entries...))
		runNow(t, s, m.ID)
		for text, key := range first {
			c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
			if err != nil {
				t.Errorf("%s lost its check: %v", text, err)
				continue
			}
			if c.ID != original[text] {
				t.Errorf("%s got a new check %s, had %s", text, c.ID, original[text])
				continue
			}
			if c.State != domain.CheckFiring {
				t.Errorf("%s doesn't fire: %+v", text, c)
			}
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		n := 0
		for _, p := range rows {
			if p.CheckID != nil && p.Key != domain.MoreKey {
				n++
			}
		}
		if n != 200 {
			t.Errorf("got %d problem checks", n)
		}
	})
}

// conflictSink fails to record with a conflict, as storing a check that clashes with one that is
// already there does.
type conflictSink struct{ core.SignalSink }

func (conflictSink) Record(context.Context, string, string, []domain.Signal) error {
	return fmt.Errorf("%w: the check is already there", domain.ErrConflict)
}

// A conflict from storing what a look found is logged by the launch, unlike a result that another
// claim or an edit superseded, which nobody needs to hear about.
func TestLaunchLogsAConflictFromStoring(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		var logs bytes.Buffer
		s.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		s.Sink = conflictSink{s.Sink}
		apps.sayBody(body("1:Disk full"))
		tick(t, s)
		waitForWorkers(t, s)
		if !strings.Contains(logs.String(), "Could not record monitor result") {
			t.Errorf("nothing was logged: %s", logs.String())
		}
		// The look was rolled back, so nothing was stored.
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 0 {
			t.Errorf("got %+v", rows)
		}
	})
}

// A result that an edit superseded is not logged, and it still reaches whoever asked for the look
// as the conflict it is.
func TestLaunchStaysSilentAboutASupersededResult(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		var logs bytes.Buffer
		s.Log = slog.New(slog.NewJSONHandler(&logs, nil))
		edit := func() {
			edited := reload(t, db, m)
			edited.Name = "Nightly"
			if _, err := s.Update(ctx, domain.System, edited, nil, nil); err != nil {
				t.Errorf("edit: %v", err)
			}
		}
		apps.hook = edit
		apps.sayBody(body("1:Disk full"))
		tick(t, s)
		waitForWorkers(t, s)
		if strings.Contains(logs.String(), "Could not record monitor result") {
			t.Errorf("a superseded result was logged: %s", logs.String())
		}

		apps.sayBody(body("1:Disk full"))
		_, err := s.RunNow(ctx, m.ID)
		var conflict *domain.ConflictError
		if !errors.Is(err, domain.ErrConflict) || !errors.As(err, &conflict) {
			t.Errorf("the superseded result doesn't reach the caller as a conflict: %v", err)
		}
	})
}

// When somebody changes the mute of a problem's check itself, its mark as muted with the monitor
// goes, so unmuting the monitor later doesn't reach it.
func TestMutingAProblemItselfClearsTheMonitorMark(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.sayBody(body("1:Disk full", "2:Cert soon"))
		runNow(t, s, m.ID)
		keys := readKeys(t, body("1:Disk full", "2:Cert soon"))
		checkOf := func(text string) domain.Check {
			c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(keys[text]))
			must(t, err)
			return c
		}
		setMuted := func(c domain.Check, muted bool) {
			c.Muted = muted
			must(t, db.ConfigureCheck(ctx, &c))
		}
		markOf := func(text string) bool {
			rows, err := db.AppProblems(ctx, m.ID)
			must(t, err)
			for _, p := range rows {
				if p.Text == text {
					return p.MutedWithMonitor
				}
			}
			t.Fatalf("no row for %s", text)
			return false
		}

		// The monitor is muted, so both problems are, and marked as muted with it.
		own, err := db.Check(ctx, m.CheckID)
		must(t, err)
		setMuted(own, true)
		if !checkOf("Disk full").Muted || !checkOf("Cert soon").Muted || !markOf("Disk full") || !markOf("Cert soon") {
			t.Fatal("muting the monitor didn't mute and mark its problems")
		}

		// Somebody unmutes one problem itself, and mutes it again: its mark goes.
		setMuted(checkOf("Disk full"), false)
		if markOf("Disk full") {
			t.Error("the mark survived somebody unmuting the problem itself")
		}
		setMuted(checkOf("Disk full"), true)

		// Unmuting the monitor reaches only the problems it muted itself.
		own, err = db.Check(ctx, m.CheckID)
		must(t, err)
		setMuted(own, false)
		if !checkOf("Disk full").Muted {
			t.Error("the problem somebody muted itself was unmuted with the monitor")
		}
		if checkOf("Cert soon").Muted {
			t.Error("a monitor-muted problem stayed muted")
		}
	})
}

// A link that redact would change is no link: an address that looks like it has a credential in it
// isn't stored, and a clean one is.
func TestALinkThatRedactWouldChangeIsNoLink(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m, _ := add(t, s, domain.Monitor{
			Name: "Backup", Kind: domain.MonitorApp, Enabled: true, IntervalSeconds: 3600, FailuresToFire: 1,
			Config: domain.MonitorConfig{Request: "status", Read: &domain.AppRead{ID: []string{"id"}, Text: []string{"message"}, Link: "link"}},
		})
		answer := []byte(`[{"id":"1","message":"Disk full","link":"https://example.org/?api_key=hunter2"},{"id":"2","message":"Cert soon","link":"https://example.org/plain"}]`)
		apps.sayBody(answer)
		runNow(t, s, m.ID)
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		if len(rows) != 2 {
			t.Fatalf("got %+v", rows)
		}
		for _, p := range rows {
			switch p.Text {
			case "Disk full":
				if p.Link != "" {
					t.Errorf("a link with a key was stored: %q", p.Link)
				}
			case "Cert soon":
				if p.Link != "https://example.org/plain" {
					t.Errorf("a clean link was lost: %q", p.Link)
				}
			default:
				t.Errorf("unexpected row: %+v", p)
			}
		}
	})
}

// Rows without a check are kept for when there is room, but not for ever: at most 200 of them,
// those seen last.
func TestRowsWithoutACheckAreCapped(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 300)
		// Five cut answers with fresh keys each: every problem is seen once, so none counts, and
		// a cut list forgets none.
		batch := func(from int) []byte {
			entries := make([]string, 0, 51)
			for i := from; i < from+50; i++ {
				entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
			}
			entries = append(entries, fmt.Sprintf("%d:left out", from+1000))
			return body(entries...)
		}
		for from := 0; from < 250; from += 50 {
			apps.sayBody(batch(from))
			runNow(t, s, m.ID)
			clk.Advance(time.Minute)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		without := 0
		for _, p := range rows {
			if p.CheckID == nil {
				without++
			}
		}
		if without != 200 {
			t.Fatalf("got %d rows without a check, want 200", without)
		}
		for text, key := range readKeys(t, batch(0)) {
			for _, p := range rows {
				if p.Key == key {
					t.Errorf("%s is still remembered: %+v", text, p)
				}
			}
		}
		for text, key := range readKeys(t, batch(200)) {
			found := false
			for _, p := range rows {
				if p.Key == key {
					found = true
				}
			}
			if !found {
				t.Errorf("%s was forgotten", text)
			}
		}
	})
}

// A rename moves a problem check's name with the text it was made with, taken from the name it
// has, not from the row's text, which may have moved on since.
func TestARenameKeepsTheTextACheckWasMadeWith(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		apps.sayBody(body("1:Disk full"))
		runNow(t, s, m.ID)
		// The text moves on, and the name stays as the check was made.
		apps.sayBody(body("1:Disk nearly full"))
		runNow(t, s, m.ID)
		key := readKeys(t, body("1:Disk full"))["Disk full"]
		c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
		must(t, err)
		if c.Name != "Backup"+domain.NameSeparator+"Disk full" || c.Summary != "Disk nearly full" {
			t.Fatalf("got %+v", c)
		}

		renamed := reload(t, db, m)
		renamed.Name = "Nightly"
		if _, err := s.Update(ctx, domain.System, renamed, nil, nil); err != nil {
			t.Fatal(err)
		}
		c, err = db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
		must(t, err)
		if c.Name != "Nightly"+domain.NameSeparator+"Disk full" || c.Labels["monitor"] != "Nightly" {
			t.Errorf("the name didn't keep the text it was made with: %+v", c)
		}
	})
}

// The check for what an answer left out says how many problems found room, not how many the
// answer could show.
func TestMoreSaysHowManyFoundRoom(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		apps := appsOf(s)
		m := anApp(t, s, "Backup", 3600)
		answer := func(from, to int) []byte {
			entries := make([]string, 0, to-from)
			for i := from; i < to; i++ {
				entries = append(entries, fmt.Sprintf("%d:problem %d", i, i))
			}
			return body(entries...)
		}
		for from := 0; from < 200; from += 50 {
			apps.sayBody(answer(from, from+50))
			runNow(t, s, m.ID)
			clk.Advance(time.Minute)
		}
		// A whole answer ends all 200.
		apps.sayBody(body())
		runNow(t, s, m.ID)

		// The monitor is muted, so no check can be dropped for room, and then ten problems are
		// unmuted themselves, so exactly ten can.
		own, err := db.Check(ctx, m.CheckID)
		must(t, err)
		own.Muted = true
		must(t, db.ConfigureCheck(ctx, &own))
		for _, key := range readKeys(t, answer(0, 10)) {
			c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(key))
			must(t, err)
			c.Muted = false
			must(t, db.ConfigureCheck(ctx, &c))
		}

		// Fifty new problems: ten find room, forty don't.
		apps.sayBody(answer(200, 250))
		runNow(t, s, m.ID)
		more, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.ProblemKey(domain.MoreKey))
		must(t, err)
		if more.Summary != "40 more problems than the 10 shown" {
			t.Errorf("got %q", more.Summary)
		}
		rows, err := db.AppProblems(ctx, m.ID)
		must(t, err)
		with, without := 0, 0
		for _, p := range rows {
			if p.Key == domain.MoreKey {
				continue
			}
			if p.CheckID != nil {
				with++
			} else {
				without++
			}
		}
		if with != 200 || without != 40 {
			t.Errorf("got %d checks and %d rows without", with, without)
		}
	})
}

func TestMoreSummaryReadsWell(t *testing.T) {
	for _, c := range []struct {
		leftOut, unread, shown int
		want                   string
	}{
		{1, 0, 0, "1 problem isn't shown"},
		{51, 0, 0, "51 problems aren't shown"},
		{1, 0, 50, "1 more problem than the 50 shown"},
		{12, 0, 50, "12 more problems than the 50 shown"},
		{0, 1, 3, "1 entry wasn't looked at"},
		{2, 200, 50, "2 more problems than the 50 shown; 200 entries weren't looked at"},
	} {
		if got := moreSummary(c.leftOut, c.unread, c.shown); got != c.want {
			t.Errorf("%d left out, %d unread, %d shown: %q, want %q", c.leftOut, c.unread, c.shown, got, c.want)
		}
	}
}
