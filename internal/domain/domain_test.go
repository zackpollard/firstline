package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestUpstreamAndCycles(t *testing.T) {
	deps := map[string][]string{"photos": {"db", "host"}, "db": {"host"}, "host": {"power"}}
	if got := Upstream(deps, "photos"); !reflect.DeepEqual(got, []string{"db", "host", "power"}) {
		t.Fatal(got)
	}
	if DependsOnItself(deps, "photos") {
		t.Fatal("no cycle here")
	}
	deps["power"] = []string{"db"}
	if !DependsOnItself(deps, "db") || DependsOnItself(deps, "photos") {
		t.Fatal("db is in a cycle, photos only leads to one")
	}
	if got := Upstream(deps, "db"); !reflect.DeepEqual(got, []string{"host", "power"}) {
		t.Fatalf("a cycle must not loop or include the start: %v", got)
	}
}

func TestOrdering(t *testing.T) {
	if WorstStatus() != StatusOperational || WorstStatus(StatusMaintenance, StatusOutage, StatusDegraded) != StatusOutage || !StatusDegraded.Worse(StatusMaintenance) {
		t.Fatal("status order")
	}
	if !SeverityCritical.AtLeast(SeverityMajor) || SeverityMinor.AtLeast(SeverityMajor) || Severity("never").Valid() {
		t.Fatal("severity order")
	}
	if !RoleAdmin.Can(RoleResponder) || RoleViewer.Can(RoleResponder) || Role("").Can(RoleViewer) {
		t.Fatal("role order")
	}
}

func TestDueAt(t *testing.T) {
	settings := CorrelationSettings{GraceSeconds: 60, ReopenSeconds: 900}
	start := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	at := func(minutes int) *time.Time { v := start.Add(time.Duration(minutes) * time.Minute); return &v }
	none, five := ImpactNone, int64(300)
	inc := "inc_1"
	for name, tc := range map[string]struct {
		check    Check
		resolved *time.Time
		want     *time.Time
	}{
		"default grace":                       {Check{State: CheckFiring, StateSince: start}, nil, at(1)},
		"own grace":                           {Check{State: CheckFiring, StateSince: start, GraceSeconds: &five}, nil, at(5)},
		"flapping counts from then":           {Check{State: CheckFiring, StateSince: *at(10), BadSince: at(2)}, nil, at(3)},
		"fresh grace after maintenance":       {Check{State: CheckFiring, StateSince: start, BadSince: &start, SuppressedUntil: at(30)}, nil, at(31)},
		"attached":                            {Check{State: CheckFiring, StateSince: start, IncidentID: &inc}, nil, &start},
		"back soon after resolving":           {Check{State: CheckFiring, StateSince: *at(10)}, at(5), at(10)},
		"back much later":                     {Check{State: CheckFiring, StateSince: *at(60)}, at(5), at(61)},
		"firing since before it was resolved": {Check{State: CheckFiring, StateSince: start}, at(5), at(1)},
		"ok":                                  {Check{State: CheckOK, StateSince: start}, nil, nil},
		"unknown":                             {Check{State: CheckUnknown, StateSince: start}, nil, nil},
		"muted":                               {Check{State: CheckFiring, StateSince: start, Muted: true}, nil, nil},
		"no impact":                           {Check{State: CheckFiring, StateSince: start, Impact: &none}, nil, nil},
		"reported as no impact":               {Check{State: CheckFiring, StateSince: start, ReportedImpact: ImpactNone}, nil, nil},
		"in maintenance":                      {Check{State: CheckFiring, StateSince: start, SuppressedBy: &inc}, nil, nil},
	} {
		got, ok := tc.check.DueAt(settings, tc.resolved)
		if ok != (tc.want != nil) || ok && !got.Equal(*tc.want) {
			t.Errorf("%s: got %v %v, want %v", name, got, ok, tc.want)
		}
	}
}

func TestSeverityFor(t *testing.T) {
	byID := map[string]Component{"host": {}, "db": {Critical: true}}
	many := []IncidentComponent{{ComponentID: "host", Impact: ImpactOutage}}
	if SeverityFor(many, byID) != SeverityMinor {
		t.Fatal("an internal outage is minor")
	}
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		byID[id] = Component{Public: true}
		many = append(many, IncidentComponent{ComponentID: id, Impact: ImpactOutage})
		want := SeverityMajor
		if id == "e" {
			want = SeverityCritical
		}
		if got := SeverityFor(many, byID); got != want {
			t.Fatalf("after %s: %s", id, got)
		}
	}
	now := time.Now()
	many[5].RecoveredAt = &now
	if SeverityFor(many, byID) != SeverityMajor {
		t.Fatal("recovered components don't count")
	}
	if SeverityFor([]IncidentComponent{{ComponentID: "db", Impact: ImpactDegraded}}, byID) != SeverityMinor ||
		SeverityFor([]IncidentComponent{{ComponentID: "db", Impact: ImpactOutage}}, byID) != SeverityCritical {
		t.Fatal("a critical component matters only in outage")
	}
}

func TestPublicTitleNeverShowsInternals(t *testing.T) {
	byID := map[string]Component{"host": {Name: "atlas"}, "p": {Name: "Photos", Public: true}, "m": {Name: "Mail", Public: true}}
	i := Incident{Title: "atlas is down: docker.service failed", Components: []IncidentComponent{{ComponentID: "host", Impact: ImpactOutage}}}
	if got := PublicTitle(i, byID); got != "Service problem" {
		t.Fatal(got)
	}
	i.Components = append(i.Components, IncidentComponent{ComponentID: "p", Impact: ImpactDegraded})
	if got := PublicTitle(i, byID); got != "Photos is having problems" {
		t.Fatal(got)
	}
	i.Components = append(i.Components, IncidentComponent{ComponentID: "m", Impact: ImpactOutage})
	if got := PublicTitle(i, byID); got != "Photos and Mail are unavailable" {
		t.Fatal(got)
	}
	if got := JoinNames([]string{"A", "B", "C", "D", "E"}); got != "A, B, C and 2 others" {
		t.Fatal(got)
	}
}

func TestCheckRules(t *testing.T) {
	src := "src_1"
	c := Check{SourceID: src, Name: "Photos / web", Labels: map[string]string{"host": "atlas"}}
	for name, tc := range map[string]struct {
		rule CheckRule
		want bool
	}{
		"anything":      {CheckRule{}, true},
		"name":          {CheckRule{MatchName: "photos*"}, true},
		"whole name":    {CheckRule{MatchName: "photos"}, false},
		"label":         {CheckRule{MatchLabels: map[string]string{"host": "AT*"}}, true},
		"missing label": {CheckRule{MatchLabels: map[string]string{"job": "*"}}, false},
		"source":        {CheckRule{SourceID: &src, MatchName: "*web"}, true},
	} {
		if got := tc.rule.Matches(c); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	other := "src_2"
	if (CheckRule{SourceID: &other}).Matches(c) {
		t.Error("matched another source")
	}
}

func TestAutomaticPagingDefault(t *testing.T) {
	s := DefaultSettings()
	if s.Paging.OnOpenSeverity != "auto" || s.Validate() != nil {
		t.Fatal(s.Paging)
	}
	s.Paging.AlwaysSeverity = "auto"
	if s.Validate() == nil {
		t.Fatal("auto accepted for alwaysSeverity")
	}
}

func TestApprovalEscapesStoredCall(t *testing.T) {
	c := ToolCall{Tool: "restart\nservice", Class: ClassOperate, Actor: AgentActor("run"), Args: []byte("{\"key\":\"one\u2067\",\"port\":9007199254740993}"), Reason: "safe\r\n\u200f"}
	action := "restart\\u000aservice on db\\u202e01 (operate)\nkey: \"one\\u2067\"\nport: 9007199254740993"
	claim := "The responder's claim, not checked: safe\\u000d\\u000a\\u200f"
	if c.ApprovalAction("db\u202e01") != action || c.ApprovalClaim() != claim || c.ApprovalText("db\u202e01") != action+"\n"+claim {
		t.Fatal(c.ApprovalText("db\u202e01"))
	}
}

// Two scripts that differ have to look different to whoever approves one.
func TestHiddenCharactersInAScript(t *testing.T) {
	text := func(script string) string {
		args, err := json.Marshal(map[string]any{"command": script, "seconds": 5, "expected": "ok", "uid": "1000"})
		if err != nil {
			t.Fatal(err)
		}
		return ToolCall{Tool: "run_command", Args: args}.ApprovalAction("web-1")
	}
	const note = "Characters you can't see, shown by their code: "
	for script, want := range map[string]string{
		"echo a\nb":                            "",
		`printf 'a\u00a0b'`:                    "",
		"echo\u00a0b":                          `\u00a0 on line 1`,
		"echo a\u00a0b\necho\tb\n\techo\u00a0": `\u0009 on lines 2, 3; \u00a0 on lines 1, 3`,
		"echo \u00a0 " + `\u00a0`:              `\u00a0 on line 1 (only number 1 of 2 there, the others are typed out)`,
		"echo " + `\u00a0` + " \u00a0":         `\u00a0 on line 1 (only number 2 of 2 there, the others are typed out)`,
		"\u00a0 " + `\u00a0` + " \u00a0":       `\u00a0 on line 1 (only number 1 and 3 of 3 there, the others are typed out)`,
		"echo a\r\necho b":                     `\u000d on line 1`,
	} {
		got := text(script)
		_, said, noted := strings.Cut(got, "\n"+note)
		said, _, _ = strings.Cut(said, "\n")
		if noted != (want != "") || said != want {
			t.Errorf("%q: %q in %s", script, said, got)
		}
	}
	for real, typed := range map[string]string{
		"echo \u00a0":          `echo \u00a0`,
		"rm\tx":                `rm\u0009x`,
		"a\u00a0 " + `\u00a0`:  `a\u00a0 ` + "\u00a0",
		"echo a\u202e\necho b": "echo a" + `\u202e` + "\necho b",
		"echo a\u00a0\necho b": "echo a\u00a0\n" + note + `\u00a0 on line 1` + "\necho b",
	} {
		if text(real) == text(typed) {
			t.Errorf("%q and %q read the same: %s", real, typed, text(real))
		}
	}
}

// builtIn is what there is without any plugin.
var builtIn = Kinds{Engines: func() []string { return names(EngineKinds()) }, Targets: func() []string { return names(TargetKinds()) }}

func names(kinds []any) (out []string) {
	for _, k := range kinds {
		out = append(out, fmt.Sprint(k))
	}
	return out
}

func TestSettingsSectionStartsFromDefaults(t *testing.T) {
	value, _, err := SettingsSection("statusPage", []byte(`{}`), builtIn)
	if err != nil || !reflect.DeepEqual(*value.(*StatusPageSettings), DefaultSettings().StatusPage) {
		t.Fatal(value, err)
	}
	value, _, err = SettingsSection("publish", []byte(`{"targets":[{"id":"new","kind":"directory","path":"site"}]}`), builtIn)
	want := PublishSettings{Targets: []PublishTarget{{ID: "new", Kind: "directory", Path: "site"}}}
	if err != nil || !reflect.DeepEqual(*value.(*PublishSettings), want) {
		t.Fatal(value, err)
	}
}

// Whoever writes to the API or into a file has no list to pick from, so the message is one.
func TestUnknownKindSaysWhatThereIs(t *testing.T) {
	there := []string{"ntfy", "acme.pager"}
	for _, c := range []struct {
		kind  string
		there []string
		want  string
	}{
		{"", there, "is required. Choose one of these: ntfy, acme.pager"},
		{"", nil, "is required"},
		{"pager", there, `this version of Firstline has no channel called "pager". Choose one of these: ntfy, acme.pager`},
		{"other.pager", there, `no plugin here has the channel "other.pager". Choose one of these: ntfy, acme.pager`},
		{"pager", nil, `this version of Firstline has no channel called "pager"`},
	} {
		var invalid *InvalidError
		if err := UnknownKind("channel", c.kind, c.there); !errors.As(err, &invalid) || invalid.Field != "kind" || invalid.Message != c.want {
			t.Errorf("%q: %v", c.kind, invalid)
		}
	}
}

// Settings from another version still count. Whoever saves new ones decides about the rest.
func TestSettingsWithUnknownIntegrations(t *testing.T) {
	_, unknown, err := SettingsSection("responder", []byte(`{"engine":"gone"}`), builtIn)
	if err != nil || len(unknown) != 1 || unknown[0].Error() != `this version of Firstline has no responder engine called "gone"` {
		t.Fatal(unknown, err)
	}
	_, unknown, err = SettingsSection("publish", []byte(`{"targets":[{"id":"a","kind":"directory","path":"site"},{"id":"b","kind":"gone"}]}`), builtIn)
	if err != nil || len(unknown) != 1 || unknown[0].Kind != "gone" || !errors.As(error(unknown[0]), new(*InvalidError)) {
		t.Fatal(unknown, err)
	}
	if _, _, err := SettingsSection("publish", []byte(`{"targets":[{"id":"a","kind":"gone"},{"id":"a","kind":"gone"}]}`), builtIn); err == nil {
		t.Fatal("two targets with one id")
	}
}

// An app report looks again only after its whole interval, so with n failures to fire it
// fires (n-1) intervals after the first. Other kinds keep their early second look.
func TestAppReportKeepsItsWholeInterval(t *testing.T) {
	day := 86400 * time.Second
	for failures, want := range map[int]time.Duration{1: 0, 2: day, 3: 2 * day, 5: 4 * day} {
		m := Monitor{Kind: MonitorApp, IntervalSeconds: 86400, FailuresToFire: failures}
		if m.RetryAfter() != day {
			t.Errorf("%d failures: RetryAfter is %s, want %s", failures, m.RetryAfter(), day)
		}
		if m.FiresAfter() != want {
			t.Errorf("%d failures: FiresAfter is %s, want %s", failures, m.FiresAfter(), want)
		}
	}
	if MonitorApp.DefaultFailures() != 2 {
		t.Error("an app report should fire after 2 failures by default")
	}
	m := Monitor{Kind: MonitorHTTP, IntervalSeconds: 60, FailuresToFire: 2}
	if m.RetryAfter() != 20*time.Second || m.FiresAfter() != 20*time.Second {
		t.Errorf("other kinds keep their early look: %s, %s", m.RetryAfter(), m.FiresAfter())
	}
}
