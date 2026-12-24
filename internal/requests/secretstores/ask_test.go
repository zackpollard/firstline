package secretstores

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
)

const secret = "never-repeat-this"

var errNo = errors.New("it said no")

// question asks like a store does, and holds every error to the rule that it repeats nothing.
func question(ctx context.Context, t *testing.T, client integration.HTTP, address string) error {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/path?"+secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct{ Name string }
	err = Ask(client, req, &out, func(int, []byte) error { return errNo })
	if err == nil && out.Name != "queue" {
		t.Errorf("read %q", out.Name)
	}
	if err != nil && (strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), strings.Split(address, "://")[1])) {
		t.Errorf("it repeats an address or an answer: %v", err)
	}
	return err
}

func client() *http.Client {
	return outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: 5 * time.Second})
}

func TestAskSaysWhatIsWrong(t *testing.T) {
	big := `{"name":"` + strings.Repeat("x", most) + `"}`
	for _, c := range []struct {
		status     int
		to, answer string
		want       error
	}{
		{status: 200, answer: `{"name":"queue"}`},
		{status: 200, answer: `<html>` + secret, want: ErrOther},
		{status: 200, answer: `["` + secret + `"]`, want: ErrOther},
		{status: 200, answer: big, want: ErrLarge},
		{status: 200, answer: `{"name":"queue","more":[` + strings.Repeat("{},", mostValues/3) + `{}]}`}, // that's two for each {}
		{status: 200, answer: `{"name":"queue","more":[` + strings.Repeat("{},", mostValues/2) + `{}]}`, want: ErrLarge},
		{status: 200, answer: `{"name":"queue","more":[` + strings.Repeat("0,", mostValues) + `0]}`, want: ErrLarge},
		{status: 200, answer: `{"name":"queue","more":[` + strings.Repeat("[[]],", mostValues/3) + `[]]}`, want: ErrLarge},
		{status: 403, answer: `{"message":[` + strings.Repeat("0,", mostValues) + `0]}`, want: ErrLarge},
		{status: 200, answer: ``, want: ErrOther},
		{status: 301, to: "https://127.0.0.1/path", want: errHTTPS},
		{status: 302, to: "https://login.example.invalid/?back=" + secret, want: errMoved},
		{status: 302, to: "/login", want: errMoved},
		{status: 304, want: errMoved},
		{status: 400, answer: "Client sent an HTTP request to an HTTPS server.\n", want: errHTTPS},
		{status: 400, answer: "<center>The plain HTTP request was sent to HTTPS port</center>", want: errHTTPS},
		{status: 400, answer: `{"message":"` + secret + `"}`, want: errNo},
		{status: 401, answer: `{"message":"` + secret + `"}`, want: errNo},
		{status: 401, answer: `<h1>Sign in first</h1>`, want: ErrOther},
		{status: 404, answer: "404 page not found\n", want: ErrOther},
		{status: 429, answer: secret, want: errBusy},
		{status: 429, answer: `{}`, want: errBusy},
		{status: 502, answer: "<html>Bad gateway</html>", want: errBroken},
		{status: 503, answer: `{"message":"` + secret + `"}`, want: errBroken},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if c.to != "" {
				w.Header().Set("Location", c.to)
			}
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.answer)
		}))
		if err := question(t.Context(), t, client(), server.URL); !errors.Is(err, c.want) {
			t.Errorf("%d %.40s: %v", c.status, c.answer, err)
		}
		server.Close()
	}
}

func TestRoot(t *testing.T) {
	for address, want := range map[string]string{
		"https://keys.example":           "https://keys.example",
		"https://keys.example/":          "https://keys.example",
		"https://keys.example/api":       "https://keys.example",
		"https://keys.example:8443/api/": "https://keys.example:8443",
		"https://keys.example/tools/api": "https://keys.example/tools",
		"https://keys.example/myapi":     "https://keys.example/myapi",
		// a server can have that name
		"http://api":      "http://api",
		"http://api/":     "http://api",
		"http://api:8080": "http://api:8080",
		"http://api/api":  "http://api",
	} {
		if got := Root(address, "/api"); got != want {
			t.Errorf("%s: %s", address, got)
		}
	}
}

func TestAskSaysWhyNobodyAnswers(t *testing.T) {
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free.Close()
	// trusting is a client that knows the authority, with something else wrong.
	trusting := func(change func(*tls.Config)) *http.Client {
		c := server.Client()
		transport := c.Transport.(*http.Transport).Clone()
		change(transport.TLSClientConfig)
		return &http.Client{Transport: transport}
	}
	for name, c := range map[string]struct {
		client  integration.HTTP
		address string
		want    error
	}{
		"a certificate from somebody's own authority": {client(), server.URL, errAuthority},
		"a certificate for another name":              {trusting(func(c *tls.Config) { c.ServerName = "other.example.invalid" }), server.URL, errOtherName},
		"a certificate that has expired":              {trusting(func(c *tls.Config) { c.Time = func() time.Time { return time.Now().AddDate(200, 0, 0) } }), server.URL, errCert},
		"HTTPS at a plain port":                       {client(), strings.Replace(plain.URL, "http:", "https:", 1), errPlain},
		"plain HTTP at a port for HTTPS":              {client(), strings.Replace(server.URL, "https:", "http:", 1), errHTTPS},
		"a port that nobody listens on":               {client(), "http://" + free.Addr().String(), errClosed},
		"a name that nobody has": {
			broken{&net.DNSError{Err: "no such host", Name: secret, IsNotFound: true}}, "http://vault.example.invalid", errName,
		},
		"a line that breaks": {broken{errors.New(secret)}, "http://vault.example.invalid", errSilent},
	} {
		t.Run(name, func(t *testing.T) {
			if err := question(t.Context(), t, c.client, c.address); !errors.Is(err, c.want) {
				t.Error(err)
			}
		})
	}
}

type broken struct{ err error }

func (b broken) Do(*http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("Get %q: %w", secret, b.err)
}

func TestAskStopsWaiting(t *testing.T) {
	end := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/half") {
			fmt.Fprint(w, `{"name":`)
			w.(http.Flusher).Flush()
		}
		<-end
	}))
	defer server.Close()
	defer close(end)
	for _, path := range []string{"", "/half"} {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		if err := question(ctx, t, client(), server.URL+path); !errors.Is(err, errSlow) {
			t.Errorf("%q: %v", path, err)
		}
		cancel()
	}
}

// In a container, localhost is where Firstline is. Whatever answers there isn't the store.
func TestAskWarnsAboutLocalhost(t *testing.T) {
	const hint = "localhost is that container"
	for _, c := range []struct {
		address string
		err     error
		warns   bool
	}{
		{"http://localhost:8080", ErrOther, true},
		{"http://127.0.0.1:8080", ErrOther, true},
		{"http://[::1]:8080", ErrOther, true},
		{"http://localhost:8080", errNo, false},
		{"http://192.0.2.10:8080", ErrOther, false},
		{"http://keys.example.invalid", ErrOther, false},
	} {
		answer := "<html>"
		if errors.Is(c.err, errNo) {
			answer = "{}"
		}
		said := question(t.Context(), t, answers{404, answer}, c.address)
		if !errors.Is(said, c.err) || strings.Contains(said.Error(), hint) != c.warns {
			t.Errorf("%s: %v", c.address, said)
		}
	}
}

type answers struct {
	status int
	body   string
}

func (a answers) Do(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: a.status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(a.body)), Request: r}, nil
}
