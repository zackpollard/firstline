package infisical

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/outbound"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
	"github.com/zackpollard/firstline/internal/requests/secretstores/secretstorestest"
)

func settings(address string) map[string]string {
	return map[string]string{"address": address, "projectId": "p", "environment": "prod", "folder": "diagnostics", "clientId": "id", "clientSecret": "never-return-login"}
}

func connect(t *testing.T, address string) secretstores.Store {
	t.Helper()
	rt := integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: 5 * time.Second}), clock.System, nil)
	st, err := Definition().Open(rt, settings(address))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func open(t *testing.T, answer http.HandlerFunc) secretstores.Store {
	t.Helper()
	server := httptest.NewServer(answer)
	t.Cleanup(server.Close)
	return connect(t, server.URL)
}

// server answers like Infisical does. One before 0.150 doesn't have the newer routes. Both were
// tried with a real one, versions 0.146, 0.154.6 and 0.167.31, and so were the refusals below.
type server struct {
	old   bool
	asked []string
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	s.asked = append(s.asked, r.Method+" "+r.URL.EscapedPath())
	say := func(status int, text string) {
		w.WriteHeader(status)
		fmt.Fprintf(w, `{"reqId":"req-1","statusCode":%d,"message":%q,"error":"Any"}`, status, text)
	}
	path, project, imports := "/api/v4/secrets", q.Get("projectId"), q.Get("includeImports")
	if strings.HasPrefix(r.URL.Path, "/api/v3/") || s.old {
		path, project, imports = "/api/v3/secrets/raw", q.Get("workspaceId"), q.Get("include_imports")
	}
	secret := func(name, value string) string {
		return fmt.Sprintf(`{"secretKey":%q,"secretValue":%q,"secretValueHidden":%v}`, name, value, value == "<hidden-by-infisical>")
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/universal-auth/login" {
		var login struct{ ClientID, ClientSecret string }
		if json.NewDecoder(r.Body).Decode(&login) != nil || login.ClientID != "id" || login.ClientSecret != "never-return-login" {
			say(401, "Invalid credentials")
			return
		}
		fmt.Fprint(w, `{"accessToken":"t","expiresIn":2592000,"tokenType":"Bearer"}`)
		return
	}
	name, one := strings.CutPrefix(r.URL.Path, path+"/")
	switch {
	case r.Method != http.MethodGet || !one && r.URL.Path != path:
		say(404, "Route "+r.Method+":"+r.URL.RequestURI()+" not found")
	case r.Header.Get("Authorization") != "Bearer t":
		say(403, "The provided access token is malformed. Please use a valid token or generate a new one and try again.")
	case project != "p" || q.Get("environment") != "prod" || q.Get("secretPath") != "/diagnostics" || imports != "false" || q.Get("expandSecretReferences") != "false":
		say(422, "the test got other parameters")
	case !one:
		if q.Get("viewSecretValue") != "false" {
			say(422, "a list has no use for values")
			return
		}
		fmt.Fprintf(w, `{"secrets":[%s,%s],"imports":[]}`, secret("QUEUE_READ", "<hidden-by-infisical>"), secret("GRAFANA READ", "<hidden-by-infisical>"))
	case name == "QUEUE_READ" || name == "GRAFANA READ":
		fmt.Fprintf(w, `{"secret":%s}`, secret(name, "value of "+name))
	case name == "HIDDEN":
		fmt.Fprintf(w, `{"secret":%s}`, secret(name, "<hidden-by-infisical>"))
	default:
		say(404, "Secret with name '"+name+"' not found")
	}
}

// Whatever goes wrong after the login is noticed too.
func TestContractWithAService(t *testing.T) {
	for _, old := range []bool{false, true} {
		for _, problem := range secretstorestest.ServiceProblems(Definition(), secretstorestest.Service{
			New: func() http.Handler { return &server{old: old} }, Settings: settings("https://example.invalid"), Key: "QUEUE_READ", Value: "value of QUEUE_READ",
		}) {
			t.Errorf("old=%v: %s", old, problem)
		}
	}
}

// One store signs in once, and finds out once how old the server is.
func TestReadsFromNewAndOldServers(t *testing.T) {
	const login = "POST /api/v1/auth/universal-auth/login"
	for _, c := range []struct {
		old  bool
		want []string
	}{
		{false, []string{login, "GET /api/v4/secrets", "GET /api/v4/secrets/QUEUE_READ", "GET /api/v4/secrets/GRAFANA%20READ", "GET /api/v4/secrets/HIDDEN"}},
		{true, []string{
			login, "GET /api/v4/secrets",
			"GET /api/v3/secrets/raw", "GET /api/v3/secrets/raw/QUEUE_READ", "GET /api/v3/secrets/raw/GRAFANA%20READ", "GET /api/v3/secrets/raw/HIDDEN",
		}},
	} {
		s := &server{old: c.old}
		st := open(t, s.ServeHTTP)
		if err := st.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		found, err := st.List(t.Context())
		if err != nil || !slices.Equal(found, []secretstores.StoreKey{{Key: "QUEUE_READ"}, {Key: "GRAFANA READ"}}) {
			t.Errorf("old=%v: %v %v", c.old, found, err)
		}
		for _, name := range []string{"QUEUE_READ", "GRAFANA READ"} {
			if value, err := st.Fetch(t.Context(), name); err != nil || value != "value of "+name {
				t.Errorf("old=%v: %q %v", c.old, value, err)
			}
		}
		// A login that may only list keys gets a placeholder. It must not pass for the value.
		if value, err := st.Fetch(t.Context(), "HIDDEN"); err != nil || value != "" {
			t.Errorf("old=%v: %q %v", c.old, value, err)
		}
		if !slices.Equal(s.asked, c.want) {
			t.Errorf("old=%v: asked %q", c.old, s.asked)
		}
	}
}

func TestAddresses(t *testing.T) {
	infisical := &server{}
	mux := http.NewServeMux()
	mux.Handle("/", infisical)
	mux.Handle("/tools/keys/", http.StripPrefix("/tools/keys", infisical))
	proxy := httptest.NewServer(mux)
	defer proxy.Close()
	for address, want := range map[string]error{
		"": nil, "/": nil, "/api": nil, "/api/": nil, "/tools/keys": nil, "/tools/keys/": nil, "/tools/keys/api": nil,
		"/projects/jobs/overview": errPath,
	} {
		st := connect(t, proxy.URL+address)
		if err := st.Check(t.Context()); !errors.Is(err, want) {
			t.Errorf("%q: %v", address, err)
		} else if want != nil {
			continue
		}
		if value, err := st.Fetch(t.Context(), "QUEUE_READ"); err != nil || value != "value of QUEUE_READ" {
			t.Errorf("%q: %q %v", address, value, err)
		}
	}
	// Everything after either of these would be dropped, so the login would go to another page.
	for _, address := range []string{"https://keys.example/#", "https://keys.example/?"} {
		settings := maps.Clone(Definition().Example)
		settings["address"] = address
		if _, err := Definition().Open(integration.NewRuntime(nil, nil, nil), settings); err == nil {
			t.Error("took", address)
		}
	}
}

// The messages are Infisical's own.
func TestRefusals(t *testing.T) {
	login := map[string]error{
		`401 {"reqId":"req-1","statusCode":401,"message":"Invalid credentials","error":"UnauthorizedError"}`: errLogin,
		`404 {"message":"No identity with specified client ID was found","error":"NotFound"}`:                errLogin,
		`401 {"message":"This identity auth method is temporarily locked, please try again later"}`:          errLocked,
		`401 {"message":"Access denied due to expired client secret"}`:                                       errUsedUp,
		`401 {"message":"Access denied due to client secret usage limit reached"}`:                           errUsedUp,
		`403 {"message":"You are not allowed to access this resource from the current IP address"}`:          errFrom,
		`403 {"message":"Something new"}`:                                                                errLogin,
		`422 {"message":[{"code":"custom","path":["clientId"]}]}`:                                        errLogin,
		`404 {"message":"Route POST:/x/api/v1/auth/universal-auth/login not found","error":"Not Found"}`: errPath,
		`404 {"title":"Not Found","status":404}`:                                                         secretstores.ErrOther,
		`401 <html>`:                                                                                     secretstores.ErrOther,
		`200 {}`:                                                                                         secretstores.ErrOther,
		`200 <html>`:                                                                                     secretstores.ErrOther,
		`200 {"accessToken":""}`:                                                                         secretstores.ErrOther,
		`200 {"accessToken":["t"]}`:                                                                      secretstores.ErrOther,
	}
	read := map[string]error{
		`403 {"message":"You are not a member of this project with ID p. Please assign this identity to the project with the appropriate permissions, then try again."}`: errMayNot,
		`403 {"message":"You are not allowed to access this resource","error":"You are not member of this project"}`:                                                     errMayNot,
		`403 {"message":"You are not allowed to describeSecret on secrets","details":[],"error":"PermissionDenied"}`:                                                     errMayNot,
		`403 {"message":"You are not allowed to access this resource from the current IP address"}`:                                                                      errFrom,
		`404 {"message":"Folder with path '/diagnostics' in environment 'prod' was not found. Please ensure the environment slug and secret path is correct."}`:          errFolder,
		`404 {"message":"Project with ID 'jobs' not found during bot lookup. Are you sure you are using the correct project ID?"}`:                                       errProject,
		`404 {"message":"Secret with name 'temporarily locked' not found"}`:                                                                                              errKey,
		`400 {"message":"Something new"}`:             errRefused,
		`404 {"message":"Route GET:/api/ not found"}`: errOld,
		`200 {}`: secretstores.ErrOther,
	}
	say := func(w http.ResponseWriter, answer string) {
		var status int
		_, _ = fmt.Sscan(answer, &status)
		w.WriteHeader(status)
		fmt.Fprint(w, answer[4:])
	}
	for answer, want := range login {
		st := open(t, func(w http.ResponseWriter, _ *http.Request) { say(w, answer) })
		if err := st.Check(t.Context()); !errors.Is(err, want) {
			t.Errorf("login, %s: %v", answer, err)
		}
		if _, err := st.List(t.Context()); !errors.Is(err, want) {
			t.Errorf("list, %s: %v", answer, err)
		}
		if value, err := st.Fetch(t.Context(), "QUEUE_READ"); !errors.Is(err, want) || value != "" {
			t.Errorf("fetch, %s: %q %v", answer, value, err)
		}
	}
	for answer, want := range read {
		st := open(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				say(w, `200 {"accessToken":"t"}`)
				return
			}
			say(w, answer)
		})
		if err := st.Check(t.Context()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.List(t.Context()); !errors.Is(err, want) {
			t.Errorf("list, %s: %v", answer, err)
		}
	}
}

// The European cloud and somebody's own server refuse a login of the American one like a wrong
// password.
func TestTheFormSaysWhichAddress(t *testing.T) {
	for _, f := range Definition().Fields {
		if f.Name != "address" {
			continue
		}
		for _, want := range []string{"https://app.infisical.com", "https://eu.infisical.com", "your own server"} {
			if !strings.Contains(f.Help, want) {
				t.Errorf("the help doesn't mention %s: %s", want, f.Help)
			}
		}
	}
	if !strings.Contains(errLogin.Error(), "address") || !strings.Contains(errLogin.Error(), "European") {
		t.Error("a refused login doesn't point at the address:", errLogin)
	}
}

// A server that switches to another protocol keeps the connection open, and nobody may wait
// for a body then.
func TestProtocolSwitch(t *testing.T) {
	hold := make(chan struct{})
	st := open(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		fmt.Fprint(b, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: chat\r\n\r\n")
		_ = b.Flush()
		<-hold
	})
	done := make(chan error, 1)
	go func() { done <- st.Check(t.Context()) }()
	select {
	case err := <-done:
		if !errors.Is(err, secretstores.ErrOther) {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("still reading from a connection that stays open")
	}
	close(hold)
}
