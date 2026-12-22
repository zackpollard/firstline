package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/vault"
)

func TestNamedRequest(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		const planted = "hidden-pencil-921"
		app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Key") != planted {
				t.Error("missing key")
			}
			fmt.Fprint(w, "Queue: 123 "+planted)
		}))
		defer app.Close()
		e.Requests = &requests.Service{DB: e.s, Secrets: vault.New(e.s, nil, map[string]string{"read": planted})}
		cfg := requests.Catalog{Secrets: []requests.RequestSecret{{Name: "read", Hosts: []string{app.Listener.Addr().String()}}}, Requests: []requests.Request{{Name: "queue", URL: app.URL, Method: "GET", Description: "Read queue", Headers: map[string]string{"X-Key": "{{secret.read}}"}, Class: domain.ClassRead, Answer: requests.Answer{Text: true}}}}
		_, err := e.Requests.Save(bg, domain.System, requests.Settings{}, cfg)
		must(t, err)
		id := e.call(e.agent(), "request_queue", "{}", domain.CallPendingApproval).CallID
		if text := e.row(id).ApprovalAction(""); !strings.Contains(text, "GET "+app.URL) || !strings.Contains(text, "Header X-Key: [secret read]") || strings.Contains(text, planted) {
			t.Fatal(text)
		}
		grant := map[string]string{}
		if _, err := e.Decide(bg, e.user.ID, id, core.ApprovalDecision{Approve: true, Grant: &grant}); err == nil {
			t.Fatal("widened")
		}
		e.decide(id, core.ApprovalDecision{Approve: true})
		e.tick()
		c := e.settled(id, domain.CallSucceeded)
		if !strings.Contains(c.Output, "Queue: 123 [redacted]") {
			t.Fatal(c.Output)
		}
		id = e.call(e.agent(), "request_queue", "{}", domain.CallPendingApproval).CallID
		cfg.Requests[0].URL += "/other"
		_, err = e.Requests.Save(bg, domain.System, requests.Settings{}, cfg)
		must(t, err)
		if _, err = e.Decide(bg, e.user.ID, id, core.ApprovalDecision{Approve: true}); !isConflict(err, "changed") {
			t.Fatal(err)
		}
		e.tick()
		if e.row(id).Status != domain.CallCancelled {
			t.Fatal("still pending")
		}
	})
}

// slowSecrets lets something happen while a secret is being read.
type slowSecrets struct {
	core.Secrets
	meanwhile func()
	broken    bool
}

func (s *slowSecrets) Secret(context.Context, string) (string, error) {
	s.meanwhile()
	if s.broken {
		return "", errors.New("the vault is locked")
	}
	return "hidden-pencil-921", nil
}

func TestRequestStoppedWhileReadingItsSecret(t *testing.T) {
	for name, c := range map[string]struct {
		meanwhile func(e *env, edit func())
		why       string
	}{
		"edited":  {func(_ *env, edit func()) { edit() }, "the request's settings changed"},
		"denied":  {func(e *env, _ func()) { e.rules(domain.PolicyRule{Effect: domain.EffectDeny}) }, "policy doesn't allow it"},
		"stopped": {func(e *env, _ func()) { e.endRun(domain.RunStopped) }, "a person stopped the responder"},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				var sent atomic.Int32
				app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
				defer app.Close()
				cfg := requests.Catalog{Secrets: []requests.RequestSecret{{Name: "read", Hosts: []string{app.Listener.Addr().String()}}}, Requests: []requests.Request{{Name: "queue", URL: app.URL, Method: "GET", Description: "Read queue", Headers: map[string]string{"X-Key": "{{secret.read}}"}, Class: domain.ClassRead}}}
				save := func() {
					_, err := e.Requests.Save(bg, domain.System, requests.Settings{}, cfg)
					must(t, err)
				}
				e.Requests = &requests.Service{DB: e.s, Secrets: &slowSecrets{meanwhile: func() {
					c.meanwhile(e, func() { cfg.Requests[0].URL += "/other"; save() })
				}}}
				save()
				id := e.call(e.agent(), "request_queue", "{}", domain.CallPendingApproval).CallID
				e.decide(id, core.ApprovalDecision{Approve: true})
				e.tick()
				call := e.settled(id, domain.CallCancelled)
				if sent.Load() != 0 || call.Ran != domain.RanNo || !strings.HasPrefix(call.Output, "This wasn't run, because "+c.why) {
					t.Errorf("sent %d times, ran %s: %s", sent.Load(), call.Ran, call.Output)
				}
			})
		})
	}
}

func TestRequestApprovalsOutliveOtherEdits(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer app.Close()
		host := app.Listener.Addr().String()
		e.Requests = &requests.Service{DB: e.s, Secrets: vault.New(e.s, nil, map[string]string{"read": "hidden-pencil-921", "spare": "hidden-pencil-922"})}
		request := func(name, secret, ask string) requests.Request {
			return requests.Request{Name: name, URL: app.URL + "/{job}", Method: "GET", Description: "Read queue", Headers: map[string]string{"X-Key": "{{secret." + secret + "}}"}, Class: domain.ClassRead, Ask: ask, Args: map[string]requests.Argument{"job": {Description: "Job", Pattern: ".+"}}}
		}
		cfg := requests.Catalog{
			Secrets:  []requests.RequestSecret{{Name: "read", Hosts: []string{host}}, {Name: "spare", Hosts: []string{host}}},
			Requests: []requests.Request{request("queue", "read", "always"), request("mail", "read", "policy"), request("other", "spare", "always")},
		}
		save := func() {
			old, err := e.Requests.Load(bg)
			must(t, err)
			_, err = e.Requests.Save(bg, domain.System, old, cfg)
			must(t, err)
			e.tick()
		}
		save()
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		waiting := e.call(e.agent(), "request_queue", `{"job":"a"}`, domain.CallPendingApproval).CallID
		if text := e.row(waiting).ApprovalAction(""); !strings.HasSuffix(text, "\njob: \"a\"") {
			t.Fatal(text)
		}
		approved := e.call(e.agent(), "request_mail", `{"job":"a"}`, domain.CallPendingApproval).CallID
		e.decide(approved, core.ApprovalDecision{Approve: true, Grant: &map[string]string{"job": ".*"}})
		e.tick()
		e.settled(approved, domain.CallSucceeded)

		cfg.Requests[2].URL += "/new"
		cfg.Secrets[1].Hosts = append(cfg.Secrets[1].Hosts, "new.example")
		save()
		if got := e.row(waiting).Status; got != domain.CallPendingApproval {
			t.Fatal("an unrelated edit withdrew the approval:", got)
		}
		e.call(e.agent(), "request_mail", `{"job":"b"}`, domain.CallSucceeded)

		cfg.Secrets[0].Hosts = append(cfg.Secrets[0].Hosts, "new.example")
		save()
		if got := e.row(waiting).Status; got != domain.CallCancelled {
			t.Fatal("a wider secret kept the approval:", got)
		}
		e.call(e.agent(), "request_mail", `{"job":"c"}`, domain.CallPendingApproval)
	})
}

// A call that policy or a standing approval let through has nobody's approval of its own.
func TestRequestNeedsApprovalOnceItsSecretIsRead(t *testing.T) {
	limit := 1
	allowed := domain.PolicyRule{Effect: domain.EffectAllow, MaxPerIncident: &limit}
	for name, c := range map[string]struct {
		rule      domain.PolicyRule
		grant     bool
		meanwhile func(e *env)
		want      domain.ToolCallStatus
	}{
		"approval withdrawn": {domain.PolicyRule{Effect: domain.EffectAsk}, true, func(e *env) {
			grants, err := e.s.Grants(bg, e.incident.ID)
			must(e.t, err)
			must(e.t, e.s.DeleteGrant(bg, grants[0].ID))
		}, domain.CallCancelled},
		"approval stands":  {domain.PolicyRule{Effect: domain.EffectAsk}, true, func(*env) {}, domain.CallSucceeded},
		"rule changed":     {allowed, false, func(e *env) { e.rules(domain.PolicyRule{Effect: domain.EffectAsk}) }, domain.CallCancelled},
		"person took over": {allowed, false, func(e *env) { e.takeOver() }, domain.CallCancelled},
		"last one allowed": {allowed, false, func(*env) {}, domain.CallSucceeded},
	} {
		t.Run(name, func(t *testing.T) {
			each(t, func(t *testing.T, e *env) {
				var sent atomic.Int32
				app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
				defer app.Close()
				secrets := &slowSecrets{meanwhile: func() {}}
				e.Requests = &requests.Service{DB: e.s, Secrets: secrets}
				_, err := e.Requests.Save(bg, domain.System, requests.Settings{}, requests.Catalog{
					Secrets:  []requests.RequestSecret{{Name: "read", Hosts: []string{app.Listener.Addr().String()}}},
					Requests: []requests.Request{{Name: "retry", URL: app.URL, Method: "POST", Description: "Retry jobs", Headers: map[string]string{"X-Key": "{{secret.read}}"}, Class: domain.ClassOperate, Ask: "policy"}},
				})
				must(t, err)
				e.rules(c.rule)
				if c.grant {
					id := e.call(e.agent(), "request_retry", `{"reason":"stuck"}`, domain.CallPendingApproval).CallID
					e.decide(id, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
					e.tick()
					e.settled(id, domain.CallSucceeded)
				}
				sent.Store(0)
				secrets.meanwhile = func() { c.meanwhile(e) }
				call := e.row(e.call(e.agent(), "request_retry", `{"reason":"stuck"}`, c.want).CallID)
				if c.want == domain.CallSucceeded {
					if sent.Load() != 1 {
						t.Error("not sent")
					}
				} else if sent.Load() != 0 || call.Ran != domain.RanNo || !strings.Contains(call.Output, "a person has to approve it now") {
					t.Errorf("sent %d times, ran %s: %s", sent.Load(), call.Ran, call.Output)
				}
			})
		})
	}
}

// Nothing ticks between the two edits here, so only the version can tell that there were any.
func TestRequestChangedAndPutBack(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer app.Close()
		e.Requests = &requests.Service{DB: e.s}
		cfg := requests.Catalog{Requests: []requests.Request{{Name: "queue", URL: app.URL, Method: "GET", Description: "Read queue", Class: domain.ClassRead, Ask: "policy"}}}
		save := func(next requests.Catalog) {
			old, err := e.Requests.Load(bg)
			must(t, err)
			_, err = e.Requests.Save(bg, domain.System, old, next)
			must(t, err)
		}
		save(cfg)
		e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
		for name, other := range map[string]requests.Catalog{
			"edited":  {Requests: []requests.Request{{Name: "queue", URL: app.URL + "/other", Method: "GET", Description: "Read queue", Class: domain.ClassRead, Ask: "policy"}}},
			"removed": {},
		} {
			id := e.call(e.agent(), "request_queue", "{}", domain.CallPendingApproval).CallID
			e.decide(id, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}})
			e.tick()
			e.settled(id, domain.CallSucceeded)
			save(cfg)
			e.call(e.agent(), "request_queue", "{}", domain.CallSucceeded)

			save(other)
			save(cfg)
			id = e.call(e.agent(), "request_queue", "{}", domain.CallPendingApproval).CallID
			save(other)
			save(cfg)
			if _, err := e.Decide(bg, e.user.ID, id, core.ApprovalDecision{Approve: true}); !isConflict(err, "changed") {
				t.Errorf("%s: approved it anyway: %v", name, err)
			}
			e.tick()
		}
	})
}

// retries offers a request that acts on an app, and counts what the app gets.
func (e *env) retries(ask string, answer http.HandlerFunc) (*slowSecrets, requests.Catalog, *atomic.Int32) {
	e.t.Helper()
	sent := new(atomic.Int32)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		if answer != nil {
			answer(w, r)
		}
	}))
	e.t.Cleanup(app.Close)
	secrets := &slowSecrets{meanwhile: func() {}}
	e.Requests = &requests.Service{DB: e.s, Secrets: secrets}
	cfg := requests.Catalog{
		Secrets:  []requests.RequestSecret{{Name: "key", Hosts: []string{app.Listener.Addr().String()}}},
		Requests: []requests.Request{{Name: "retry", URL: app.URL + "/{job}", Method: "POST", Description: "Retry a job", Headers: map[string]string{"X-Key": "{{secret.key}}"}, Class: domain.ClassOperate, Ask: ask, Args: map[string]requests.Argument{"job": {Description: "Job", Pattern: ".+"}}}},
	}
	_, err := e.Requests.Save(bg, domain.System, requests.Settings{}, cfg)
	must(e.t, err)
	return secrets, cfg, sent
}

const retry = `{"job":"a","reason":"stuck"}`

func TestApprovingARequestThatActs(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		_, cfg, sent := e.retries("always", nil)
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
		for n, history := range []string{"hasn't run on this target", "in the last day: 1.", "in the last day: 2."} {
			if n == 2 { // which makes it no other action
				cfg.Requests[0].Description = "Retry one job"
				old, err := e.Requests.Load(bg)
				must(t, err)
				_, err = e.Requests.Save(bg, domain.System, old, cfg)
				must(t, err)
			}
			id := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
			shown := e.row(id)
			shown.ShowRequest()
			if !shown.Once || string(shown.Args) != `{"job":"a"}` || !strings.HasPrefix(shown.DecisionWhy, domain.RequestApproval) || !strings.Contains(shown.DecisionWhy, history) {
				t.Errorf("%d: once %v, args %s, %s", n, shown.Once, shown.Args, shown.DecisionWhy)
			}
			if _, err := e.Decide(bg, e.user.ID, id, core.ApprovalDecision{Approve: true, Grant: &map[string]string{}}); err == nil || e.row(id).Status != domain.CallPendingApproval {
				t.Error("approved for longer:", err)
			}
			e.decide(id, core.ApprovalDecision{Approve: true})
			e.tick()
			e.settled(id, domain.CallSucceeded)
			if int(sent.Load()) != n+1 {
				t.Fatal("sent", sent.Load())
			}
		}
		if out := e.call(e.agent(), "get_incident", ``, domain.CallSucceeded); !strings.Contains(out.Output, `"job": "a"`) || strings.Contains(out.Output, `"_`) {
			t.Error("the responder sees arguments that aren't its own:", out.Output)
		}
	})
}

// What a call says about whether it ran is what the responder goes by before it asks again.
func TestHowARequestEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		answer    http.HandlerFunc
		meanwhile func(*env)
		status    domain.ToolCallStatus
		ran       domain.ToolRan
		says      string
		sent      int32
	}{
		"done":     {nil, nil, domain.CallSucceeded, domain.RanYes, "HTTP 200", 1},
		"an error": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, nil, domain.CallFailed, domain.RanYes, "HTTP 500", 1},
		"no answer": {func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, nil,
			domain.CallFailed, domain.RanUnknown, "It may have run", 1},
		"no secret":     {nil, func(e *env) { e.Requests.Secrets.(*slowSecrets).broken = true }, domain.CallFailed, domain.RanNo, "could not read secret key", 0},
		"no permission": {nil, func(e *env) { e.rules(domain.PolicyRule{Effect: domain.EffectDeny}) }, domain.CallCancelled, domain.RanNo, "policy doesn't allow it any more", 0},
	} {
		for _, approved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, approved %v", name, approved), func(t *testing.T) {
				each(t, func(t *testing.T, e *env) {
					secrets, _, sent := e.retries("policy", tc.answer)
					secrets.meanwhile = func() {
						if tc.meanwhile != nil {
							tc.meanwhile(e)
						}
					}
					var call domain.ToolCall
					if approved {
						e.rules(domain.PolicyRule{Effect: domain.EffectAsk})
						id := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
						e.decide(id, core.ApprovalDecision{Approve: true})
						e.tick()
						call = e.settled(id, tc.status)
					} else {
						e.rules(domain.PolicyRule{Effect: domain.EffectAllow})
						out := e.call(e.agent(), "request_retry", retry, tc.status)
						if call = e.row(out.CallID); out.Ran != call.Ran || out.IsError != (tc.status != domain.CallSucceeded) {
							t.Errorf("the responder hears %+v", out)
						}
					}
					if call.Ran != tc.ran || !strings.Contains(call.Output, tc.says) || sent.Load() != tc.sent {
						t.Errorf("ran %s, sent %d times: %s", call.Ran, sent.Load(), call.Output)
					}
				})
			})
		}
	}
}

func TestLimitsOnRequests(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		secrets, _, sent := e.retries("policy", nil)
		two := 2
		e.rules(domain.PolicyRule{Effect: domain.EffectAllow, MaxPerIncident: &two})
		// The second one comes in on another replica while the first still reads its secret.
		other := e.fresh()
		other.Requests = &requests.Service{DB: e.s, Secrets: &slowSecrets{meanwhile: func() {}}}
		secrets.meanwhile = func() {
			secrets.meanwhile = func() {}
			out, err := other.Invoke(bg, e.agent(), "request_retry", json.RawMessage(`{"job":"b","reason":"stuck"}`))
			if err != nil || out.Status != domain.CallSucceeded {
				t.Error(out, err)
			}
		}
		e.call(e.agent(), "request_retry", retry, domain.CallSucceeded)
		out := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval)
		if sent.Load() != 2 || !strings.Contains(e.row(out.CallID).DecisionWhy, "2") {
			t.Error(sent.Load(), e.row(out.CallID).DecisionWhy)
		}
		e.decide(out.CallID, core.ApprovalDecision{Approve: true})
		e.tick()
		e.settled(out.CallID, domain.CallSucceeded)

		three := 3
		e.settings.maxActions = &three
		if out := e.call(e.agent(), "request_retry", retry, domain.CallDenied); !strings.Contains(out.Output, "action limit") || sent.Load() != 3 {
			t.Error(out.Output, sent.Load())
		}
	})
}

func TestTwoReplicasSendARequestOnce(t *testing.T) {
	each(t, func(t *testing.T, e *env) {
		_, _, sent := e.retries("always", nil)
		other := e.fresh()
		other.Requests = e.Requests
		for n := range int32(5) {
			id := e.call(e.agent(), "request_retry", retry, domain.CallPendingApproval).CallID
			e.decide(id, core.ApprovalDecision{Approve: true})
			errs := make(chan error)
			for _, s := range []*Service{e.Service, other} {
				go func() { _, err := s.Tick(bg); errs <- err }()
			}
			must(t, <-errs)
			must(t, <-errs)
			e.settled(id, domain.CallSucceeded)
			if sent.Load() != n+1 {
				t.Fatalf("sent %d times, want %d", sent.Load(), n+1)
			}
		}
	})
}
