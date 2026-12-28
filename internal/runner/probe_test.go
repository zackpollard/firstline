package runner

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func TestMonitorsStayWithinTheNetworkList(t *testing.T) {
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("it tried to sign in")
		}
		if to := r.URL.Query().Get("to"); to != "" {
			http.Redirect(w, r, to, http.StatusFound)
		}
	}))
	defer inside.Close()
	outside := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("asked an address that isn't listed") }))
	defer outside.Close()
	listed, other := inside.Listener.Addr().String(), outside.Listener.Addr().String()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := listener.Addr().String()
	listener.Close()
	h := testHost(t, "monitors: true\nnetwork: ['"+listed+"', '"+closed+"']")
	c, err := loadConfig(h.configFile)
	if err != nil {
		t.Fatal(err)
	}
	signedIn := strings.Replace(inside.URL, "://", "://admin:private-value@", 1)
	get := func(url string) domain.MonitorConfig { return domain.MonitorConfig{URL: url, Method: "GET"} }
	for name, tc := range map[string]struct {
		kind                domain.MonitorKind
		config              domain.MonitorConfig
		problem, notChecked string
	}{
		"answers":            {domain.MonitorHTTP, get(inside.URL), "", ""},
		"sends on to itself": {domain.MonitorHTTP, get(inside.URL + "?to=/"), "", ""},
		"is down":            {domain.MonitorTCP, domain.MonitorConfig{Address: closed}, "refused", ""},
		"isn't listed":       {domain.MonitorHTTP, get(outside.URL), "", other + " isn't on the network list"},
		"tcp":                {domain.MonitorTCP, domain.MonitorConfig{Address: other}, "", other + " isn't on the network list"},
		"redirect":           {domain.MonitorHTTP, get(inside.URL + "?to=" + outside.URL), "", other + " isn't on the network list"},
		"system resolver":    {domain.MonitorDNS, domain.MonitorConfig{Hostname: "photos.internal", RecordType: "A"}, "", "resolver"},
		"other resolver":     {domain.MonitorDNS, domain.MonitorConfig{Hostname: "photos.internal", RecordType: "A", Resolver: other}, "", other + " isn't on the network list"},
		"ping":               {domain.MonitorPing, domain.MonitorConfig{Hostname: "192.0.2.1"}, "", "192.0.2.1 isn't on the network list"},
		"headers":            {domain.MonitorHTTP, domain.MonitorConfig{URL: inside.URL, Method: "GET", Headers: map[string]string{"X": "y"}}, "", "headers"},
		"login":              {domain.MonitorHTTP, get(signedIn), "", "can't sign in"},
		"redirect to login":  {domain.MonitorHTTP, get(inside.URL + "?to=" + signedIn), "", "can't sign in"},
		"method":             {domain.MonitorHTTP, domain.MonitorConfig{URL: inside.URL, Method: "DELETE"}, "", "GET or HEAD"},
	} {
		r := c.probe(t.Context(), runnerproto.Probe{Kind: tc.kind, Config: tc.config, TimeoutSeconds: 5}, clock.System.Now)
		for _, got := range [][2]string{{r.Problem, tc.problem}, {r.NotChecked, tc.notChecked}} {
			if !strings.Contains(got[0], got[1]) || got[1] == "" && got[0] != "" && r.NotChecked == "" {
				t.Errorf("%s: %+v", name, r)
			}
		}
		if (r.NotChecked != "") != (tc.notChecked != "") {
			t.Errorf("%s: %+v", name, r)
		}
	}
	// A ping has no port, so it only needs the host.
	if err := c.allowsProbe("127.0.0.1", ""); err != nil {
		t.Error(err)
	}
	c.Monitors = false
	if r := c.probe(t.Context(), runnerproto.Probe{Kind: domain.MonitorHTTP, Config: get(inside.URL)}, clock.System.Now); r.NotChecked == "" {
		t.Error("checked although the host doesn't allow it")
	}
}

func TestMonitorsAreOffUnlessAllowed(t *testing.T) {
	for yaml, want := range map[string]bool{"network: ['nas:80']": false, "monitors: false": false, "monitors: true": true} {
		v, err := testHost(t, yaml).capabilities(false)
		if err != nil || slices.Contains(v.Tools, runnerproto.Monitors) != want {
			t.Error(yaml, v, err)
		}
	}
}

func TestProbesThatARunnerRefuses(t *testing.T) {
	e := enrolledClient(t)
	put(t, e.host.configFile, "monitors: true")
	ask := func(args string, timeout time.Duration) runnerproto.Call {
		call := runnerproto.Call{ID: "one", Tool: runnerproto.Monitors, Class: domain.ClassRead, Args: []byte(args), Deadline: e.clk.Now().Add(timeout)}
		call.Sign(e.core, "host")
		return call
	}
	args, err := json.Marshal(runnerproto.Probe{Kind: domain.MonitorTCP, Config: domain.MonitorConfig{Address: "nas:22"}, TimeoutSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	for why, call := range map[string]runnerproto.Call{
		"network": ask(string(args), time.Minute),
		"clocks":  ask(string(args), -time.Second),
		"too old": ask(`{"kind":"tcp","config":{"address":"nas:22","startTls":true}}`, time.Minute),
	} {
		if r := e.look(t.Context(), call); !strings.Contains(r.NotChecked, why) {
			t.Errorf("%s: %+v", why, r)
		}
	}

	// Without the server's signature it isn't even answered.
	forged := ask(string(args), time.Minute)
	forged.Args = append(forged.Args, ' ')
	e.probe(t.Context(), nil, forged)
	e.workers.Wait()
	if !strings.Contains(e.log.String(), "not signed") {
		t.Error(e.log.String())
	}
}
