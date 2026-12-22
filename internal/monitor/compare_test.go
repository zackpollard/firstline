package monitor

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// imported brings in one monitor that's compared with Photos in Uptime Kuma, by its number.
func imported(t *testing.T, s *Service, key string, m domain.Monitor) domain.Monitor {
	t.Helper()
	made, err := s.Import(t.Context(), domain.System, "kuma", []core.MonitorImport{{
		Key: key, TheirName: "Photos", Name: m.Name, Kind: m.Kind, Config: m.Config, IntervalSeconds: m.IntervalSeconds, FailuresToFire: 1, Enabled: true,
	}})
	must(t, err)
	return made[0].Monitor
}

func use(t *testing.T, s *Service, m domain.Monitor, muteOld bool) core.UsedMonitor {
	t.Helper()
	out, err := s.Use(t.Context(), domain.UserActor("ada"), []string{m.ID}, muteOld)
	must(t, err)
	if len(out) != 1 || out[0].ID != m.ID || out[0].Name != m.Name {
		t.Fatal(out)
	}
	return out[0]
}

func isMuted(t *testing.T, db *store.Store, checkID string) bool {
	t.Helper()
	c, err := db.Check(t.Context(), checkID)
	must(t, err)
	return c.Muted
}

func TestComparisons(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		s := service(t, db, clk)
		add(t, s, job("Another", ""))
		m := imported(t, s, "1", job("Photos", ""))
		kuma := newOther(t, s, "kuma", "Attic")
		read := func() core.Comparison {
			t.Helper()
			list, err := s.Comparisons(t.Context())
			must(t, err)
			if len(list) != 1 || list[0].MonitorID != m.ID || list[0].Kind != "kuma" {
				t.Fatalf("%+v", list)
			}
			return list[0]
		}
		says := func(state domain.CheckState) {
			t.Helper()
			must(t, s.Sink.Record(t.Context(), domain.BuiltinSourceID, "", []domain.Signal{{ExternalKey: m.ID, Name: m.Name, State: state}}))
		}
		if v := read(); v.Other != nil || !v.NoReport || v.State != domain.CheckUnknown || v.DifferSince != nil {
			t.Errorf("before anybody says anything: %+v", v)
		}
		old := kuma.says("1", "Photos", domain.CheckFiring)
		clk.Advance(time.Hour)
		if v := read(); v.Other == nil || v.Other.ID != old.ID || v.Other.Source != "Attic" || v.Other.State != domain.CheckFiring || v.Other.InIncident || v.Other.Muted || v.DifferSince != nil {
			t.Errorf("one of them doesn't know: %+v", v)
		}
		says(domain.CheckOK)
		since := clk.Now()
		clk.Advance(settled - time.Second)
		if v := read(); v.DifferSince != nil || v.State != domain.CheckOK || !v.Since.Equal(since) {
			t.Errorf("they don't look at the same moment: %+v", v)
		}
		clk.Advance(time.Second)
		if v := read(); v.DifferSince == nil || !v.DifferSince.Equal(since) {
			t.Errorf("they say different things: %+v", v)
		}
		says(domain.CheckFiring)
		clk.Advance(time.Hour)
		if v := read(); v.DifferSince != nil {
			t.Errorf("they agree: %+v", v)
		}
		kuma.says("1", "Photos", domain.CheckOK)
		clk.Advance(settled)
		if v := read(); v.DifferSince == nil || !v.DifferSince.Equal(clk.Now().Add(-settled)) {
			t.Errorf("they disagree since the last of them changed: %+v", v)
		}

		// A new rule for everything doesn't have it count, and unmuting it does.
		must(t, db.ReplaceCheckRules(t.Context(), []domain.CheckRule{{MatchName: "*"}}))
		must(t, s.Sink.ApplyRules(t.Context()))
		if read(); !isMuted(t, db, m.CheckID) {
			t.Error("a rule had it count")
		}
		c, err := db.Check(t.Context(), m.CheckID)
		must(t, err)
		c.GraceSeconds = new(int64(5))
		must(t, db.ConfigureCheck(t.Context(), &c))
		read()
		c.Muted = false
		must(t, db.ConfigureCheck(t.Context(), &c))
		if list, err := s.Comparisons(t.Context()); err != nil || len(list) != 0 || reload(t, db, m).Comparing {
			t.Error("it counts, and is still compared:", list, err)
		}
	})
}

func TestUse(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer target.Close()
		kuma := newOther(t, s, "kuma", "Attic")
		m := imported(t, s, "1", httpMonitor(target.URL))
		stays := func(muteOld bool, why string) {
			t.Helper()
			if v := use(t, s, m, muteOld); v.Used || !strings.Contains(v.Note, why) {
				t.Errorf("%+v", v)
			}
			if m = reload(t, db, m); !m.Comparing || !isMuted(t, db, m.CheckID) {
				t.Errorf("%+v", m)
			}
		}
		old := kuma.says("1", "Photos", domain.CheckFiring)
		stays(true, "Firstline doesn't know yet how it is, so nothing would watch this without Uptime Kuma.")
		m.Enabled = false
		_, err := s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		stays(true, "It's switched off")
		m.Enabled = true
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		_, err = s.RunNow(ctx, m.ID)
		must(t, err)
		incident := domain.Incident{Title: "Photos", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &incident))
		must(t, db.LinkCheck(ctx, old.ID, incident.ID))
		stays(true, "part of an open incident")
		if isMuted(t, db, old.ID) {
			t.Error("the old one was muted all the same")
		}
		must(t, db.UnlinkChecks(ctx, incident.ID))
		if v := use(t, s, m, true); !v.Used || v.Note != "" {
			t.Errorf("%+v", v)
		}
		if m = reload(t, db, m); m.Comparing || isMuted(t, db, m.CheckID) || !isMuted(t, db, old.ID) {
			t.Errorf("%+v", m)
		}
		// The other tool still says how it is, and stays quiet about it.
		if c := kuma.says("1", "Photos", domain.CheckOK); !c.Muted {
			t.Error("it's back")
		}
		if v := use(t, s, m, true); v.Used || !strings.Contains(v.Note, "isn't compared with anything any more") {
			t.Errorf("%+v", v)
		}

		// Without the other's, any of them can count at once.
		second := imported(t, s, "2", job("Second", ""))
		if v := use(t, s, second, false); !v.Used || v.Note != "" || isMuted(t, db, second.CheckID) {
			t.Errorf("%+v", v)
		}
		// One that Kuma never told about has nothing to mute, and people have to know.
		third := imported(t, s, "3", web("Third", target.URL))
		_, err = s.RunNow(ctx, third.ID)
		must(t, err)
		if v := use(t, s, third, true); !v.Used || !strings.Contains(v.Note, "Stop it there, or both will alert") {
			t.Errorf("%+v", v)
		}
	})
}

// The certificate has a check of its own, which mustn't alert before its monitor does.
func TestTheCertificateIsComparedToo(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		until := time.Now().Add(2 * 24 * time.Hour)
		clk.Set(time.Now())
		entered, leave := make(chan bool, 1), make(chan bool)
		close(leave)
		server := secure(t, until.AddDate(0, 0, -90), until, func(http.ResponseWriter, *http.Request) {
			entered <- true
			<-leave
		})
		m := imported(t, s, "1", web("Photos", server.URL))
		_, err := s.RunNow(ctx, m.ID)
		must(t, err)
		<-entered
		certificate, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.CertificateKey())
		must(t, err)
		if !certificate.Muted || certificate.State != domain.CheckFiring {
			t.Fatalf("%+v", certificate)
		}
		if v := use(t, s, m, false); !v.Used || isMuted(t, db, certificate.ID) {
			t.Errorf("%+v", v)
		}

		// A probe that began before that could still make it muted, so it doesn't count.
		leave = make(chan bool)
		second := imported(t, s, "2", web("Second", server.URL))
		done := make(chan error)
		go func() { _, err := s.RunNow(ctx, second.ID); done <- err }()
		<-entered
		use(t, s, second, false)
		close(leave)
		if err := <-done; err == nil {
			t.Error("a result from before counts")
		}
		_, err = s.RunNow(ctx, second.ID)
		must(t, err)
		<-entered
		certificate, err = db.CheckByKey(ctx, domain.BuiltinSourceID, second.CertificateKey())
		must(t, err)
		if certificate.Muted {
			t.Error("the certificate stays quiet for good")
		}
	})
}
