package api

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/auth"
	"github.com/zackpollard/firstline/internal/bus"
	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/incident"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
	"github.com/zackpollard/firstline/internal/tools"
	"github.com/zackpollard/firstline/internal/vault"
)

// realTools are the tools with only what suggested rules need.
func realTools(db *store.Store, clk *clock.Fake) core.Tools {
	log := slog.New(slog.DiscardHandler)
	pub, settings := bus.New(db, log), vault.New(db, nil, nil)
	return tools.New(tools.Deps{Store: db, Clock: clk, Publisher: pub, Settings: settings, Log: log,
		Incidents: incident.New(incident.Deps{Store: db, Clock: clk, Publisher: pub, Settings: settings, Log: log})})
}

// suggest records a suggested rule, as the tool does.
func suggest(t *testing.T, db *store.Store, clk *clock.Fake, incidentID, name string) string {
	t.Helper()
	now := clk.Now()
	c := domain.ToolCall{IncidentID: &incidentID, Actor: domain.AgentActor("run"), Tool: domain.SuggestRule, Class: domain.ClassPlatform, Args: json.RawMessage(`{}`), Decision: domain.EffectAllow, Status: domain.CallRunning, StartedAt: &now, DeadlineAt: &now}
	must(t, db.InsertToolCall(t.Context(), &c))
	args := `{"name":"` + name + `","needed":"One pool","_made":{"rule":{"name":"` + name + `","tools":["run_command"],"runners":["*"],"args":{"command":"zpool status tank","container":""},"effect":"allow","maxPerIncident":3,"enabled":true},"tools":[{"name":"run_command","class":"dangerous","target":"command","onHost":true}],"asked":{"needed":[],"examples":[],"times":1,"approved":1}}}`
	must(t, db.OpenSuggestion(t.Context(), c.ID, []byte(args), now.Add(14*24*time.Hour)))
	must(t, db.FinishToolCall(t.Context(), c.ID, domain.CallSucceeded, domain.RanYes, "Suggested.", false))
	return c.ID
}

func TestSuggestedRules(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		must(t, db.PutUser(t.Context(), &domain.User{ID: "ada", Email: "ada@example.com", Name: "Ada", Role: domain.RoleAdmin}))
		i := &domain.Incident{Title: "Photos is down", Status: domain.IncidentInvestigating, Severity: domain.SeverityMajor}
		must(t, db.CreateIncident(t.Context(), i))

		// Before there is any, the lists are there and empty.
		get := func(path string, out any) { t.Helper(); c.request(t, domain.RoleViewer, "GET", path, "", 200, out) }
		var raw json.RawMessage
		get("/suggested-rules", &raw)
		if strings.TrimSpace(string(raw)) != "[]" {
			t.Error(string(raw))
		}
		get("/waiting", &raw)
		if !strings.Contains(string(raw), `"suggestions":[]`) {
			t.Error(string(raw))
		}

		first, second := suggest(t, db, clk, i.ID, "Pool status"), suggest(t, db, clk, i.ID, "Pool again")
		var list []core.SuggestedRule
		get("/suggested-rules", &list)
		if len(list) != 2 || list[1].ID != first || list[1].Words != "Run “zpool status tank” on any host, up to 3 times per incident, without asking" || list[1].Version == "" {
			t.Fatalf("%+v", list)
		}
		var waiting Waiting
		get("/waiting", &waiting)
		var room Room
		get("/incidents/"+i.ID+"/room", &room)
		if len(waiting.Suggestions) != 2 || len(waiting.Approvals) != 0 || len(room.Suggestions) != 2 {
			t.Error(waiting, room.Suggestions)
		}
		if strings.Contains(string(room.ToolCalls[0].Args), "_made") {
			t.Error(string(room.ToolCalls[0].Args))
		}

		approve, decline := "/suggested-rules/"+first+"/approve", "/suggested-rules/"+second+"/decline"
		body := func(rest string) string { return `{"version":"` + list[1].Version + `"` + rest + `}` }
		c.request(t, domain.RoleResponder, "POST", approve, body(""), 403, nil)
		c.request(t, domain.RoleResponder, "POST", decline, `{}`, 403, nil)
		// Not even an admin's token: it takes a person.
		if code, said := c.byToken(t, "POST", approve, body("")); code != 403 || !strings.Contains(said, "only a signed-in person") {
			t.Error(code, said)
		}
		c.request(t, domain.RoleAdmin, "POST", approve, `{}`, 422, nil)
		c.request(t, domain.RoleAdmin, "POST", approve, `{"version":"old"}`, 409, nil)
		c.request(t, domain.RoleAdmin, "POST", approve, body(`,"rule":{"name":"Mine","effect":"ask","tools":["run_command"]}`), 422, nil)
		c.request(t, domain.RoleAdmin, "POST", "/suggested-rules/tcl_none/approve", body(""), 404, nil)

		var got core.SuggestedRule
		const wide = `{"name":"Mine","effect":"allow","tools":["run_command"],"runners":["*"],"args":{"command":"zpool .*","container":""}}`
		c.request(t, domain.RoleResponder, "POST", "/suggested-rules/"+first+"/preview", wide, 403, nil)
		c.request(t, domain.RoleAdmin, "POST", "/suggested-rules/"+first+"/preview", wide, 200, &got)
		if got.State != core.SuggestionOpen || got.Version != list[1].Version || got.Rule.Name != "Mine" || got.Place == nil || !got.Edited {
			t.Errorf("%+v", got)
		}
		got = core.SuggestedRule{}
		c.request(t, domain.RoleAdmin, "POST", approve, body(`,"rule":{"name":"Mine","effect":"allow","tools":["run_command"],"runners":["nas"],"args":{"command":"zpool status tank","container":""},"maxPerIncident":1}`), 200, &got)
		if got.State != core.SuggestionApproved || !got.Edited || got.Rule.Name != "Mine" || got.DecidedBy != "ada" {
			t.Errorf("%+v", got)
		}
		var rules []domain.PolicyRule
		get("/policy/rules", &rules)
		if len(rules) != 1 || rules[0].ID != got.RuleID || !rules[0].Enabled || *rules[0].MaxPerIncident != 1 {
			t.Errorf("%+v", rules)
		}
		c.request(t, domain.RoleAdmin, "POST", approve, body(""), 409, nil)
		c.request(t, domain.RoleAdmin, "POST", decline, `{"reason":"`+strings.Repeat("x", 501)+`"}`, 422, nil)
		c.request(t, domain.RoleAdmin, "POST", decline, `{"reason":"Too wide"}`, 200, &got)
		if got.State != core.SuggestionDeclined || got.Why != "Too wide" {
			t.Errorf("%+v", got)
		}
		get("/waiting", &waiting)
		get("/suggested-rules", &list)
		if len(waiting.Suggestions) != 0 || len(list) != 2 {
			t.Error(len(waiting.Suggestions), len(list))
		}
	})
}

// byToken sends a request with an API token that has every right a token can have.
func (c console) byToken(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequestWithContext(auth.WithPrincipal(t.Context(), &auth.Principal{Token: &domain.APIToken{ID: "tok", Scope: domain.ScopeAdmin}}), method, "/api/v1"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	c.mux.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// A token that could write such a rule could run any command with it.
func TestATokenGivesNobodysApproval(t *testing.T) {
	storetest.Each(t, func(t *testing.T, db *store.Store, clk *clock.Fake) {
		c := newConsole(db, clk)
		put := func(rules []domain.PolicyRule, want int) []domain.PolicyRule {
			t.Helper()
			raw := make([]map[string]any, len(rules))
			for i, r := range rules { // as the console and a script send them
				raw[i] = map[string]any{"name": r.Name, "effect": r.Effect, "tools": r.Tools, "args": r.Args, "runners": r.Runners, "enabled": r.Enabled}
				if r.ID != "" {
					raw[i]["id"] = r.ID
				}
			}
			body, err := json.Marshal(raw)
			must(t, err)
			code, said := c.byToken(t, "PUT", "/policy/rules", string(body))
			if code != want || code == 403 && !strings.Contains(said, "not an API token") {
				t.Fatalf("got %d, want %d: %s", code, want, said)
			}
			saved, err := db.PolicyRules(t.Context())
			must(t, err)
			return saved
		}
		deny := domain.PolicyRule{Name: "No reboots", Tools: []string{"run_command"}, Args: map[string]string{"command": ".*reboot.*"}, Effect: domain.EffectDeny, Enabled: true}
		command := domain.PolicyRule{Name: "Pools", Tools: []string{"run_command"}, Runners: []string{"*"}, Args: map[string]string{"command": "zpool status .*", "container": ""}, Effect: domain.EffectAllow, Enabled: true}
		logs := domain.PolicyRule{Name: "Logs", Tools: []string{"docker_logs"}, Runners: []string{"*"}, Args: map[string]string{"container": ".*"}, Effect: domain.EffectAllow, Enabled: true}
		rest := domain.PolicyRule{Name: "The rest", Effect: domain.EffectAsk, Enabled: true}
		put([]domain.PolicyRule{deny, command, rest}, 403)
		// No host asks for more than it lists yet, but once one does, this is all it takes there.
		put([]domain.PolicyRule{deny, logs, rest}, 403)
		logs.Args = nil
		put([]domain.PolicyRule{deny, logs, rest}, 200) // that needs nobody anyway

		must(t, db.ReplacePolicyRules(t.Context(), []domain.PolicyRule{deny, command, rest}))
		have, err := db.PolicyRules(t.Context())
		must(t, err)
		have = put(append(have, logs), 200) // below is fine
		if len(have) != 4 {
			t.Fatal(have)
		}
		changed := func(change func(list []domain.PolicyRule) []domain.PolicyRule) []domain.PolicyRule {
			list := append([]domain.PolicyRule{}, have...)
			return change(list)
		}
		put(changed(func(l []domain.PolicyRule) []domain.PolicyRule { return l[1:] }), 403)
		put(changed(func(l []domain.PolicyRule) []domain.PolicyRule { l[0], l[1] = l[1], l[0]; return l }), 403)
		put(changed(func(l []domain.PolicyRule) []domain.PolicyRule { l[0].Enabled = false; return l }), 403)
		put(changed(func(l []domain.PolicyRule) []domain.PolicyRule {
			l[1].Args = map[string]string{"command": "reboot", "container": ""}
			return l
		}), 403)
		put(changed(func(l []domain.PolicyRule) []domain.PolicyRule { l[2] = command; l[2].ID = ""; return l }), 403)

		// It can always take rules away from the bottom, and that includes all that stand in for somebody.
		have = put(changed(func(l []domain.PolicyRule) []domain.PolicyRule { return l[:2] }), 200)
		if have = put(have[:1], 200); len(have) != 1 {
			t.Fatal(have)
		}
	})
}
