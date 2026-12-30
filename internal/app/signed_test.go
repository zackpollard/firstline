package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/passkey/passkeytest"
	"github.com/zackpollard/firstline/internal/plugin/content"
	plugins "github.com/zackpollard/firstline/internal/plugin/service"
	"github.com/zackpollard/firstline/internal/requests"
	"github.com/zackpollard/firstline/internal/tools"
)

// question is what a refused request asks somebody's passkey, or nil if it didn't.
func question(w *httptest.ResponseRecorder) *auth.PasskeyAsk {
	var no struct{ Passkey *auth.PasskeyAsk }
	if w.Code != http.StatusForbidden || json.Unmarshal(w.Body.Bytes(), &no) != nil {
		return nil
	}
	return no.Passkey
}

func answerTo(d *passkeytest.Device, q *auth.PasskeyAsk) string {
	client, data, signature := d.Use(q.Challenge)
	raw, _ := json.Marshal(map[string]any{"id": q.ID, "key": d.ID, "clientData": client, "authData": data, "signature": signature})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// confirm sends a request, and again with what a passkey signed for it.
func (b *browser) confirm(d *passkeytest.Device, method, path string, body, out any) *httptest.ResponseRecorder {
	b.s.t.Helper()
	w := b.call(method, path, body, nil)
	q := question(w)
	if q == nil {
		b.s.t.Fatalf("%s %s asks for no passkey: %d %s", method, path, w.Code, w.Body)
	}
	b.answer = answerTo(d, q)
	return b.call(method, path, body, out)
}

// signing is a browser of somebody who confirms with their passkey.
func (s *server) signing(session string) (*browser, *passkeytest.Device) {
	s.t.Helper()
	b, d := s.browser(session), passkeytest.New(here)
	b.add(d)
	if w := b.confirm(d, "PUT", "/me/passkeys/approvals", map[string]bool{"on": true}, nil); w.Code != http.StatusNoContent {
		s.t.Fatal(w.Code, w.Body)
	}
	return b, d
}

func (s *server) tools() *tools.Service {
	for _, t := range s.app.tickers {
		if v, ok := t.(*tools.Service); ok {
			return v
		}
	}
	s.t.Fatal("no tools")
	return nil
}

// restarts is a request that restarts something for real, and how often it did.
func (s *server) restarts() (catalog requests.Catalog, sent *atomic.Int32) {
	s.t.Helper()
	sent = new(atomic.Int32)
	app := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sent.Add(1) }))
	s.t.Cleanup(app.Close)
	return requests.Catalog{Requests: []requests.Request{{Name: "restart", Description: "Restart the app", Method: "POST", URL: app.URL + "/restart",
		Class: domain.ClassOperate, Ask: "policy"}}, Secrets: []requests.RequestSecret{}, Stores: []requests.SecretStore{}}, sent
}

func (s *server) save(b *browser, d *passkeytest.Device, catalog requests.Catalog) {
	s.t.Helper()
	w := b.call("GET", "/requests", nil, nil)
	b.version = w.Header().Get("ETag")
	send := b.call
	if d != nil {
		send = func(method, path string, body, out any) *httptest.ResponseRecorder {
			return b.confirm(d, method, path, body, out)
		}
	}
	if w := send("PUT", "/requests", catalog, nil); w.Code != http.StatusOK {
		s.t.Fatal(w.Code, w.Body)
	}
	b.version = ""
}

func TestWhatGetsAsked(t *testing.T) {
	type row struct {
		method, path string
		body         any
	}
	type obj = map[string]any
	servers(t, func(s *server) {
		ctx := s.t.Context()
		grace, _ := s.person("grace@example.com", domain.RoleAdmin)
		sam, _ := s.person("sam@example.com", domain.RoleViewer)
		_, theirs := s.person("linus@example.com", domain.RoleAdmin)
		_, secret, err := s.app.auth.CreateToken(ctx, domain.UserActor(s.admin.ID), "script", domain.ScopeAdmin, nil)
		must(s.t, err)
		signs, _ := s.signing(s.cookie)
		doesnt := s.browser(theirs)
		doesnt.add(passkeytest.New(here)) // having one asks for nothing yet
		script := s.browser("")
		script.token = secret

		names := 0
		monitor := func(config obj) obj {
			names++
			return obj{"name": fmt.Sprint("Web ", names), "kind": "http", "config": config, "enabled": false, "intervalSeconds": 60, "timeoutSeconds": 5, "failuresToFire": 1}
		}
		hook := func(kind string) obj {
			return obj{"name": "Phone", "kind": kind, "config": obj{"url": "http://127.0.0.1:1/stop", "server": "http://127.0.0.1:1", "topic": "x"}}
		}
		var watched, posting struct{ Monitor domain.Monitor }
		doesnt.call("POST", "/monitors", monitor(obj{"url": "http://127.0.0.1:1"}), &watched)
		doesnt.call("POST", "/monitors", monitor(obj{"url": "http://127.0.0.1:1", "method": "POST"}), &posting)
		var incident domain.Incident
		doesnt.call("POST", "/incidents", obj{"title": "Photos are down", "severity": "minor"}, &incident)
		channel := domain.Channel{UserID: s.admin.ID, Name: "Phone", Kind: "ntfy", Enabled: true}
		must(s.t, s.app.store.PutChannel(ctx, &channel))
		var keys []domain.Passkey
		signs.call("GET", "/me/passkeys", nil, &keys)
		key := keys[0]

		asked := []row{
			{"POST", "/users", obj{"name": "Eve", "email": "eve@example.com", "role": "viewer"}},
			{"PATCH", "/users/" + sam.ID, obj{"name": "Samuel"}},
			{"DELETE", "/users/" + sam.ID + "/sso", nil},
			{"DELETE", "/users/" + sam.ID + "/passkeys", nil},
			{"POST", "/tokens", obj{"name": "backup", "scope": "read"}},
			{"POST", "/me/passkeys/options", nil},
			{"DELETE", "/me/passkeys/" + key.ID, nil},
			{"PUT", "/policy/rules", []obj{}},
			{"PUT", "/settings/responder", obj{}},
			{"PUT", "/settings/publish", obj{}},
			{"POST", "/mcp-servers", obj{"name": "Wiki", "slug": "wiki", "url": "https://wiki.example.com/mcp", "class": "read"}},
			{"PUT", "/mcp-servers/mcp_1", obj{"name": "Wiki", "slug": "wiki", "url": "https://wiki.example.com/mcp", "class": "read"}},
			{"PUT", "/requests", obj{"requests": []obj{}, "secrets": []obj{}, "secretStores": []obj{}}},
			{"POST", "/requests/restart/try", obj{"args": obj{}, "revision": "1"}},
			{"PUT", "/secrets/monitor", obj{"value": "s3cret"}},
			{"POST", "/repositories", obj{"name": "infra", "url": "https://git.example.com/infra.git", "branch": "main"}},
			{"PUT", "/repositories/rpo_1", obj{"name": "infra", "url": "https://git.example.com/infra.git", "branch": "main"}},
			{"POST", "/github-app/convert", obj{"code": "x", "state": "y"}},
			{"POST", "/github-app/install", obj{"installation": 1}},
			{"POST", "/github-app/check", nil},
			{"POST", "/runner-tokens", obj{"name": "web-1"}},
			{"POST", "/monitors", monitor(obj{"url": "http://127.0.0.1:1/stop", "method": "post"})},
			{"POST", "/monitors", monitor(obj{"url": "http://127.0.0.1:1", "headers": obj{"Authorization": "Bearer {{secret.app}}"}})},
			{"PUT", "/monitors/" + watched.Monitor.ID, monitor(obj{"url": "http://127.0.0.1:1/stop", "method": "DELETE"})},
			{"POST", "/monitors/import", obj{"kind": "kuma", "monitors": []obj{
				{"key": "1", "theirName": "a", "name": "a", "kind": "http", "enabled": false, "config": obj{"url": "http://127.0.0.1:1"}},
				{"key": "2", "theirName": "b", "name": "b", "kind": "http", "enabled": false, "config": obj{"url": "http://127.0.0.1:1", "method": "PUT"}},
			}}},
			{"POST", "/webhooks", obj{"url": "https://example.com/hook"}},
			{"POST", "/users/" + s.admin.ID + "/channels", hook("webhook")},
			{"POST", "/users/" + grace.ID + "/channels", hook("ntfy")},
			{"PUT", "/channels/" + channel.ID, hook("ntfy")},
		}
		signs.version, doesnt.version, script.version = `"1"`, `"1"`, `"1"` // some of them want one
		for _, r := range asked {
			w := signs.call(r.method, r.path, r.body, nil)
			q := question(w)
			if q == nil {
				s.t.Errorf("%s %s asks for nothing: %d %s", r.method, r.path, w.Code, w.Body)
				continue
			}
			if !strings.HasSuffix(q.Action, "\n"+r.method+" /api/v1"+r.path) || q.Why != "" || len(q.Keys) != 1 {
				s.t.Errorf("%s %s: %+v", r.method, r.path, q)
			}
		}
		// Nothing of that has happened.
		users, err := s.app.store.Users(ctx)
		must(s.t, err)
		after, err := s.app.store.User(ctx, sam.ID)
		must(s.t, err)
		if len(users) != 4 || after.Name != sam.Name {
			s.t.Errorf("%d people, and Sam is %q", len(users), after.Name)
		}
		monitors, err := s.app.store.Monitors(ctx)
		must(s.t, err)
		tokens, err := s.app.store.APITokens(ctx)
		must(s.t, err)
		if len(monitors) != 2 || len(tokens) != 1 {
			s.t.Errorf("%d monitors and %d tokens", len(monitors), len(tokens))
		}

		quietly := []row{
			{"PATCH", "/me", obj{"name": "Ada"}},
			{"PATCH", "/me/passkeys/" + key.ID, obj{"name": "Laptop"}},
			{"POST", "/monitors", monitor(obj{"url": "http://127.0.0.1:1", "method": "head"})},
			{"PUT", "/monitors/" + posting.Monitor.ID, monitor(obj{"url": "http://127.0.0.1:1"})},
			{"POST", "/monitors/" + watched.Monitor.ID + "/run", nil},
			{"PUT", "/channels/" + channel.ID, obj{"name": "Phone", "kind": "ntfy", "urgentOnly": true}},
			{"POST", "/users/" + sam.ID + "/channels", hook("ntfy")}, // which can't be a private address
			{"PUT", "/settings/paging", obj{}},
			{"POST", "/policy/test", obj{"tool": "host_info", "args": obj{}}},
			{"POST", "/incidents/" + incident.ID + "/notes", obj{"body": "Looking"}},
			{"PUT", "/incidents/" + incident.ID + "/owner", obj{"owner": "me"}},
			{"PUT", "/incidents/" + incident.ID + "/owner", obj{"owner": "agent"}},
			{"POST", "/toolcalls/tcl_1/decide", obj{"approve": false}},
			{"DELETE", "/mcp-servers/mcp_1", nil},
			{"DELETE", "/secrets/monitor", nil},
			{"DELETE", "/repositories/rpo_1", nil},
			{"DELETE", "/github-app", nil},
			{"DELETE", "/runners/rnr_1", nil},
			{"DELETE", "/monitors/" + watched.Monitor.ID, nil},
			{"DELETE", "/channels/" + channel.ID, nil},
			{"DELETE", "/tokens/" + tokens[0].ID + "x", nil},
			{"DELETE", "/users/" + grace.ID, nil},
		}
		for _, r := range quietly {
			if w := signs.call(r.method, r.path, r.body, nil); question(w) != nil || w.Code == http.StatusForbidden || w.Code == http.StatusMethodNotAllowed {
				s.t.Errorf("%s %s: %d %s", r.method, r.path, w.Code, w.Body)
			}
		}
		// Nor does anybody else hear of it: somebody who has only a passkey, or a script.
		for _, r := range asked {
			if strings.HasPrefix(r.path, "/me/") {
				continue
			}
			if w := script.call(r.method, r.path, r.body, nil); question(w) != nil {
				s.t.Errorf("a token: %s %s: %d %s", r.method, r.path, w.Code, w.Body)
			}
			if w := doesnt.call(r.method, r.path, r.body, nil); question(w) != nil {
				s.t.Errorf("without it: %s %s: %d %s", r.method, r.path, w.Code, w.Body)
			}
		}
	})
}

// A signature fits one request: this operation, this path and all of the body.
func TestASignatureFitsOneChange(t *testing.T) {
	type obj = map[string]any
	servers(t, func(s *server) {
		ctx := s.t.Context()
		grace, _ := s.person("grace@example.com", domain.RoleViewer)
		sam, _ := s.person("sam@example.com", domain.RoleViewer)
		b, d := s.signing(s.cookie)
		role := func(u domain.User) domain.Role {
			now, err := s.app.store.User(ctx, u.ID)
			must(s.t, err)
			return now.Role
		}
		promote := obj{"role": "admin"}
		q := question(b.call("PATCH", "/users/"+sam.ID, promote, nil))
		if q == nil || q.Action != "Change a person: Someone ("+sam.ID+")\nPATCH /api/v1/users/"+sam.ID {
			s.t.Fatalf("%+v", q)
		}
		for _, other := range []struct {
			path string
			body any
		}{{"/users/" + grace.ID, promote}, {"/users/" + sam.ID, obj{"role": "admin", "password": "a long enough one"}}} {
			b.answer = answerTo(d, question(b.call("PATCH", "/users/"+sam.ID, promote, nil)))
			if again := question(b.call("PATCH", other.path, other.body, nil)); again == nil || again.Why != "This changed while you were looking. Read it again." {
				s.t.Errorf("%s: %+v", other.path, again)
			}
		}
		if role(sam) != domain.RoleViewer || role(grace) != domain.RoleViewer {
			s.t.Fatal("somebody is an admin now")
		}
		// It takes no recent sign-in on top.
		b.cookies["firstline_session"] = s.session(s.admin, s.app.clock.Now().Add(-50*time.Minute))
		var got domain.User
		b.confirm(d, "PATCH", "/users/"+sam.ID, promote, &got)
		if got.Role != domain.RoleAdmin {
			s.t.Error(got.Role)
		}
		// What goes on afterwards does.
		if w := b.call("PUT", "/me/password", obj{"new": "a long enough one"}, nil); w.Code < 400 {
			s.t.Error(w.Code, w.Body)
		}
	})
}

// A proxy that drops headers it doesn't know leaves the console with a question that has no reason.
func TestAProxyThatDropsTheHeader(t *testing.T) {
	servers(t, func(s *server) {
		b, d := s.signing(s.cookie)
		first := question(b.call("POST", "/tokens", map[string]any{"name": "x", "scope": "read"}, nil))
		answerTo(d, first)
		second := question(b.call("POST", "/tokens", map[string]any{"name": "x", "scope": "read"}, nil))
		if second == nil || second.Why != "" || second.Action != first.Action {
			s.t.Errorf("%+v", second)
		}
	})
}

// From the agent's request to the app that restarts, and to what the log can prove afterwards.
func TestApprovingWithAPasskey(t *testing.T) {
	type obj = map[string]any
	servers(t, func(s *server) {
		ctx := s.t.Context()
		b, d := s.signing(s.cookie)
		catalog, sent := s.restarts()
		s.save(b, d, catalog)
		var incident domain.Incident
		b.call("POST", "/incidents", obj{"title": "Photos are down", "severity": "minor"}, &incident)
		pending := func() domain.ToolCall {
			s.t.Helper()
			out, err := s.tools().Invoke(ctx, core.ToolCaller{Actor: domain.AgentActor("run_1"), IncidentID: incident.ID}, "request_restart", json.RawMessage(`{"reason":"It hangs"}`))
			must(s.t, err)
			if out.Status != domain.CallPendingApproval {
				s.t.Fatalf("%+v", out)
			}
			call, err := s.app.store.ToolCall(ctx, out.CallID)
			must(s.t, err)
			return call
		}
		call := pending()
		decide := "/toolcalls/" + call.ID + "/decide"
		// tick runs what's approved, and waits for it.
		tick := func() domain.ToolCallStatus {
			s.t.Helper()
			_, err := s.tools().Tick(ctx)
			must(s.t, err)
			for range 200 {
				now, err := s.app.store.ToolCall(ctx, call.ID)
				must(s.t, err)
				if now.Status != domain.CallRunning {
					return now.Status
				}
				time.Sleep(20 * time.Millisecond)
			}
			s.t.Fatal("it doesn't end")
			return ""
		}
		yes := obj{"approve": true, "comment": "Go on,\nit's night"}

		// What the page shows is what's asked about.
		var room struct {
			ToolCalls []struct{ ApprovalAction string }
		}
		b.call("GET", "/incidents/"+incident.ID+"/room", nil, &room)
		q := question(b.call("POST", decide, yes, nil))
		if q == nil || len(room.ToolCalls) != 1 || q.Action != room.ToolCalls[0].ApprovalAction || !strings.HasPrefix(q.Action, "request_restart") {
			s.t.Fatalf("%+v %+v", q, room.ToolCalls)
		}
		// Not for a standing approval, not with another comment.
		for _, other := range []obj{{"approve": true, "comment": yes["comment"], "grant": obj{}}, {"approve": true, "comment": "Go on"}, {"approve": true}} {
			b.answer = answerTo(d, question(b.call("POST", decide, yes, nil)))
			if again := question(b.call("POST", decide, other, nil)); again == nil || again.Why == "" {
				s.t.Errorf("%v: %+v", other, again)
			}
		}
		if status := tick(); status != domain.CallPendingApproval || sent.Load() != 0 {
			s.t.Fatal("it's", status, "and ran", sent.Load(), "times")
		}
		if w := b.confirm(d, "POST", decide, yes, nil); w.Code != http.StatusOK {
			s.t.Fatal(w.Code, w.Body)
		}
		if status := tick(); status != domain.CallSucceeded || sent.Load() != 1 {
			s.t.Fatal("it's", status, "and ran", sent.Load(), "times")
		}

		entries, err := s.app.store.Audit(ctx, 0, 50)
		must(s.t, err)
		var entry *domain.AuditEntry
		for _, a := range entries {
			if a.Action == "approval.signed" {
				entry = &a
			}
		}
		if entry == nil || entry.ObjectID != call.ID || entry.Actor != domain.UserActor(s.admin.ID) {
			s.t.Fatalf("%+v", entry)
		}
		s.checkEvidence(*entry, "approve "+call.ID+", once\n"+q.Action+"\nWith this comment:\n│ Go on,\n│ it's night")

		// How it went decides what the rules say the next time.
		outcome := "/toolcalls/" + call.ID + "/outcome"
		if q := question(b.call("PUT", outcome, obj{"outcome": "helped"}, nil)); q == nil || !strings.Contains(q.Action, ": request_restart helped\n") {
			s.t.Errorf("%+v", q)
		}

		// Running it themselves is no way around, and denying stays easy.
		run, args := "/incidents/"+incident.ID+"/tools/request_restart", obj{"args": obj{"reason": "It hangs"}}
		if q := question(b.call("POST", run, args, nil)); q == nil || !strings.HasPrefix(q.Action, "request_restart") {
			s.t.Errorf("%+v", q)
		}
		if sent.Load() != 1 {
			s.t.Fatal("it ran without a passkey")
		}
		if w := b.confirm(d, "POST", run, args, nil); w.Code != http.StatusOK || sent.Load() != 2 {
			s.t.Error(w.Code, w.Body, sent.Load())
		}
		if w := b.call("POST", "/toolcalls/"+pending().ID+"/decide", obj{"approve": false}, nil); w.Code != http.StatusOK {
			s.t.Error(w.Code, w.Body)
		}

		// Whoever doesn't have it on approves as before.
		_, theirs := s.person("grace@example.com", domain.RoleAdmin)
		if w := s.browser(theirs).call("POST", "/toolcalls/"+pending().ID+"/decide", obj{"approve": true}, nil); w.Code != http.StatusOK {
			s.t.Error(w.Code, w.Body)
		}
	})
}

// checkEvidence follows docs/security.md, which tells people how to check an approval without Firstline.
func (s *server) checkEvidence(entry domain.AuditEntry, action string) {
	s.t.Helper()
	for _, name := range []string{"jq", "openssl"} {
		if _, err := exec.LookPath(name); err != nil {
			if os.Getenv("CI") != "" {
				s.t.Fatal(err)
			}
			s.t.Skip("this needs", name)
		}
	}
	doc, err := os.ReadFile("../../docs/security.md")
	must(s.t, err)
	_, block, ok := strings.Cut(string(doc), "```sh\njq -j .data.statement")
	if !ok {
		s.t.Fatal("docs/security.md has no commands")
	}
	block, _, _ = strings.Cut(block, "\n```")
	check := func(entry domain.AuditEntry) (string, error) {
		dir := s.t.TempDir()
		raw, err := json.Marshal(entry)
		must(s.t, err)
		must(s.t, os.WriteFile(filepath.Join(dir, "entry.json"), raw, 0o600))
		ctx, cancel := context.WithTimeout(s.t.Context(), time.Minute)
		defer cancel()
		sh := exec.CommandContext(ctx, "sh", "-ec", "jq -j .data.statement"+block)
		sh.Dir = dir
		out, err := sh.CombinedOutput()
		if statement, readErr := os.ReadFile(filepath.Join(dir, "statement")); readErr != nil || !strings.HasSuffix(string(statement), "\n"+action) {
			s.t.Errorf("signed %q, %v", statement, readErr)
		}
		return string(out), err
	}
	out, err := check(entry)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || len(lines) != 3 || lines[0] != "Verified OK" || lines[1] != lines[2] || len(lines[1]) != 43 {
		s.t.Fatalf("%q %v", out, err)
	}
	// And it does notice something.
	var data map[string]any
	must(s.t, json.Unmarshal(entry.Data, &data))
	auth, err := base64.StdEncoding.DecodeString(data["authData"].(string))
	must(s.t, err)
	auth[len(auth)-1]++
	data["authData"] = auth
	entry.Data, err = json.Marshal(data)
	must(s.t, err)
	if out, err := check(entry); err == nil {
		s.t.Errorf("a changed answer is fine: %s", out)
	}
}

// Switching a plugin on asks, so there mustn't be another way to bring back what came from it.
func TestRemovingAPluginThatIsOff(t *testing.T) {
	raw, err := os.ReadFile("../plugin/file/testdata/1/whole.json")
	must(t, err)
	servers(t, func(s *server) {
		b, d := s.signing(s.cookie)
		var v api.PluginLook
		b.call("POST", "/plugins/look", map[string]any{"file": string(raw), "name": "acme.json"}, &v)
		order := plugins.Order{File: v.File, SHA256: v.SHA256, Agreement: v.Agreement, Origin: v.Origin,
			Values:  map[string]string{"url": "https://lockers.example.com", "room": "1"},
			Secrets: map[string]plugins.SecretAnswer{"token": {Value: "a-very-private-token"}},
			Picks:   []plugins.Pick{{Key: content.Key{Kind: content.Request, Name: "open"}, Do: plugins.Add}}}
		remove := func() string {
			var now plugins.Detail
			b.call("GET", "/plugins/acme", nil, &now)
			return "/plugins/acme?installed=" + v.SHA256 + "&updated=" + url.QueryEscape(now.UpdatedAt.UTC().Format(time.RFC3339Nano))
		}
		offered := func() bool {
			list, err := s.tools().List(t.Context(), core.ToolCaller{Actor: domain.System, Mode: domain.ModeAssist})
			must(t, err)
			return slices.ContainsFunc(list, func(v domain.ToolSpec) bool { return v.Name == "request_open" })
		}
		for _, off := range []bool{true, false} {
			if w := b.confirm(d, "POST", "/plugins", order, nil); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
			if off {
				if w := b.call("POST", "/plugins/acme/enabled", map[string]any{"enabled": false}, nil); w.Code != http.StatusNoContent {
					t.Fatal(w.Code, w.Body)
				}
			}
			asks := question(b.call("DELETE", remove(), nil, nil))
			if !off {
				if asks != nil {
					t.Errorf("taking one away asks: %+v", asks)
				}
				continue
			}
			if asks == nil || offered() {
				t.Fatal("it came back without a question")
			}
			if want := "Remove a plugin: Acme lockers\nDELETE /api/v1/plugins/acme"; asks.Action != want {
				t.Errorf("%q, want %q", asks.Action, want)
			}
			if w := b.confirm(d, "DELETE", remove()+"&delete=request/open", nil, nil); w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body)
			}
		}
	})
}
