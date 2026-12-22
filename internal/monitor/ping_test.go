package monitor

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

const (
	runA = "11111111-1111-4111-8111-111111111111"
	runB = "22222222-2222-4222-8222-222222222222"
)

func send(t *testing.T, s *Service, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
	return w
}

func add(t *testing.T, s *Service, m domain.Monitor) (domain.Monitor, string) {
	t.Helper()
	made, link, err := s.Create(t.Context(), domain.System, m, core.CheckSettings{})
	must(t, err)
	return *made, link
}

func runs(t *testing.T, db *store.Store, m domain.Monitor) []domain.MonitorRun {
	t.Helper()
	list, err := db.MonitorRuns(t.Context(), m.ID, 100)
	must(t, err)
	return list
}

func reload(t *testing.T, db *store.Store, m domain.Monitor) domain.Monitor {
	t.Helper()
	m, err := db.Monitor(t.Context(), m.ID)
	must(t, err)
	return m
}

// Jobs keep the addresses that they have with Healthchecks, and get the answers they know.
func TestAddresses(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.Slug = "nightly-backup"
		m, _ := add(t, s, h)
		uuid := "5bf66975-d4c7-4bf5-bcc8-b8d8a82ea278"
		must(t, db.RotateMonitorToken(ctx, m.ID, id.Hash(uuid), ""))
		other := heartbeat()
		other.Name = "Sync"
		_, link := add(t, s, other)
		link = strings.TrimPrefix(link, "https://fl.example")

		const key = "0123456789abcdefghij"
		if w := send(t, s, "/ping/"+key+"/nightly-backup", ""); w.Code != 404 {
			t.Fatal("answered without a ping key:", w.Code)
		}
		_, err := s.SetPingKey(ctx, key)
		must(t, err)
		bySlug := "/ping/" + key + "/nightly-backup"

		for _, tc := range []struct {
			method, path string
			code         int
			answer       string
			state        domain.JobState
			exit         int
		}{
			{"GET", "/ping/" + uuid, 200, "OK", domain.JobOK, -1},
			{"HEAD", "/ping/" + uuid + "/", 200, "OK", domain.JobOK, -1},
			{"POST", "/ping/" + strings.ToUpper(uuid) + "/fail", 200, "OK", domain.JobFailed, -1},
			{"GET", "/hb/" + uuid + "/0", 200, "OK", domain.JobOK, 0},
			{"GET", "/ping/" + uuid + "/255", 200, "OK", domain.JobFailed, 255},
			{"GET", "/ping/" + uuid + "/log", 200, "OK", domain.JobLogged, -1},
			{"GET", bySlug, 200, "OK", domain.JobOK, -1},
			{"GET", bySlug + "/1?rid=" + runA, 200, "OK", domain.JobFailed, 1},
			{"GET", bySlug + "/start?create=1", 200, "OK", domain.JobRunning, -1},

			{"GET", "/ping/" + uuid + "/256", 400, "invalid url format", "", 0},
			{"GET", "/ping/" + uuid + "/99999999999999999999", 400, "invalid url format", "", 0},
			{"GET", "/ping/" + uuid + "?rid=7", 400, "invalid url format", "", 0},
			{"GET", "/ping/" + key + "/Nightly-Backup", 400, "invalid url format", "", 0},
			{"GET", "/ping/" + uuid + "/-1", 404, "not found", "", 0},
			{"GET", "/ping/" + uuid + "/stop", 404, "not found", "", 0},
			{"GET", "/ping/" + uuid + "/start/now", 404, "not found", "", 0},
			{"GET", "/ping/" + runB, 404, "not found", "", 0},
			{"GET", "/ping/" + key, 404, "not found", "", 0},
			{"GET", "/ping/" + key + "/other", 404, "not found", "", 0},
			{"GET", "/ping/0123456789abcdefghiX/nightly-backup", 404, "not found", "", 0},
			{"GET", "/ping/0123456789abcdefghiX/new?create=1", 404, "not found", "", 0},
			{"GET", "/ping/", 404, "not found", "", 0},
			{"GET", "/hb/", 404, "not found", "", 0},
			{"PUT", "/ping/" + uuid, 405, "method not allowed", "", 0},
		} {
			before := runs(t, db, m)
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
			if w.Code != tc.code || w.Body.String() != tc.answer || w.Header().Get("Ping-Body-Limit") != "100000" {
				t.Errorf("%s %s: %d %s %v", tc.method, tc.path, w.Code, w.Body, w.Header())
			}
			after := runs(t, db, m)
			if tc.state == "" {
				if len(after) != len(before) {
					t.Errorf("%s %s was refused and noted: %+v", tc.method, tc.path, after[0])
				}
				continue
			}
			exit := -1
			if after[0].ExitCode != nil {
				exit = *after[0].ExitCode
			}
			if len(after) != len(before)+1 || after[0].State != tc.state || exit != tc.exit {
				t.Errorf("%s %s noted %+v", tc.method, tc.path, after[0])
			}
		}
		ping(t, s, "DELETE", link+"/7", 200) // our own addresses take any method
		if m, err := db.HeartbeatByHash(ctx, id.Hash(strings.TrimPrefix(link, "/hb/"))); err != nil || m.LastError != "the job ended with exit code 7" {
			t.Error(m.LastError, err)
		}
	})
}

func TestRuns(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		h := heartbeat()
		h.IntervalSeconds, h.Config.HeartbeatGrace = 86400, 3600
		m, link := add(t, s, h)
		link = strings.TrimPrefix(link, "https://fl.example")
		began := clk.Now()
		send(t, s, link+"/start?rid="+runA, "copying\n")
		clk.Advance(time.Minute)
		send(t, s, link+"/start?rid="+strings.ToUpper(runB), "")
		send(t, s, link+"/log?rid="+runA, "half way")
		clk.Advance(time.Minute)
		send(t, s, link+"/3?rid="+runB, "disk full")
		checkState(t, db, m.CheckID, domain.CheckFiring)
		clk.Advance(time.Minute)
		send(t, s, link+"?rid="+runA, "done, password=hunter2hunter2")
		checkState(t, db, m.CheckID, domain.CheckOK)

		list := runs(t, db, m)
		if len(list) != 2 {
			t.Fatal(list)
		}
		b, a := list[0], list[1]
		if a.RID != runA || a.State != domain.JobOK || !a.StartedAt.Equal(began) || !a.EndedAt.Equal(began.Add(3*time.Minute)) || a.ExitCode != nil || a.Output != "copying\nhalf way\ndone, password=[redacted]" {
			t.Errorf("%+v", a)
		}
		if b.RID != runB || b.State != domain.JobFailed || *b.ExitCode != 3 || !b.EndedAt.Equal(began.Add(2*time.Minute)) || b.Output != "disk full" {
			t.Errorf("%+v", b)
		}
		due := reload(t, db, m)
		send(t, s, link+"/log", "a note")
		if now := reload(t, db, m); !now.NextRunAt.Equal(due.NextRunAt) || runs(t, db, m)[0].State != domain.JobLogged {
			t.Errorf("a note is a report: %+v", now)
		}
		// One without an ID ends the run that's going.
		send(t, s, link+"/start?rid="+runA, "")
		send(t, s, link, "")
		if list := runs(t, db, m); len(list) != 4 || list[0].State != domain.JobOK || list[0].StartedAt == nil {
			t.Errorf("%+v", list)
		}
		send(t, s, link, "")
		if list := runs(t, db, m); len(list) != 5 || list[0].StartedAt != nil {
			t.Errorf("%+v", list)
		}
	})
}

func TestARunThatNeverEnds(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.IntervalSeconds, h.Config = 0, domain.MonitorConfig{Schedule: "0 13 * * *", Timezone: "Europe/Paris", HeartbeatGrace: 1800}
		m, link := add(t, s, h)
		tick(t, s)
		ping(t, s, "GET", link, 200)
		clk.Set(storetest.Start.Add(24*time.Hour + time.Minute)) // 13:01 in Paris
		ping(t, s, "GET", link+"/start", 200)
		due := reload(t, db, m)
		if next := tick(t, s); !next.Equal(clk.Now().Add(29 * time.Minute)) {
			t.Fatal(next) // the job hasn't reported today's run either
		}
		ping(t, s, "GET", link+"/start?rid="+runA, 200)
		clk.Advance(29 * time.Minute)
		tick(t, s)
		clk.Advance(time.Minute)
		started := clk.Now().Add(-30 * time.Minute)
		tick(t, s)
		saved := reload(t, db, m)
		if saved.LastError != "Started 2026-12-21 13:01 CET and hasn't finished" || !saved.LastRunAt.Equal(*due.LastRunAt) {
			t.Fatalf("%+v", saved)
		}
		checkState(t, db, m.CheckID, domain.CheckFiring)
		for _, run := range runs(t, db, m)[:2] {
			if run.State != domain.JobUnfinished || !run.StartedAt.Equal(started) {
				t.Errorf("%+v", run)
			}
		}
		// Late is better than never.
		clk.Advance(time.Hour)
		ping(t, s, "GET", link+"?rid="+runA, 200)
		checkState(t, db, m.CheckID, domain.CheckOK)
		if run := runs(t, db, m)[0]; run.State != domain.JobOK || run.EndedAt.Sub(*run.StartedAt) != 90*time.Minute {
			t.Errorf("%+v", run)
		}
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)

		// A longer grace counts for the run that's going, and a heartbeat can do without all this.
		ping(t, s, "GET", link+"/start", 200)
		m.Config.HeartbeatGrace = 7200
		_, err := s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		clk.Advance(time.Hour)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)
		m.Config.IgnoreUnfinished = new(true)
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		m.Config.IgnoreUnfinished = nil // which keeps it
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		clk.Advance(5 * time.Hour)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckOK)
		if run := runs(t, db, m)[0]; run.State != domain.JobRunning {
			t.Errorf("%+v", run)
		}

		// Switched off, nobody watches it to its end.
		m.Enabled = false
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		m.Enabled, m.Config.IgnoreUnfinished = true, new(false)
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		if run := runs(t, db, m)[0]; run.State != domain.JobUnknown {
			t.Errorf("%+v", run)
		}
	})
}

// The end of a run may have been lost while nobody could take it.
func TestANewLeaderWaitsForRunsToEnd(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		h := heartbeat()
		h.IntervalSeconds, h.Config.HeartbeatGrace = 86400, 600
		m, link := add(t, s, h)
		ping(t, s, "GET", link+"/start", 200)
		clk.Advance(time.Hour)
		s = service(t, db, clk)
		if next := tick(t, s); !next.Equal(clk.Now().Add(15 * time.Minute)) {
			t.Error(next)
		}
		checkState(t, db, m.CheckID, domain.CheckUnknown)
		clk.Advance(15 * time.Minute)
		tick(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

func TestSchedule(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		h := heartbeat()
		h.IntervalSeconds, h.Config = 0, domain.MonitorConfig{Schedule: "0 3 * * *"}
		m, link := add(t, s, h)
		if m.Config.HeartbeatGrace != 3600 {
			t.Fatal("no time to run in:", m.Config)
		}
		tick(t, s)
		clk.Set(time.Date(2026, 12, 21, 2, 59, 59, 0, time.UTC)) // for 03:00
		ping(t, s, "GET", link, 200)
		for _, tc := range []struct {
			at    time.Time
			state domain.CheckState
			next  time.Time
		}{
			{time.Date(2026, 12, 22, 3, 59, 0, 0, time.UTC), domain.CheckOK, time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC)},
			{time.Date(2026, 12, 22, 4, 0, 0, 0, time.UTC), domain.CheckFiring, time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC)},
			{time.Date(2026, 12, 23, 4, 0, 0, 0, time.UTC), domain.CheckFiring, time.Date(2026, 12, 24, 4, 0, 0, 0, time.UTC)},
		} {
			clk.Set(tc.at)
			if next := tick(t, s); !next.Equal(tc.next) {
				t.Errorf("at %s the next deadline is %s", tc.at, next)
			}
			checkState(t, db, m.CheckID, tc.state)
		}
		if saved := reload(t, db, m); saved.Failures != 2 || !saved.LastRunAt.Equal(time.Date(2026, 12, 21, 2, 59, 59, 0, time.UTC)) {
			t.Errorf("%+v", saved)
		}
		// Moved to a time that's still to come today, it isn't late already.
		ping(t, s, "GET", link, 200)
		clk.Set(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
		m.Config.Schedule = "0 10 * * *"
		edited, err := s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		if want := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC); !edited.NextRunAt.Equal(want) {
			t.Error(edited.NextRunAt)
		}
	})
}

func TestOnlyTheEndOfTheOutputIsKept(t *testing.T) {
	if got := lastOutput("", strings.Repeat("x", 20000)+"the end"); len(got) != outputKept || !strings.HasSuffix(got, "xthe end") {
		t.Error(len(got))
	}
	if got := lastOutput(strings.Repeat("é", 5000), "abc"); len(got) > outputKept || !strings.HasPrefix(got, "é") || !strings.HasSuffix(got, "é\nabc") {
		t.Errorf("%d %.10q", len(got), got)
	}
	if got := lastOutput("", "x\n") + lastOutput("a\n", ""); got != "xa" {
		t.Errorf("%q", got)
	}
}

// PostgreSQL refuses some bytes, and a job that's cut off in the middle has still reported.
func TestABadBodyDoesNotLoseThePing(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		s.bodyTime = 100 * time.Millisecond
		m, link := add(t, s, heartbeat())
		link = strings.TrimPrefix(link, "https://fl.example")
		send(t, s, link, "a\x00b\xff\xfec")
		send(t, s, link, strings.Repeat("x", 1<<20))
		if list := runs(t, db, m); len(list) != 2 || !strings.HasPrefix(list[1].Output, "a") || !strings.HasSuffix(list[1].Output, "c") || len(list[0].Output) != outputKept {
			t.Fatalf("%+.300v", list)
		}

		server := httptest.NewServer(s.Handler())
		defer server.Close()
		conn, err := net.Dial("tcp", server.Listener.Addr().String())
		must(t, err)
		defer conn.Close()
		fmt.Fprintf(conn, "POST %s/fail HTTP/1.1\r\nHost: x\r\nContent-Length: 1000\r\n\r\nhalf", link)
		must(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		must(t, err)
		defer resp.Body.Close()
		if body, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 || string(body) != "OK" {
			t.Fatal(resp.Status, string(body))
		}
		if run := runs(t, db, m)[0]; run.State != domain.JobFailed || run.Output != "half" {
			t.Errorf("%+v", run)
		}
	})
}

// curl gives up after its own timeout, and the job has still run.
func TestThePingCountsWhenNobodyWaitsForTheAnswer(t *testing.T) {
	db, clk := storetest.New(t)
	s := service(t, db, clk)
	m, link := add(t, s, heartbeat())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", link, nil))
	checkState(t, db, m.CheckID, domain.CheckOK)
}

func TestFirstPingMakesAHeartbeat(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{{MatchName: "photos*", Muted: true}}))
		key, err := s.SetPingKey(ctx, "")
		must(t, err)
		h := heartbeat()
		h.Name = "photos"
		add(t, s, h)

		// Every replica can get the first ping of a job that starts twice.
		codes := make(chan int, 4)
		var wg sync.WaitGroup
		for _, s := range []*Service{s, service(t, db, clk)} {
			s.Log = slog.New(slog.NewTextHandler(t.Output(), nil))
			for range 2 {
				wg.Go(func() {
					w := httptest.NewRecorder()
					s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/ping/"+key+"/photos?create=1", nil))
					codes <- w.Code
				})
			}
		}
		wg.Wait()
		close(codes)
		made := 0
		for code := range codes {
			if code == 201 {
				made++
			} else if code != 200 {
				t.Error("got", code)
			}
		}
		m, err := db.HeartbeatBySlug(ctx, "photos")
		must(t, err)
		c, err := db.Check(ctx, m.CheckID)
		must(t, err)
		if made != 1 || m.Name != "photos 2" || m.IntervalSeconds != 86400 || m.Config.HeartbeatGrace != 3600 || !c.Muted || c.State != domain.CheckOK || len(runs(t, db, m)) != 4 {
			t.Errorf("made %d: %+v %+v", made, m, c)
		}
		if m.TokenHint != "" {
			t.Errorf("it has an address ending in %s that nobody was told", m.TokenHint)
		}
		if w := send(t, s, "/ping/"+key+"/new", ""); w.Code != 404 {
			t.Error("made one without being asked to:", w.Code)
		}
		for n := range createLimit - 2 {
			c := domain.Check{SourceID: domain.BuiltinSourceID, ExternalKey: fmt.Sprint(n), Name: fmt.Sprint(n)}
			must(t, db.CreateCheck(ctx, &c))
			must(t, db.CreateMonitor(ctx, domain.Monitor{ID: c.ExternalKey, Kind: domain.MonitorHeartbeat, Name: c.Name, CheckID: c.ID}, nil))
		}
		if w := send(t, s, "/ping/"+key+"/new?create=1", ""); w.Code != 404 {
			t.Error("a job that makes up names can fill the database:", w.Code)
		}
	})
}

func TestPingsAreLimited(t *testing.T) {
	db, clk := storetest.New(t)
	s := service(t, db, clk)
	from := "a"
	s.Client = func(*http.Request) string { return from }
	m, link := add(t, s, heartbeat())
	for range heartbeatLimit {
		ping(t, s, "GET", link, 200)
	}
	from = "b"
	ping(t, s, "GET", link, 429)
	from = "guesser"
	for range clientLimit {
		ping(t, s, "GET", "/ping/"+runA, 404)
	}
	ping(t, s, "GET", "/ping/"+runA, 429)
	// Somebody else at the same address, or behind the same proxy, still gets through.
	other := heartbeat()
	other.Name = "Sync"
	_, second := add(t, s, other)
	ping(t, s, "GET", second, 200)
	ping(t, s, "GET", "/ping/"+runA, 429)
	clk.Advance(time.Minute)
	ping(t, s, "GET", link, 200)
	ping(t, s, "GET", "/ping/"+runA, 404)
	if n := len(runs(t, db, m)); n != 50 {
		t.Error(n)
	}
}

// Everyone who can sign in sees the output of a job, and what opens its address isn't for them.
func TestOutputWithTheAddressInIt(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		const key, uuid = "ABCDEFGHIJKLMNOPQRSTUV", "31365bce-8da9-4729-8ff3-aaa71d56b712"
		_, err := s.SetPingKey(t.Context(), key)
		must(t, err)
		h := heartbeat()
		h.Slug = "backup"
		bySlug, link := add(t, s, h)
		token := strings.TrimPrefix(link, "https://fl.example/hb/")
		made, err := s.Import(t.Context(), domain.System, "healthchecks", []core.MonitorImport{{Address: uuid, Name: "Sync", Kind: domain.MonitorHeartbeat, IntervalSeconds: 60, Enabled: true}})
		must(t, err)
		for _, tc := range []struct {
			path, secret string
			m            domain.Monitor
		}{{"/ping/" + key + "/backup", key, bySlug}, {"/hb/" + token, token, bySlug}, {"/ping/" + uuid, uuid, made[0].Monitor}} {
			clk.Advance(time.Minute)
			send(t, s, tc.path, "KEY="+tc.secret+" or "+strings.ToUpper(tc.secret)+"\n+ curl https://fl.example"+tc.path+"/start\n+ curl https://fl.example/ping/"+key+"/other\ndone")
			got := runs(t, db, tc.m)[0].Output
			for _, secret := range []string{tc.secret, key} {
				if strings.Contains(strings.ToLower(got), strings.ToLower(secret)) {
					t.Errorf("%s: %q", tc.path, got)
				}
			}
			if !strings.HasPrefix(got, "KEY=[redacted] or ") || !strings.HasSuffix(got, "/start\n+ curl https://fl.example/ping/[redacted]/other\ndone") {
				t.Errorf("%s: %q", tc.path, got)
			}
		}
	})
}

func TestPingKey(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		if v, err := s.PingKey(ctx); err != nil || v != (domain.PingKey{}) {
			t.Fatal(v, err)
		}
		h := heartbeat()
		h.Slug = "backup"
		add(t, s, h)
		first, err := s.SetPingKey(ctx, "")
		must(t, err)
		v, err := s.PingKey(ctx)
		must(t, err)
		if !strings.HasPrefix(first, "flpk_") || v.Hint != id.Hint(first) || !v.CreatedAt.Equal(clk.Now()) || v.Managed {
			t.Error(first, v)
		}
		if raw, _, err := db.Setting(ctx, store.PingKeySetting); err != nil || strings.Contains(string(raw), first) {
			t.Error("the key itself is stored", err)
		}
		ping(t, s, "GET", "/ping/"+first+"/backup", 200)
		_, err = s.SetPingKey(ctx, "ABCDEFGHIJKLMNOPQRSTUV")
		must(t, err)
		ping(t, s, "GET", "/ping/"+first+"/backup", 404)
		ping(t, s, "GET", "/ping/ABCDEFGHIJKLMNOPQRSTUV/backup", 200)
		for _, bad := range []string{"short", runA, "has/slash/in/the/middle"} {
			if _, err := s.SetPingKey(ctx, bad); err == nil {
				t.Error("took", bad)
			}
		}
	})
}

// It's too late by its schedule and by its start, which is one failure all the same.
func TestOneHungRunIsOneFailure(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		clk.Set(on(1, 0, 0))
		s := service(t, db, clk)
		tick(t, s)
		for name, late := range map[string]time.Duration{"starts late": 5 * time.Second, "starts early": -10 * time.Second} {
			clk.Set(on(1, 3, 0))
			h := heartbeat()
			h.Name, h.IntervalSeconds, h.FailuresToFire = name, 0, 2
			h.Config = domain.MonitorConfig{Schedule: "0 3 * * *", HeartbeatGrace: 3600}
			m, link := add(t, s, h)
			ping(t, s, "GET", link, 200)
			for day := 2; day < 4; day++ {
				clk.Set(on(day, 3, 0).Add(late))
				ping(t, s, "GET", link+"/start", 200)
				for _, at := range []time.Duration{-10 * time.Second, 0, 5 * time.Second, time.Hour} {
					clk.Set(on(day, 4, 0).Add(at))
					tick(t, s)
				}
				saved := reload(t, db, m)
				if saved.Failures != day-1 || !strings.HasPrefix(saved.LastError, "Started 2026-12-0") || !saved.NextRunAt.Equal(on(day+1, 4, 0)) {
					t.Errorf("%s: after %d runs that hang: %+v", name, day-1, saved)
				}
			}
			checkState(t, db, m.CheckID, domain.CheckFiring)
			// The next one doesn't even start.
			clk.Set(on(4, 4, 0))
			tick(t, s)
			if saved := reload(t, db, m); saved.Failures != 3 || !strings.Contains(saved.LastError, "hasn't reported success since") {
				t.Errorf("%s: %+v", name, saved)
			}
			must(t, s.Delete(t.Context(), domain.System, m.ID))
		}
	})
}

// Without a grace, a run can start before the deadline that waits for it, and has as long as the
// interval.
func TestAHungRunWithoutAGraceIsOneFailure(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		tick(t, s)
		clk.Advance(time.Hour)
		h := heartbeat()
		h.IntervalSeconds, h.Config.HeartbeatGrace, h.FailuresToFire = 600, 0, 2
		m, link := add(t, s, h)
		passes := func(d time.Duration) {
			t.Helper()
			for end := clk.Now().Add(d); clk.Now().Before(end); {
				clk.Advance(10 * time.Second)
				tick(t, s)
			}
		}
		failures := func(want int) {
			t.Helper()
			if saved := reload(t, db, m); saved.Failures != want {
				t.Errorf("at %s want %d failures: %+v", clk.Now().Format(time.TimeOnly), want, saved)
			}
		}
		ping(t, s, "GET", link+"/start", 200) // the very first one hangs
		passes(599 * time.Second)
		failures(1)
		for range 2 {
			ping(t, s, "GET", link+"/start", 200)
			passes(time.Minute)
			ping(t, s, "GET", link, 200)
			passes(9 * time.Minute)
			failures(0)
		}
		ping(t, s, "GET", link+"/start", 200) // and hangs
		passes(9*time.Minute + 50*time.Second)
		failures(1)
		if saved := reload(t, db, m); !strings.HasPrefix(saved.LastError, "Started ") {
			t.Errorf("%+v", saved)
		}
		passes(10 * time.Second) // its time is up now
		failures(1)
		checkState(t, db, m.CheckID, domain.CheckOK)
		passes(time.Minute) // and the next one doesn't even start
		failures(2)
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

// Each start replaces the run before it, which then never runs out of time by itself.
func TestStartsAloneAreStillMissed(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		h := heartbeat()
		h.IntervalSeconds, h.Config.HeartbeatGrace = 1800, 3600
		m, link := add(t, s, h)
		tick(t, s)
		ping(t, s, "GET", link, 200)
		for range 3 {
			clk.Advance(30 * time.Minute)
			tick(t, s)
			if reload(t, db, m).Failures == 0 {
				ping(t, s, "GET", link+"/start", 200)
			}
		}
		checkState(t, db, m.CheckID, domain.CheckFiring)
	})
}

// With a grace that's longer than the interval, a run that hangs is the one that several deadlines
// could be about. It's the answer to one of them.
func TestAHungRunHidesNoOther(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		tick(t, s)
		clk.Advance(2 * time.Hour)
		for name, tc := range map[string]struct {
			starts []time.Duration // after the last report
			fires  time.Duration
		}{
			"says nothing":         {nil, 80 * time.Minute},
			"hangs":                {[]time.Duration{10 * time.Minute}, 80 * time.Minute},
			"hangs, a bit early":   {[]time.Duration{9 * time.Minute}, 80 * time.Minute},
			"hangs, a bit late":    {[]time.Duration{10*time.Minute + 20*time.Second}, 80 * time.Minute},
			"hangs, and long late": {[]time.Duration{40 * time.Minute}, 80 * time.Minute},
			"hangs at once":        {[]time.Duration{time.Second}, 80 * time.Minute},
			// The next report was due 70 minutes after that one.
			"hangs beside one that works": {[]time.Duration{10 * time.Minute}, 82 * time.Minute},
		} {
			h := heartbeat()
			h.Name, h.IntervalSeconds, h.Config.HeartbeatGrace, h.FailuresToFire = name, 600, 3600, 2
			m, link := add(t, s, h)
			ping(t, s, "GET", link, 200)
			began := clk.Now()
			fired := time.Duration(0)
			for after := time.Duration(0); after < 3*time.Hour && fired == 0; after += 10 * time.Second {
				clk.Set(began.Add(after))
				for _, at := range tc.starts {
					if at.Truncate(10*time.Second) == after {
						clk.Set(began.Add(at))
						ping(t, s, "GET", link+"/start?rid="+runA, 200)
					}
				}
				if after == 12*time.Minute && tc.fires == 82*time.Minute {
					ping(t, s, "GET", link+"?rid="+runB, 200)
				}
				tick(t, s)
				c, err := db.Check(t.Context(), m.CheckID)
				must(t, err)
				if c.State == domain.CheckFiring {
					fired = after
				}
			}
			if fired != tc.fires {
				t.Errorf("%s: fires after %s, want %s", name, fired, tc.fires)
			}
			must(t, s.Delete(t.Context(), domain.System, m.ID))
		}
	})
}
