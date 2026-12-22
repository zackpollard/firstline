package infisical

import (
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
)

func open(t *testing.T, answer http.HandlerFunc) secretstores.Store {
	t.Helper()
	server := httptest.NewServer(answer)
	t.Cleanup(server.Close)
	rt := integration.NewRuntime(outbound.Client(outbound.Options{NoRedirects: true, Once: true, Timeout: 5 * time.Second}), clock.System, nil)
	st, err := Definition().Open(rt, map[string]string{"address": server.URL + "/", "projectId": "p", "environment": "e", "clientId": "id", "clientSecret": "never-return-login"})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAnswers(t *testing.T) {
	for _, c := range []struct {
		login, answer      string
		check, list, fetch error
		value              string
	}{
		{login: `{}`, check: errLogin, list: errLogin, fetch: errLogin},
		{login: `<html>`, check: errNoAnswer, list: errNoAnswer, fetch: errNoAnswer},
		{login: `{"accessToken":"t"}`, answer: `{}`, list: errNoAnswer},
		{login: `{"accessToken":"t"}`, answer: `{"secrets":[],"secret":{"secretValue":""}}`},
		{login: `{"accessToken":"t"}`, answer: `{"secrets":[],"secret":{"secretValue":"<hidden-by-the-store>","secretValueHidden":true}}`},
		{login: `{"accessToken":"t"}`, answer: `{"secrets":[],"secret":{"secretValue":"long-enough"}}`, value: "long-enough"},
	} {
		st := open(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/login") {
				fmt.Fprint(w, c.login)
				return
			}
			fmt.Fprint(w, c.answer)
		})
		if err := st.Check(t.Context()); !errors.Is(err, c.check) {
			t.Errorf("%s: %v", c.login, err)
		}
		if found, err := st.List(t.Context()); !errors.Is(err, c.list) || len(found) != 0 {
			t.Errorf("%s: %v %v", c.answer, found, err)
		}
		if value, err := st.Fetch(t.Context(), "QUEUE"); !errors.Is(err, c.fetch) || value != c.value {
			t.Errorf("%s: %q %v", c.answer, value, err)
		}
	}
}

// Listing asks for no values, and one store signs in once.
// An account on the European site gets the same refusal as a wrong password when it's sent to the
// other one.
func TestARefusedLoginPointsAtTheAddress(t *testing.T) {
	st := open(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) })
	if err := st.Check(t.Context()); !errors.Is(err, errLogin) || !strings.Contains(err.Error(), "address") {
		t.Error(err)
	}
	for _, f := range Definition().Fields {
		if f.Name == "address" && !strings.Contains(f.Help, "https://eu.infisical.com") {
			t.Error("the form doesn't mention the European site: ", f.Help)
		}
	}
}

func TestQueries(t *testing.T) {
	var asked []string
	st := open(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Method+" "+r.URL.EscapedPath()+" "+r.URL.Query().Get("secretPath")+" "+r.URL.Query().Get("viewSecretValue"))
		fmt.Fprint(w, `{"accessToken":"t","secrets":[{"secretKey":"QUEUE READ"}],"secret":{"secretValue":"long-enough"}}`)
	})
	found, err := st.List(t.Context())
	if err != nil || !slices.Equal(found, []secretstores.StoreKey{{Key: "QUEUE READ"}}) {
		t.Fatal(found, err)
	}
	if _, err := st.Fetch(t.Context(), "QUEUE READ"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"POST /api/v1/auth/universal-auth/login  ", "GET /api/v4/secrets / false", "GET /api/v4/secrets/QUEUE%20READ / "}; !slices.Equal(asked, want) {
		t.Errorf("got %q", asked)
	}
}

// Everything after either of these would be dropped from the address, so the login would go to
// another page.
func TestAddressHasNoEnd(t *testing.T) {
	for _, address := range []string{"https://keys.example/#", "https://keys.example/?"} {
		settings := maps.Clone(Definition().Example)
		settings["address"] = address
		if _, err := Definition().Open(integration.NewRuntime(nil, nil, nil), settings); err == nil {
			t.Error("took", address)
		}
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
		if !errors.Is(err, errLogin) {
			t.Error(err)
		}
	case <-time.After(3 * time.Second):
		t.Error("still reading from a connection that stays open")
	}
	close(hold)
}
