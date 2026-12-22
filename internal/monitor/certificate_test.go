package monitor

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

// The tests sign their own certificates, and Go reads the system's authorities only once.
var authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "monitor")
	if err != nil {
		log.Fatal(err)
	}
	authority.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	authority.cert = &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().AddDate(-1, 0, 0), NotAfter: time.Now().AddDate(1, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, authority.cert, authority.cert, authority.key.Public(), authority.key)
	if err != nil {
		log.Fatal(err)
	}
	file := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0o600); err != nil {
		log.Fatal(err)
	}
	os.Setenv("SSL_CERT_FILE", file)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// secure serves with a certificate that's valid between these two times.
func secure(t *testing.T, from, until time.Time, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: from, NotAfter: until, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	raw, err := x509.CreateCertificate(rand.Reader, leaf, authority.cert, authority.key.Public(), authority.key)
	must(t, err)
	server := httptest.NewUnstartedServer(h)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: authority.key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func TestCertificateHasACheckOfItsOwn(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		must(t, db.ReplaceCheckRules(ctx, []domain.CheckRule{{MatchName: "*", Muted: true}}))
		status := 200
		until := time.Now().Add(40 * 24 * time.Hour).UTC().Truncate(time.Second)
		server := secure(t, until.AddDate(0, 0, -90), until, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		web := httpMonitor(server.URL)
		web.Name, web.FailuresToFire = "Photos", 1
		m, _ := add(t, s, web)
		run := func() {
			t.Helper()
			clk.Advance(time.Second)
			_, err := s.RunNow(ctx, m.ID)
			must(t, err)
		}
		certificate := func() domain.Check {
			t.Helper()
			c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.CertificateKey())
			must(t, err)
			return c
		}
		events := func(do func()) int64 {
			t.Helper()
			before, err := db.LastEventSeq(ctx)
			must(t, err)
			do()
			after, err := db.LastEventSeq(ctx)
			must(t, err)
			return after - before
		}
		clk.Set(until.Add(-15 * 24 * time.Hour))
		run()
		c := certificate()
		if c.Name != "Certificate of Photos" || c.State != domain.CheckOK || c.Muted || c.ComponentID != nil || c.EffectiveImpact() != domain.ImpactDegraded ||
			c.Summary != "Expires on "+until.Format(time.DateOnly) || c.Labels["monitor"] != "Photos" || !c.Derived() {
			t.Fatalf("%+v", c)
		}
		if n := events(run); n != 0 {
			t.Error(n, "events for a certificate that hasn't changed")
		}
		clk.Set(until.Add(-14*24*time.Hour - time.Second))
		status = 503 // which says nothing about the certificate
		run()
		checkState(t, db, c.ID, domain.CheckOK)
		run()
		checkState(t, db, c.ID, domain.CheckFiring)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		if c = certificate(); c.EffectiveImpact() != domain.ImpactDegraded {
			t.Errorf("%+v", c)
		}
		status = 200
		run()
		checkState(t, db, m.CheckID, domain.CheckOK)

		// It goes where its monitor goes.
		m.Name = "Pictures"
		_, err := s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		if c = certificate(); c.Name != "Certificate of Pictures" || c.Labels["monitor"] != "Pictures" || c.State != domain.CheckFiring {
			t.Errorf("%+v", c)
		}
		m.Config.CertWarnDays = new(3)
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		run()
		checkState(t, db, c.ID, domain.CheckOK)
		m.Enabled = false
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		checkState(t, db, c.ID, domain.CheckUnknown)
		m.Enabled, m.Config.CertWarnDays = true, new(0)
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		run()
		if _, err := db.Check(ctx, c.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Error("it's still watched:", err)
		}

		m.Config.CertWarnDays = nil
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		run()
		c = certificate()
		must(t, s.Delete(ctx, domain.System, m.ID))
		if _, err := db.Check(ctx, c.ID); !errors.Is(err, domain.ErrNotFound) {
			t.Error("it outlived its monitor:", err)
		}
	})
}

// An incident's record names its checks, so one of them can't just go.
func TestACertificateFromAnIncidentStays(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		until := time.Now().Add(5 * 24 * time.Hour)
		server := secure(t, until.AddDate(0, 0, -90), until, func(http.ResponseWriter, *http.Request) {})
		m, _ := add(t, s, httpMonitor(server.URL))
		clk.Set(time.Now())
		_, err := s.RunNow(ctx, m.ID)
		must(t, err)
		c, err := db.CheckByKey(ctx, domain.BuiltinSourceID, m.CertificateKey())
		must(t, err)
		inc := domain.Incident{Title: "x", Status: domain.IncidentTriggered, Severity: domain.SeverityMinor, OpenedAt: clk.Now(), ActiveSince: clk.Now()}
		must(t, db.CreateIncident(ctx, &inc))
		must(t, db.JoinIncidentCheck(ctx, inc.ID, c.ID))
		m.Config.CertWarnDays = new(0)
		_, err = s.Update(ctx, domain.System, m, nil, nil)
		must(t, err)
		checkState(t, db, c.ID, domain.CheckUnknown)
	})
}

func TestShortCertificatesDoNotAlwaysWarn(t *testing.T) {
	day := 24 * time.Hour
	for _, tc := range []struct {
		lifetime time.Duration
		days     *int
		want     time.Duration
	}{{90 * day, nil, 14 * day}, {6 * day, nil, 2 * day}, {6 * day, new(5), 5 * day}, {90 * day, new(30), 30 * day}} {
		c := domain.Certificate{NotBefore: storetest.Start, NotAfter: storetest.Start.Add(tc.lifetime)}
		if got := (domain.MonitorConfig{CertWarnDays: tc.days}).Warning(c); got != tc.want {
			t.Errorf("%+v warns %s before", tc, got)
		}
	}
}

func TestProbesLookAgainSooner(t *testing.T) {
	for _, tc := range []struct {
		every, took time.Duration
		failures    int
		want        time.Duration
	}{
		{time.Minute, time.Second, 0, time.Minute},
		{time.Minute, time.Second, 1, 21 * time.Second},
		{time.Minute, 10 * time.Second, 1, 30 * time.Second},
		{time.Minute, 50 * time.Second, 1, time.Minute},
		{time.Minute, time.Second, 16, 21 * time.Second}, // firing for less than five minutes
		{time.Minute, time.Second, 17, time.Minute},
		{10 * time.Second, time.Second, 1, 10 * time.Second},
		{time.Hour, time.Second, 6, 61 * time.Second},
		{time.Hour, time.Second, 7, time.Hour},
	} {
		m := domain.Monitor{IntervalSeconds: int64(tc.every.Seconds()), FailuresToFire: 2, Failures: tc.failures}
		if got := nextProbe(m, storetest.Start, storetest.Start.Add(tc.took)).Sub(storetest.Start); got != tc.want {
			t.Errorf("%+v looks again after %s", tc, got)
		}
	}
}

// The tick that starts a probe can't know that it's going to fail.
func TestTheNextLookIsNotSleptThrough(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		ctx := t.Context()
		s := service(t, db, clk)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }))
		defer server.Close()
		web := httpMonitor(server.URL)
		web.IntervalSeconds = 300
		m, _, err := s.Create(ctx, domain.System, web, core.CheckSettings{})
		must(t, err)
		if next := tick(t, s); !next.Equal(clk.Now().Add(time.Second)) {
			t.Error(next)
		}
		waitForWorkers(t, s)
		clk.Advance(time.Second)
		if next := tick(t, s); !next.Equal(storetest.Start.Add(time.Minute)) {
			t.Error(next)
		}
		clk.Set(storetest.Start.Add(time.Minute))
		tick(t, s)
		waitForWorkers(t, s)
		checkState(t, db, m.CheckID, domain.CheckFiring)
		hours, err := db.MonitorHours(ctx, m.ID, storetest.Start)
		must(t, err)
		if len(hours) != 1 || hours[0].Runs != 2 || hours[0].Failures != 2 {
			t.Error(hours)
		}
	})
}
