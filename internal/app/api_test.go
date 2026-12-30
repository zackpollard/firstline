package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zackpollard/firstline/internal/api"
	"github.com/zackpollard/firstline/internal/config"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
	"github.com/zackpollard/firstline/internal/store"
	"github.com/zackpollard/firstline/internal/store/storetest"
)

var quiet = slog.New(slog.DiscardHandler)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func configure(t *testing.T, more map[string]string) *config.Config {
	t.Helper()
	env := map[string]string{"FIRSTLINE_DATA_DIR": t.TempDir(), "FIRSTLINE_SECRET_KEY": strings.Repeat("k", 40)}
	for k, v := range more {
		env[k] = v
	}
	cfg, err := config.Load(func(name string) (string, bool) { v, ok := env[name]; return v, ok })
	must(t, err)
	return cfg
}

// server is a whole Firstline with an admin signed in. Its background work isn't running.
type server struct {
	t      *testing.T
	app    *App
	admin  domain.User
	cookie string
}

// servers runs a test on SQLite, and on Postgres where there is one.
func servers(t *testing.T, fn func(s *server)) {
	run := func(t *testing.T, env map[string]string) {
		t.Parallel()
		a, err := New(t.Context(), configure(t, env), quiet)
		must(t, err)
		t.Cleanup(a.Close)
		s := &server{t: t, app: a}
		s.admin, s.cookie = s.person("ada@example.com", domain.RoleAdmin)
		fn(s)
	}
	t.Run("sqlite", func(t *testing.T) { run(t, nil) })
	t.Run("postgres", func(t *testing.T) { run(t, map[string]string{"FIRSTLINE_DATABASE_URL": storetest.Postgres(t)}) })
}

func (s *server) person(email string, role domain.Role) (u domain.User, cookie string) {
	s.t.Helper()
	u = domain.User{Email: email, Name: "Someone", Role: role, PasswordHash: "unknown"}
	must(s.t, s.app.store.PutUser(s.t.Context(), &u))
	return u, s.session(u, s.app.clock.Now())
}

// session is a browser in which this person signed in at some time.
func (s *server) session(u domain.User, at time.Time) (cookie string) {
	s.t.Helper()
	cookie = id.Token("")
	must(s.t, s.app.store.InsertSession(s.t.Context(), domain.Session{
		ID: id.New("ses"), UserID: u.ID, TokenHash: id.Hash(cookie), CreatedAt: at, LastSeenAt: at, ExpiresAt: at.Add(time.Hour), SignedInAt: at,
	}))
	return cookie
}

// call makes one request to the console API and decodes the answer into out, if given.
func (s *server) call(method, path string, body, out any) *httptest.ResponseRecorder {
	s.t.Helper()
	raw, err := json.Marshal(body)
	must(s.t, err)
	r := httptest.NewRequest(method, s.app.cfg.PublicURL.String()+path, bytes.NewReader(raw))
	r.Header.Set("Origin", s.app.cfg.PublicURL.String())
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: "firstline_session", Value: s.cookie})
	w := httptest.NewRecorder()
	s.app.Handler().ServeHTTP(w, r)
	if out != nil {
		if w.Code != http.StatusOK {
			s.t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		must(s.t, json.Unmarshal(w.Body.Bytes(), out))
	}
	return w
}

// What one person is told mustn't be kept for the next.
func TestAnswersAreNotKept(t *testing.T) {
	servers(t, func(s *server) {
		for _, path := range []string{"/api/v1/me", "/api/v1/overview", "/api/v1/subscriptions", "/api/v1/incidents/nope", "/api/v1/nope"} {
			if got := s.call("GET", path, nil, nil).Header().Get("Cache-Control"); got != "no-store" {
				s.t.Errorf("%s: Cache-Control %q", path, got)
			}
		}
	})
}

func TestAdminsEditEverythingAboutAPerson(t *testing.T) {
	servers(t, func(s *server) {
		grace, _ := s.person("grace@example.com", domain.RoleViewer)
		var got domain.User
		s.call("PATCH", "/api/v1/users/"+grace.ID, map[string]any{
			"name": "Grace", "timezone": "Europe/Berlin", "hours": []domain.HoursWindow{{Days: []int{1}, Start: "09:00", End: "17:00"}}, "role": "responder",
		}, &got)
		if got.Name != "Grace" || got.Timezone != "Europe/Berlin" || len(got.Hours) != 1 || got.Role != domain.RoleResponder {
			s.t.Fatalf("%+v", got)
		}
	})
}

// An edit with a password in it is one change, or none.
func TestAccountEditWithAPassword(t *testing.T) {
	servers(t, func(s *server) {
		ctx := s.t.Context()
		grace, theirs := s.person("grace@example.com", domain.RoleAdmin)
		edit := map[string]any{"role": "viewer", "password": "correct horse battery"}
		w := s.call("PATCH", "/api/v1/users/"+s.admin.ID, edit, nil)
		own, err := s.app.store.User(ctx, s.admin.ID)
		must(s.t, err)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"body.password"`) || !own.UpdatedAt.Equal(s.admin.UpdatedAt) {
			s.t.Fatalf("an admin's own password, without the current one: %d %s", w.Code, w.Body)
		}

		var got domain.User
		s.call("PATCH", "/api/v1/users/"+grace.ID, edit, &got)
		after, err := s.app.store.User(ctx, grace.ID)
		must(s.t, err)
		if got.Role != domain.RoleViewer || !got.HasPassword || after.PasswordHash == grace.PasswordHash || !after.UpdatedAt.Equal(got.UpdatedAt) {
			s.t.Fatalf("%+v", got)
		}
		s.cookie = theirs
		if w := s.call("GET", "/api/v1/me", nil, nil); w.Code != http.StatusUnauthorized {
			s.t.Fatalf("still signed in with the old password: %d", w.Code)
		}
	})
}

// A session alone, however somebody came by it, doesn't get them a way in that's theirs.
func TestAnOldSessionMakesNoWayIn(t *testing.T) {
	servers(t, func(s *server) {
		ctx, subject := s.t.Context(), "https://provider.example.com#grace"
		grace, _ := s.person("grace@example.com", domain.RoleViewer)
		grace.OIDCSubject = &subject
		must(s.t, s.app.store.PutUser(ctx, &grace))
		must(s.t, s.app.auth.ResetPassword(ctx, domain.Actor{Kind: domain.ActorSystem, ID: "test"}, s.admin.ID, "correct horse battery"))

		attempts := []struct {
			method, path string
			body         map[string]any
		}{
			{"POST", "/users", map[string]any{"name": "New", "email": "new@example.com", "role": "admin", "password": "a long enough one"}},
			{"PATCH", "/users/" + grace.ID, map[string]any{"password": "a long enough one"}},
			{"PATCH", "/users/" + grace.ID, map[string]any{"role": "admin"}},
			{"PATCH", "/users/" + grace.ID, map[string]any{"email": "new@example.net"}},
			{"DELETE", "/users/" + grace.ID + "/sso", nil},
			{"PATCH", "/users/" + grace.ID, map[string]any{"disabled": true}},
		}
		try := func(want int) {
			s.t.Helper()
			for _, a := range attempts {
				w := s.call(a.method, "/api/v1"+a.path, a.body, nil)
				var problem struct {
					Detail      string
					SignInAgain bool
				}
				must(s.t, json.Unmarshal(w.Body.Bytes(), &problem))
				if w.Code != want || problem.SignInAgain != (want == http.StatusForbidden) {
					s.t.Errorf("%s %s %v: %d %s", a.method, a.path, a.body, w.Code, w.Body)
				}
			}
		}
		old := s.session(s.admin, s.app.clock.Now().Add(-10*time.Minute))
		s.cookie = old
		try(http.StatusForbidden)
		if users, err := s.app.store.Users(ctx); err != nil || len(users) != 2 {
			s.t.Fatal("somebody was added all the same", users, err)
		}
		var me api.Me
		s.call("GET", "/api/v1/me", nil, &me)
		if me.FreshUntil == nil || me.FreshUntil.After(s.app.clock.Now()) {
			s.t.Error("an old sign-in is fresh until", me.FreshUntil)
		}

		w := s.call("POST", "/api/v1/auth/login", map[string]any{"email": s.admin.Email, "password": "correct horse battery"}, nil)
		if w.Code != http.StatusOK || len(w.Result().Cookies()) != 1 {
			s.t.Fatal(w.Code, w.Body)
		}
		if got := s.call("GET", "/api/v1/me", nil, nil); got.Code != http.StatusUnauthorized {
			s.t.Errorf("the session that was replaced still gets %d", got.Code)
		}
		s.cookie = w.Result().Cookies()[0].Value
		s.call("GET", "/api/v1/me", nil, &me)
		if left := me.FreshUntil.Sub(s.app.clock.Now()); left < 9*time.Minute || left > 10*time.Minute {
			s.t.Error("a new sign-in is fresh for", left)
		}
		try(http.StatusOK)
		// Nobody but the person themself could tell anybody the current password.
		if w := s.call("PATCH", "/api/v1/users/"+s.admin.ID, map[string]any{"password": "a long enough one"}, nil); w.Code != http.StatusUnprocessableEntity {
			s.t.Error("an admin's own password, without the current one:", w.Code, w.Body)
		}
	})
}

func (s *server) component(slug string) domain.Component {
	c := domain.Component{Slug: slug, Name: slug}
	must(s.t, s.app.store.PutComponent(s.t.Context(), &c))
	return c
}

func (s *server) signal(name string) domain.Check {
	s.t.Helper()
	ctx := s.t.Context()
	must(s.t, s.app.sources.Record(ctx, domain.BuiltinSourceID, "", []domain.Signal{{ExternalKey: name, Name: name, State: domain.CheckOK, IdempotencyKey: name}}))
	checks, err := s.app.store.Checks(ctx, store.CheckFilter{SourceID: domain.BuiltinSourceID})
	must(s.t, err)
	for _, c := range checks {
		if c.Name == name {
			return c
		}
	}
	s.t.Fatal("no check")
	return domain.Check{}
}

func TestBrokenPatternsAreRefused(t *testing.T) {
	servers(t, func(s *server) {
		photos := s.component("photos")
		web := s.signal("photos web")
		s.call("PUT", "/api/v1/check-rules", []map[string]any{{"matchName": "photos*", "componentId": photos.ID}}, &[]domain.CheckRule{})
		for location, rule := range map[string]map[string]any{
			"body[1].matchName":        {"matchName": "photos[", "componentId": photos.ID},
			"body[1].matchLabels.host": {"matchLabels": map[string]string{"host": "[a"}, "componentId": photos.ID},
		} {
			w := s.call("PUT", "/api/v1/check-rules", []map[string]any{{"matchName": "mail*"}, rule}, nil)
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"`+location+`"`) {
				s.t.Errorf("%s: %d %s", location, w.Code, w.Body)
			}
		}
		if c, err := s.app.store.Check(s.t.Context(), web.ID); err != nil || c.ComponentID == nil || *c.ComponentID != photos.ID {
			s.t.Errorf("a typo took the check off its component: %v %+v", err, c)
		}
		w := s.call("POST", "/api/v1/runbooks", map[string]any{"slug": "photos", "title": "Photos", "body": "", "checks": []string{"photos*", "["}}, nil)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"body.checks[1]"`) {
			s.t.Errorf("runbook: %d %s", w.Code, w.Body)
		}
	})
}

func TestResetChecksAnswerWithTheirRules(t *testing.T) {
	servers(t, func(s *server) {
		photos, mail := s.component("photos"), s.component("mail")
		web := s.signal("photos web")
		s.call("PUT", "/api/v1/check-rules", []map[string]any{{"matchName": "photos*", "componentId": photos.ID, "impact": "degraded"}}, &[]domain.CheckRule{})
		var got []domain.Check
		s.call("PATCH", "/api/v1/checks", map[string]any{"ids": []string{web.ID}, "edit": map[string]any{"componentId": mail.ID, "impact": "outage"}}, &got)
		if *got[0].ComponentID != mail.ID {
			s.t.Fatalf("%+v", got)
		}
		s.call("PATCH", "/api/v1/checks", map[string]any{"ids": []string{web.ID}, "edit": map[string]any{"configured": false}}, &got)
		if c := got[0]; *c.ComponentID != photos.ID || *c.Impact != domain.ImpactDegraded || c.Configured {
			s.t.Fatalf("answers with what it was before: %+v", c)
		}
	})
}

func TestOverviewLeavesNothingPressingOut(t *testing.T) {
	servers(t, func(s *server) {
		ctx, now := s.t.Context(), s.app.clock.Now()
		photos := s.component("photos")
		window := func(title string, status domain.MaintenanceStatus, starts time.Time) {
			must(s.t, s.app.store.PutMaintenance(ctx, &domain.Maintenance{Title: title, Status: status, StartsAt: starts, EndsAt: starts.Add(time.Hour), ComponentIDs: []string{photos.ID}}))
		}
		for week := range 25 {
			window(fmt.Sprintf("week %d", week+1), domain.MaintenanceScheduled, now.Add(time.Duration(week+1)*7*24*time.Hour))
		}
		window("now", domain.MaintenanceActive, now)
		for n := range 201 {
			must(s.t, s.app.store.CreateIncident(ctx, &domain.Incident{Title: fmt.Sprint(n), Status: domain.IncidentInvestigating, Severity: domain.SeverityMinor}))
		}
		var got struct {
			Incidents   []domain.Incident
			Maintenance []domain.Maintenance
		}
		s.call("GET", "/api/v1/overview", nil, &got)
		if len(got.Maintenance) < 2 || got.Maintenance[0].Title != "now" || got.Maintenance[1].Title != "week 1" {
			s.t.Errorf("%d windows, starting with %s", len(got.Maintenance), got.Maintenance[0].Title)
		}
		if len(got.Incidents) != 201 {
			s.t.Errorf("%d of 201 open incidents", len(got.Incidents))
		}
	})
}

// On an incident, the answer is the responder's. Without one, it's about the rules alone.
func TestPolicyPreviewIsForTheResponder(t *testing.T) {
	servers(t, func(s *server) {
		runner := domain.Runner{Name: "atlas", PublicKey: "key"}
		must(s.t, s.app.store.CreateRunner(s.t.Context(), &runner))
		runner.Tools = []domain.ToolSpec{runnerproto.Builtins["docker_restart"].ToolSpec}
		_, err := s.app.store.ConnectRunner(s.t.Context(), s.app.replica, runner)
		must(s.t, err)
		resolved := domain.Incident{Title: "over", Status: domain.IncidentResolved, Severity: domain.SeverityMinor}
		must(s.t, s.app.store.CreateIncident(s.t.Context(), &resolved))
		for incident, want := range map[string]domain.Effect{"": domain.EffectAllow, resolved.ID: domain.EffectDeny} {
			var got api.PolicyAnswer
			s.call("POST", "/api/v1/policy/test", map[string]any{
				"tool": "docker_restart", "args": map[string]any{"runner": "atlas", "container": "photos", "reason": "test"}, "mode": "assist", "incidentId": incident,
			}, &got)
			if got.Effect != want {
				s.t.Errorf("incident %q: %+v", incident, got)
			}
		}
	})
}

// Config files can take something over while an edit of it is on the way.
func TestEditsWaitForConfigFiles(t *testing.T) {
	servers(t, func(s *server) {
		ctx := s.t.Context()
		group, book := domain.ComponentGroup{Slug: "media", Name: "Media"}, domain.Runbook{Slug: "photos", Title: "Photos"}
		must(s.t, s.app.store.PutGroup(ctx, &group))
		must(s.t, s.app.store.PutRunbook(ctx, &book))
		writing, written := make(chan struct{}), make(chan struct{})
		applied := make(chan error, 1)
		go func() {
			applied <- s.app.store.Tx(ctx, func(ctx context.Context) error {
				if err := s.app.store.LockConfigApply(ctx); err != nil {
					return err
				}
				group.Managed, book.Managed = true, true
				close(writing)
				<-written
				for _, err := range []error{
					s.app.store.ReplacePolicyRules(ctx, []domain.PolicyRule{{Name: "from files", Effect: domain.EffectDeny, Enabled: true, Managed: true}}),
					s.app.store.PutSetting(ctx, "retention", map[string]int{"alertDays": 7}, true),
					s.app.store.PutGroup(ctx, &group),
					s.app.store.PutRunbook(ctx, &book),
				} {
					if err != nil {
						return err
					}
				}
				return nil
			})
		}()
		<-writing
		edits := map[string]func() *httptest.ResponseRecorder{
			"policy": func() *httptest.ResponseRecorder { return s.call("PUT", "/api/v1/policy/rules", []any{}, nil) },
			"settings": func() *httptest.ResponseRecorder {
				return s.call("PUT", "/api/v1/settings/retention", map[string]int{"alertDays": 30}, nil)
			},
			"group":   func() *httptest.ResponseRecorder { return s.call("DELETE", "/api/v1/groups/"+group.ID, nil, nil) },
			"runbook": func() *httptest.ResponseRecorder { return s.call("DELETE", "/api/v1/runbooks/"+book.ID, nil, nil) },
		}
		var wg sync.WaitGroup
		for name, edit := range edits {
			wg.Go(func() {
				if w := edit(); w.Code != http.StatusConflict {
					s.t.Errorf("%s: %d %s", name, w.Code, w.Body)
				}
			})
		}
		time.Sleep(300 * time.Millisecond) // long enough for each edit to read what it's about to change
		close(written)
		must(s.t, <-applied)
		wg.Wait()
	})
}

func TestBlockedTokenReasonOnTheWire(t *testing.T) {
	servers(t, func(s *server) {
		ctx := s.t.Context()
		maker, _ := s.person("grace@example.com", domain.RoleAdmin)
		_, secret, err := s.app.auth.CreateToken(ctx, domain.UserActor(maker.ID), "deploys", domain.ScopeChanges, nil)
		must(s.t, err)
		maker.Disabled = true
		must(s.t, s.app.store.PutUser(ctx, &maker))
		var tokens []domain.APIToken
		s.call("GET", "/api/v1/tokens", nil, &tokens)
		if len(tokens) != 1 || !strings.Contains(tokens[0].Blocked, "disabled") {
			s.t.Fatal(tokens)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/changes", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		w := httptest.NewRecorder()
		s.app.Handler().ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized || w.Header().Get("Cache-Control") != "no-store" || !strings.Contains(w.Body.String(), tokens[0].Blocked) {
			s.t.Fatal(w.Code, w.Body)
		}
	})
}

func TestSourceStatusOnTheWire(t *testing.T) {
	servers(t, func(s *server) {
		ctx := s.t.Context()
		src, _, err := s.app.sources.Create(ctx, domain.UserActor(s.admin.ID), "webhook", "alerts", nil)
		must(s.t, err)
		const reason = "The source reached its limit."
		_, err = s.app.store.SetSourceProblem(ctx, src.ID, reason)
		must(s.t, err)
		var sources []domain.Source
		s.call("GET", "/api/v1/sources", nil, &sources)
		for _, row := range sources {
			if row.ID == src.ID && row.LastError == reason {
				return
			}
		}
		s.t.Fatal(sources)
	})
}
