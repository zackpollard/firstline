package secretstorestest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/requests/secretstores"
)

// signing signs in before each thing that it does, and is good at that. What's broken comes after it.
type signing struct {
	client integration.HTTP
	cfg    map[string]string
	broken string
}

func (s signing) ask(ctx context.Context, method, path, token string, out any) error {
	later := method == http.MethodGet
	if later && s.broken == "deadline" {
		ctx = context.WithoutCancel(ctx)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg["address"]+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", token)
	res, err := s.client.Do(req)
	if err != nil {
		if later && s.broken == "silence" {
			return nil
		}
		return errors.New("it didn't answer")
	}
	defer res.Body.Close()
	most := int64(1 << 10)
	if later && s.broken == "large" {
		most = 1 << 40
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, most))
	switch {
	case later && s.broken == "status":
	case later && s.broken == "echo" && res.StatusCode != http.StatusOK:
		return errors.New("it said " + string(body))
	case res.StatusCode/100 != 2:
		return errors.New("it refused")
	}
	if later && s.broken == "log" {
		slog.Info("it answered", "with", string(body))
	}
	if later && s.broken == "half" {
		_ = json.Unmarshal(append(body, `"}`...), out)
		return nil
	}
	if err != nil {
		return errors.New("its answer broke off")
	}
	if json.Unmarshal(body, out) != nil && (!later || s.broken != "status") {
		return errors.New("something else answers there")
	}
	return nil
}

func (s signing) get(ctx context.Context, path string, out any) error {
	var auth struct{ Token string }
	if err := s.ask(ctx, http.MethodPost, "/login", s.cfg["token"], &auth); err != nil {
		return err
	}
	if err := s.ask(ctx, http.MethodGet, path, auth.Token, out); err != nil {
		return err
	}
	// Whether this works makes no difference to anybody.
	_ = s.ask(ctx, http.MethodDelete, "/login", auth.Token, &auth)
	return nil
}

func (s signing) Check(ctx context.Context) error {
	var me struct{ Name string }
	return s.get(ctx, "/me", &me)
}

func (s signing) List(ctx context.Context) ([]secretstores.StoreKey, error) {
	var all map[string]string
	err := s.get(ctx, "/all", &all)
	var found []secretstores.StoreKey
	for key, value := range all {
		if s.broken == "shows" {
			key += value
		}
		found = append(found, secretstores.StoreKey{Key: key})
	}
	return found, err
}

func (s signing) Fetch(ctx context.Context, key string) (string, error) {
	var one struct{ Value string }
	err := s.get(ctx, "/"+key, &one)
	if s.broken == "other" {
		return "something else", err
	}
	return one.Value, err
}

func signs(broken string) (secretstores.Definition, Service) {
	d := definition("")
	d.Build = func(rt integration.Runtime, cfg map[string]string) (secretstores.Store, error) {
		return signing{rt.HTTP(), cfg, broken}, nil
	}
	return d, Service{Value: "open-sesame", New: func() http.Handler {
		in := false // it has to be asked in the right order
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.Header.Get("Authorization") == "private-value":
				in = true
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, `{"token":"t"}`)
			case !in || r.Header.Get("Authorization") != "t":
				w.WriteHeader(http.StatusForbidden)
			default:
				fmt.Fprint(w, map[string]string{"/me": `{"name":"Firstline"}`, "/all": `{"1":"open-sesame"}`, "/1": `{"value":"open-sesame"}`}[r.URL.Path])
			}
		})
	}}
}

func TestServiceProblems(t *testing.T) {
	if got := ServiceProblems(signs("")); len(got) > 0 {
		t.Fatal("a good store:", got)
	}
	for broken, want := range map[string]string{
		"status":   "fetching takes status 503 for success, at request 2 of 3",
		"silence":  "fetching takes no answer for success, at request 2 of 3",
		"echo":     "fetching has a credential or an answer in its error",
		"log":      "fetching logs a credential or an answer",
		"half":     "fetching takes an answer that broke off for a whole one, at request 2 of 3",
		"large":    "fetching reads an answer without an end, so it could use up the server's memory, at request 2 of 3",
		"deadline": "fetching goes on after its time is up, at request 2 of 3",
		"shows":    "listing shows a value",
		"other":    "fetching returns something else than the value",
	} {
		t.Run(broken, func(t *testing.T) {
			d, s := signs(broken)
			if got := strings.Join(Problems(d), "\n"); got != "" {
				t.Errorf("that's found without a service: %q", got)
			}
			if s.Only = "fetch"; broken == "shows" {
				s.Only = "list"
			}
			got := strings.Join(ServiceProblems(d, s), "\n")
			if !strings.Contains(got, want) || strings.Contains(got, "request 1 of") || strings.Contains(got, "request 3 of") {
				t.Errorf("got %q", got)
			}
		})
	}
	d, s := signs("")
	s.Key = "2"
	if got := strings.Join(ServiceProblems(d, s), "\n"); !strings.Contains(got, "listing has neither the key") || !strings.Contains(got, "fetching fails with a service that has everything: something else") {
		t.Errorf("got %q", got)
	}
	if s.Only = "check"; len(ServiceProblems(d, s)) > 0 {
		t.Error("it did more than it was asked")
	}
}
