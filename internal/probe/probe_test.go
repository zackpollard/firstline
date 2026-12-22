package probe

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/outbound"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// look returns the problem that a probe finds.
func look(t *testing.T, kind domain.MonitorKind, c domain.MonitorConfig, o Options) string {
	t.Helper()
	o.Timeout = 5 * time.Second
	if o.Now == nil {
		o.Now = time.Now
	}
	return Run(t.Context(), kind, c, o).Problem
}

func TestHTTPProbe(t *testing.T) {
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
		c := domain.MonitorConfig{URL: origin.URL + tc.path, Method: tc.method, ExpectStatus: tc.statuses, ExpectBody: tc.body, NoRedirects: tc.stop}
		problem := look(t, domain.MonitorHTTP, c, Options{Headers: map[string]string{"X-Key": "private"}})
		if (problem != "") != tc.fail {
			t.Errorf("%+v got %s", tc, problem)
		}
	}
	tlsServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer tlsServer.Close()
	c := domain.MonitorConfig{URL: tlsServer.URL, SkipTLSVerify: true, CertDaysLeft: 10}
	now := tlsServer.Certificate().NotAfter.Add(-10 * 24 * time.Hour)
	o := Options{Now: func() time.Time { return now }}
	if problem := look(t, domain.MonitorHTTP, c, o); problem != "" {
		t.Fatal(problem)
	}
	now = now.Add(time.Millisecond)
	if problem := look(t, domain.MonitorHTTP, c, o); !strings.Contains(problem, "certificate") {
		t.Fatal(problem)
	}
}

func TestTCPProbe(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	defer l.Close()
	c := domain.MonitorConfig{Address: l.Addr().String()}
	if problem := look(t, domain.MonitorTCP, c, Options{}); problem != "" {
		t.Fatal(problem)
	}
	must(t, l.Close())
	if look(t, domain.MonitorTCP, c, Options{}) == "" {
		t.Fatal("closed TCP port accepted")
	}
}

func TestDNSProbe(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	must(t, err)
	defer conn.Close()
	go serveDNS(conn)
	for _, tc := range []struct {
		kind, expect string
		fail         bool
	}{
		{"A", "192.0.2.1", false}, {"AAAA", "2001:0db8::1", false}, {"CNAME", "ALIAS.example", false}, {"MX", "mail.example.", false}, {"TXT", "a=b", false},
		{"TXT", "A=B", true}, {"A", "192.0.2.2", true}, {"AAAA", "", false}, {"MX", "other.example", true},
	} {
		c := domain.MonitorConfig{Resolver: conn.LocalAddr().String(), RecordType: tc.kind, ExpectRecord: tc.expect, Hostname: "fl.example."}
		if tc.kind == "CNAME" {
			c.Hostname = "cn.example."
		}
		if problem := look(t, domain.MonitorDNS, c, Options{}); (problem != "") != tc.fail {
			t.Errorf("%+v got %s", tc, problem)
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
	ask := func(name string) string {
		return look(t, domain.MonitorDNS, domain.MonitorConfig{Resolver: conn.LocalAddr().String(), RecordType: "A", Hostname: name}, Options{})
	}
	if problem := ask("gone.example"); problem == "" {
		t.Error("a search domain answered for a name that's gone")
	} else if !strings.Contains(problem, "gone.example on "+conn.LocalAddr().String()) {
		t.Error("the error names another server:", problem)
	}
	if ask("localhost") == "" {
		t.Error("the hosts file answered, and nobody asked the resolver")
	}
}

func TestDNSSaysWhatItFound(t *testing.T) {
	conn, err := net.ListenPacket("udp", "127.0.0.1:0")
	must(t, err)
	defer conn.Close()
	go serveDNS(conn)
	c := domain.MonitorConfig{Resolver: conn.LocalAddr().String(), RecordType: "A", Hostname: "fl.example.", ExpectRecord: "192.0.2.7"}
	problem := look(t, domain.MonitorDNS, c, Options{})
	if !strings.Contains(problem, "192.0.2.1") || !strings.Contains(problem, "192.0.2.7") {
		t.Fatal(problem)
	}
}

func TestPingTakesTheRoundTrip(t *testing.T) {
	result := Run(t.Context(), domain.MonitorPing, domain.MonitorConfig{Hostname: "127.0.0.1"}, Options{Timeout: 5 * time.Second, Now: time.Now})
	if strings.Contains(result.Problem, "ping_group_range") {
		t.Skip(result.Problem)
	}
	if result.Problem != "" || result.LatencyMS > 1000 {
		t.Fatal(result)
	}
}

func TestSilenceIsNamed(t *testing.T) {
	stuck := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stuck }))
	defer server.Close()
	defer close(stuck)
	result := Run(t.Context(), domain.MonitorHTTP, domain.MonitorConfig{URL: server.URL}, Options{Timeout: 50 * time.Millisecond, Now: time.Now})
	if result.Problem != "no answer within 50ms" {
		t.Fatal(result.Problem)
	}
}

// The certificate is that of the address in the monitor, and it shows even when the answer is wrong.
func TestCertificateComesFromTheFirstAnswer(t *testing.T) {
	end := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	_, key, err := ed25519.GenerateKey(nil)
	must(t, err)
	cert := x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour)}
	raw, err := x509.CreateCertificate(rand.Reader, &cert, &cert, key.Public(), key)
	must(t, err)
	end.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}}
	end.StartTLS()
	defer end.Close()
	server := httptest.NewTLSServer(http.RedirectHandler(end.URL, http.StatusFound))
	defer server.Close()
	c := domain.MonitorConfig{URL: server.URL, SkipTLSVerify: true}
	result := Run(t.Context(), domain.MonitorHTTP, c, Options{Timeout: 5 * time.Second, Now: time.Now})
	if result.Problem != "unexpected HTTP status 503" || result.Certificate == nil || !result.Certificate.NotAfter.Equal(server.Certificate().NotAfter) {
		t.Fatal(result)
	}
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer plain.Close()
	away := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer away.Close()
	c.URL = away.URL
	if result := Run(t.Context(), domain.MonitorHTTP, c, Options{Timeout: 5 * time.Second, Now: time.Now, Headers: map[string]string{"X-Key": "private-value"}}); result.Problem == "" || result.Certificate == nil {
		t.Error("a redirect that's refused hid the certificate:", result)
	}
	c.URL = plain.URL
	if result := Run(t.Context(), domain.MonitorHTTP, c, Options{Timeout: 5 * time.Second, Now: time.Now}); result.Problem != "" || result.Certificate != nil {
		t.Error(result)
	}
}

// A browser goes along from https to http. With a login or headers in the request, somebody on the
// way could read what they're for.
func TestRedirectsToPlainHTTP(t *testing.T) {
	asked := 0
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { asked++; _, _ = w.Write([]byte("Welcome")) }))
	defer plain.Close()
	secure := httptest.NewTLSServer(http.RedirectHandler(plain.URL, http.StatusFound))
	defer secure.Close()
	signedIn := strings.Replace(secure.URL, "://", "://ada:private-value@", 1)
	for _, tc := range []struct {
		name, url string
		headers   map[string]string
		problem   string
	}{
		{"nothing to protect", secure.URL, nil, ""},
		{"a header", secure.URL, map[string]string{"X-Key": "private-value"}, "it redirected from https to http"},
		{"a login", signedIn, nil, "it redirected from https to http"},
	} {
		asked = 0
		c := domain.MonitorConfig{URL: tc.url, SkipTLSVerify: true, ExpectBody: "Welcome", CertDaysLeft: 1}
		result := Run(t.Context(), domain.MonitorHTTP, c, Options{Timeout: 5 * time.Second, Now: time.Now, Headers: tc.headers})
		if result.Problem != tc.problem || (asked == 1) != (tc.problem == "") || result.Certificate == nil {
			t.Errorf("%s: %+v, asked %d times", tc.name, result, asked)
		}
	}
}

func TestOnlyAllowedAddressesAreAsked(t *testing.T) {
	asked := 0
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked++ }))
	defer private.Close()
	open := httptest.NewServer(http.RedirectHandler(private.URL, http.StatusFound))
	defer open.Close()
	var saw []string
	o := Options{Allow: func(host, port string) error {
		saw = append(saw, net.JoinHostPort(host, port))
		if u, _ := url.Parse(open.URL); port == u.Port() {
			return nil
		}
		return errors.New("not allowed here")
	}}
	for _, tc := range []struct {
		kind domain.MonitorKind
		c    domain.MonitorConfig
		saw  []string
	}{
		{domain.MonitorHTTP, domain.MonitorConfig{URL: open.URL}, []string{strings.TrimPrefix(open.URL, "http://"), strings.TrimPrefix(private.URL, "http://")}},
		{domain.MonitorHTTP, domain.MonitorConfig{URL: "https://web.example/x"}, []string{"web.example:443"}},
		{domain.MonitorHTTP, domain.MonitorConfig{URL: "http://web.example"}, []string{"web.example:80"}},
		{domain.MonitorTCP, domain.MonitorConfig{Address: "db.example:5432"}, []string{"db.example:5432"}},
		{domain.MonitorPing, domain.MonitorConfig{Hostname: "127.0.0.1"}, []string{"127.0.0.1:"}},
		{domain.MonitorDNS, domain.MonitorConfig{Hostname: "a.example", RecordType: "A", Resolver: "192.0.2.53:53"}, []string{"192.0.2.53:53"}},
		{domain.MonitorDNS, domain.MonitorConfig{Hostname: "a.example", RecordType: "A"}, []string{":"}},
	} {
		saw = nil
		o.Timeout, o.Now = 5*time.Second, time.Now
		if r := Run(t.Context(), tc.kind, tc.c, o); r.NotChecked != "not allowed here" || r.Problem != "" || !slices.Equal(saw, tc.saw) {
			t.Errorf("%s %+v: %+v, asked about %v", tc.kind, tc.c, r, saw)
		}
	}
	if asked != 0 {
		t.Error("a redirect led to an address that isn't allowed")
	}
}

// It says nothing about the host, so that's no outage.
func TestAPingThatTheSystemForbidsIsNoFailure(t *testing.T) {
	defer func() { ping = outbound.Ping }()
	ping = func(context.Context, string) (time.Duration, error) { return 0, outbound.ErrPingRefused }
	r := Run(t.Context(), domain.MonitorPing, domain.MonitorConfig{Hostname: "127.0.0.1"}, Options{Timeout: time.Second, Now: time.Now})
	if r.Problem != "" || !strings.Contains(r.NotChecked, "net.ipv4.ping_group_range") {
		t.Errorf("%+v", r)
	}
}
