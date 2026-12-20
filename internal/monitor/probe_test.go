package monitor

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

func TestHTTPProbe(t *testing.T) {
	clk := clock.NewFake(storetest.Start)
	s := New(Deps{Clock: clk})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "" {
			t.Error("configured header crossed origin")
		}
		w.WriteHeader(201)
		w.Write([]byte("completed"))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Key") != "private" {
			t.Error("configured header missing")
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, target.URL, http.StatusFound)
		case "/local":
			http.Redirect(w, r, "/ok", http.StatusTemporaryRedirect)
		case "/head":
			if r.Method != "HEAD" {
				t.Error(r.Method)
			}
		default:
			w.Write([]byte(strings.Repeat("x", 32765) + "expected text"))
		}
	}))
	defer origin.Close()
	for _, tc := range []struct {
		path, method string
		statuses     []string
		body         string
		stop, fail   bool
	}{
		{"/ok", "GET", nil, "expected text", false, false},
		{"/ok", "GET", []string{"201", "300-400"}, "", false, true},
		{"/ok", "GET", nil, "missing", false, true},
		{"/local", "GET", []string{"200-204"}, "", false, false},
		{"/redirect", "GET", []string{"201"}, "completed", false, false},
		{"/redirect", "GET", []string{"302"}, "", true, false},
		{"/redirect", "GET", nil, "", true, true},
		{"/head", "HEAD", nil, "", false, false},
	} {
		m := httpMonitor(origin.URL + tc.path)
		m.Config.Method = tc.method
		m.Config.Headers = map[string]string{"X-Key": "private"}
		m.Config.ExpectStatus = tc.statuses
		m.Config.ExpectBody = tc.body
		m.Config.NoRedirects = tc.stop
		must(t, validate(&m))
		err := s.probe(t.Context(), m)
		if (err != nil) != tc.fail {
			t.Errorf("%+v got %v", tc, err)
		}
	}
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsServer.Close()
	m := httpMonitor(tlsServer.URL)
	m.Config.SkipTLSVerify = true
	m.Config.CertDaysLeft = 10
	must(t, validate(&m))
	clk.Set(tlsServer.Certificate().NotAfter.Add(-10 * 24 * time.Hour))
	must(t, s.probe(t.Context(), m))
	clk.Advance(time.Millisecond)
	if err := s.probe(t.Context(), m); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatal(err)
	}
}

func TestTCPProbe(t *testing.T) {
	s := New(Deps{Clock: clock.NewFake(storetest.Start)})
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	m := heartbeat()
	m.Kind = domain.MonitorTCP
	m.Config = domain.MonitorConfig{Address: l.Addr().String()}
	must(t, validate(&m))
	must(t, s.probe(t.Context(), m))
	must(t, l.Close())
	if err := s.probe(t.Context(), m); err == nil {
		t.Fatal("closed TCP port accepted")
	}
}

func TestDNSProbe(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	must(t, err)
	defer conn.Close()
	go serveDNS(conn)
	s := New(Deps{Clock: clock.NewFake(storetest.Start)})
	for _, tc := range []struct {
		kind, expect string
		fail         bool
	}{
		{"A", "192.0.2.1", false}, {"AAAA", "2001:0db8::1", false}, {"CNAME", "ALIAS.example", false}, {"MX", "mail.example.", false}, {"TXT", "a=b", false},
		{"TXT", "A=B", true}, {"A", "192.0.2.2", true}, {"AAAA", "", false}, {"MX", "other.example", true},
	} {
		m := heartbeat()
		m.Kind = domain.MonitorDNS
		m.Config = domain.MonitorConfig{Resolver: conn.LocalAddr().String(), RecordType: tc.kind, ExpectRecord: tc.expect, Hostname: "fl.example."}
		if tc.kind == "CNAME" {
			m.Config.Hostname = "cn.example."
		}
		must(t, validate(&m))
		if err := s.probe(t.Context(), m); (err != nil) != tc.fail {
			t.Errorf("%+v got %v", tc, err)
		}
	}
}

// The test resolver echoes one question and answers it without recursion.
func serveDNS(conn net.PacketConn) {
	records := map[uint16][]byte{
		1: {192, 0, 2, 1}, 28: net.ParseIP("2001:db8::1"),
		5: []byte("\x05alias\x07example\x00"), 15: []byte("\x00\x0a\x04mail\x07example\x00"), 16: []byte("\x03a=b"),
	}
	for {
		buf := make([]byte, 1500)
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		end := 12 + len("\x02fl\x07example\x00") + 4
		if n < end {
			continue
		}
		packet := buf[:end]
		kind := binary.BigEndian.Uint16(packet[end-4:])
		// A CNAME owner cannot also have address records.
		if string(packet[13:15]) == "cn" {
			kind = 5
		}
		data := records[kind]
		copy(packet[2:12], []byte{0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0})
		packet = append(packet, 0xc0, 12, 0, byte(kind), 0, 1, 0, 0, 0, 5, 0, byte(len(data)))
		conn.WriteTo(append(packet, data...), addr)
	}
}

func TestInvalidConfiguration(t *testing.T) {
	for _, tc := range []struct {
		field string
		kind  domain.MonitorKind
		cfg   domain.MonitorConfig
	}{
		{"config.heartbeatGraceSeconds", domain.MonitorHeartbeat, domain.MonitorConfig{HeartbeatGrace: -1}},
		{"config.url", domain.MonitorHTTP, domain.MonitorConfig{URL: "file:///etc/hosts"}},
		{"config.expectStatus", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", ExpectStatus: []string{"500-400"}}},
		{"config.expectStatus", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", ExpectStatus: []string{"abc"}}},
		{"config.certDaysLeft", domain.MonitorHTTP, domain.MonitorConfig{URL: "http://example.org", CertDaysLeft: 5}},
		{"config.headers", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", Headers: map[string]string{"key": "x\ny"}}},
		{"config.address", domain.MonitorTCP, domain.MonitorConfig{Address: "localhost"}},
		{"config.recordType", domain.MonitorDNS, domain.MonitorConfig{Hostname: "internal", RecordType: "NS"}},
		{"config.resolver", domain.MonitorDNS, domain.MonitorConfig{Hostname: "internal", Resolver: "localhost:bad"}},
		{"config.hostname", domain.MonitorDNS, domain.MonitorConfig{}},
		{"config.method", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", Method: "BAD METHOD"}},
		{"config.headers", domain.MonitorHTTP, domain.MonitorConfig{URL: "https://example.org", Headers: map[string]string{"key": "{{secret.setup_token}}"}}},
	} {
		m := heartbeat()
		m.Kind, m.Config = tc.kind, tc.cfg
		err := Validate(&m)
		if invalid, ok := errors.AsType[*domain.InvalidError](err); !ok || invalid.Field != tc.field {
			t.Errorf("want %s, got %v", tc.field, err)
		}
	}
}

type secrets map[string]string

func (s secrets) Secret(_ context.Context, name string) (string, error) { return s[name], nil }
func (s secrets) Ensure(context.Context, string, func() (string, error)) (string, error) {
	return "", nil
}

func TestHeadersCanUseStoredSecrets(t *testing.T) {
	s := &Service{Deps: Deps{Secrets: secrets{"photos_token": "hunter2"}}}
	got, err := s.fillSecrets(t.Context(), map[string]string{"Authorization": "Bearer {{ secret.photos_token }}", "X-Plain": "{{other}}"})
	if err != nil || got["Authorization"] != "Bearer hunter2" || got["X-Plain"] != "{{other}}" {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := s.fillSecrets(t.Context(), map[string]string{"A": "{{secret.missing}}"}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("a missing secret must be named: %v", err)
	}
}

// The runner signing key lets whoever holds it command every runner. The secrets API
// never gives it out, and a header mustn't either.
func TestHeadersCannotSendGeneratedSecrets(t *testing.T) {
	for _, name := range []string{core.SecretRunnerSigningKey, core.SecretVAPIDPrivateKey, core.SecretSetupToken} {
		s := &Service{Deps: Deps{Secrets: secrets{name: "hunter2"}}}
		headers := map[string]string{"X-Key": "{{secret." + name + "}}"}
		if got, err := s.fillSecrets(t.Context(), headers); err == nil {
			t.Errorf("sent %s: %v", name, got)
		}
		m := httpMonitor("https://example.org")
		m.Config.Headers = headers
		if err := validate(&m); err == nil {
			t.Error("accepted", name)
		}
	}
}

func TestMethodIsUpperCase(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" {
			w.WriteHeader(400)
		}
	}))
	defer server.Close()
	m := httpMonitor(server.URL)
	m.Config.Method = "head"
	must(t, validate(&m))
	must(t, New(Deps{Clock: clock.NewFake(storetest.Start)}).probe(t.Context(), m))
}

func TestDNSAsksTheConfiguredResolverForTheExactName(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	must(t, err)
	defer conn.Close()
	// Every name exists here except gone.example itself, like a wildcard under the
	// search domain of the host's resolv.conf.
	go func() {
		for {
			buf := make([]byte, 1500)
			n, addr, err := conn.ReadFrom(buf)
			if err != nil {
				return
			}
			end := 12
			for end < n && buf[end] != 0 {
				end += int(buf[end]) + 1
			}
			end += 5
			packet := buf[:end]
			copy(packet[2:12], []byte{0x81, 0x83, 0, 1, 0, 0, 0, 0, 0, 0})
			if end > 12+len("\x04gone\x07example\x00")+4 {
				packet[3], packet[7] = 0x80, 1
				packet = append(packet, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 5, 0, 4, 192, 0, 2, 1)
			}
			conn.WriteTo(packet, addr)
		}
	}()
	s := New(Deps{Clock: clock.NewFake(storetest.Start)})
	probe := func(name string) error {
		m := heartbeat()
		m.Kind = domain.MonitorDNS
		m.Config = domain.MonitorConfig{Resolver: conn.LocalAddr().String(), Hostname: name}
		must(t, validate(&m))
		return s.probe(t.Context(), m)
	}
	if err := probe("gone.example"); err == nil {
		t.Error("a search domain answered for a name that's gone")
	} else if !strings.Contains(err.Error(), "gone.example on "+conn.LocalAddr().String()) {
		t.Error("the error names another server:", err)
	}
	if err := probe("localhost"); err == nil {
		t.Error("the hosts file answered, and nobody asked the resolver")
	}
}

func TestDNSSaysWhatItFound(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	must(t, err)
	defer conn.Close()
	go serveDNS(conn)
	m := heartbeat()
	m.Kind = domain.MonitorDNS
	m.Config = domain.MonitorConfig{Resolver: conn.LocalAddr().String(), Hostname: "fl.example.", ExpectRecord: "192.0.2.7"}
	must(t, validate(&m))
	err = New(Deps{Clock: clock.NewFake(storetest.Start)}).probe(t.Context(), m)
	if err == nil || !strings.Contains(err.Error(), "192.0.2.1") || !strings.Contains(err.Error(), "192.0.2.7") {
		t.Fatal(err)
	}
}

// Monitors from config files are stored as written, without passing through Create.
func TestProbeFillsInDefaults(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	must(t, err)
	defer conn.Close()
	go serveDNS(conn)
	s := New(Deps{Clock: clock.NewFake(storetest.Start)})
	for _, kind := range []string{"", "a", "txt"} {
		m := domain.Monitor{Kind: domain.MonitorDNS, TimeoutSeconds: 5, Config: domain.MonitorConfig{Hostname: "fl.example.", RecordType: kind, Resolver: conn.LocalAddr().String()}}
		if err := s.probe(t.Context(), m); err != nil {
			t.Errorf("record type %q: %v", kind, err)
		}
	}
	m := domain.Monitor{Kind: domain.MonitorDNS, Config: domain.MonitorConfig{Resolver: "192.0.2.53"}}
	if setDefaults(&m); m.Config.Resolver != "192.0.2.53:53" {
		t.Error(m.Config.Resolver)
	}
}
