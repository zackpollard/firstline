package integration_test

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/clock"
	"github.com/zackpollard/firstline/internal/integration"
	"github.com/zackpollard/firstline/internal/secretbox"
)

func example(kind string) integration.Info {
	return integration.Info{Kind: kind, Name: "Test", Description: "A test.", Docs: "docs/integrations.md"}
}

func panics(do func()) (did bool) {
	defer func() { did = recover() != nil }()
	do()
	return
}

func TestRegistry(t *testing.T) {
	var r integration.Registry[int]
	r.Register(example("test"), 1)
	for _, kind := range []string{"", "test", "Bad", "two words", "'"} {
		if !panics(func() { r.Register(example(kind), 2) }) {
			t.Errorf("registered %q", kind)
		}
	}
	able := example("able")
	able.Capabilities = []integration.Capability{{Name: "receipt"}}
	r.Register(able, 3)
	front := example("zebra")
	front.Order = -1
	r.Register(front, 4)
	var shown []int
	for _, e := range r.List() {
		shown = append(shown, e.Provider)
	}
	if !slices.Equal(shown, []int{4, 1, 3}) {
		t.Error("people should see the order of registration, apart from Order:", shown)
	}
	if !slices.Equal(r.Enum(), []any{"test", "able", "zebra"}) || !slices.Equal(r.With("receipt"), []string{"able"}) {
		t.Error(r.Enum(), r.With("receipt"))
	}
}

// Clients are shared, so a provider that could reach one could change it for everybody.
func TestRuntimeHidesTheClient(t *testing.T) {
	sent := 0
	client := &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) {
		sent++
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}
	rt := integration.NewRuntime(client, clock.System, nil)
	if _, ok := rt.HTTP().(*http.Client); ok {
		t.Error("a provider can get at the client")
	}
	if _, ok := rt.Transport().(roundTrip); ok {
		t.Error("a provider can get at the client's transport")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, do := range []func(*http.Request) (*http.Response, error){rt.HTTP().Do, rt.Transport().RoundTrip} {
		res, err := do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
	}
	if sent != 2 {
		t.Error("the requests took another way", sent)
	}
	rt.Log(integration.Refused) // without a log this has to do nothing
}

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestConceal(t *testing.T) {
	cause := errors.New("sent to https://example.com/?key=private%2Fvalue")
	err := integration.Conceal(cause, "", "private/value")
	if strings.Contains(err.Error(), "private") || !errors.Is(err, cause) {
		t.Error(err)
	}
	if err := integration.Conceal(errors.New("the server said 403"), "private/value", "403"); err.Error() != "the server said 403" {
		t.Error("too eager:", err)
	}
	if integration.Conceal(nil, "private/value") != nil {
		t.Error("made up an error")
	}
	i := integration.Info{Fields: []integration.Field{integration.Required("url", "URL", "url"), integration.Required("key", "Key", "secret")}}
	if got := i.Secrets(map[string]string{"url": "https://example.com", "key": "one"}); !slices.Equal(got, []string{"one"}) {
		t.Error(got)
	}
}

func TestSecrets(t *testing.T) {
	box, err := secretbox.New(strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed := integration.Seal(box, "a", "", "private-value")
	if strings.Contains(sealed, "private-value") || integration.Seal(box, "a", sealed, "private-value") != sealed || integration.Seal(box, "b", sealed, "private-value") == sealed {
		t.Fatal("wrong sealing context")
	}
	if !integration.Keep(sealed, "a", "a") || integration.Keep(sealed, "a", "b") || integration.Keep("", "a", "a") {
		t.Fatal("wrong omission policy")
	}
}

func TestInvalidDescriptions(t *testing.T) {
	good := integration.Field{Name: "topic", Label: "Topic", Type: "text"}
	for _, fields := range [][]integration.Field{
		{good, good},
		{{Name: "url", Label: "URL", Type: "url", Default: "file:///invalid"}},
		{{Name: "key", Label: "Key", Type: "secret", Default: "private-value"}},
		{{Name: "mode", Label: "Mode", Type: "select", Options: []string{"a", "a"}}},
		{{Name: "topic", Label: "Topic", Type: "text", Pattern: "["}},
	} {
		var r integration.Registry[int]
		i := example("invalid")
		i.Fields = fields
		if !panics(func() { r.Register(i, 1) }) {
			t.Error("registered invalid fields")
		}
	}
	guide := func(say string) *integration.Guide {
		return &integration.Guide{Steps: []integration.Step{{Say: say}}, Test: integration.Step{Say: "Try it."}}
	}
	for want, d := range map[string]integration.Display{
		"":                             {Guide: guide("Send {{address|shell}} for {{config.topic}}."), Place: []integration.Part{{Field: "topic"}}, Icon: "bell"},
		"unknown icon rocket":          {Icon: "rocket"},
		"unknown placeholder {{to}}":   {Guide: guide("Send to {{to}}.")},
		"unknown placeholder {{config": {Guide: guide("Send {{config.other}}.")},
		"no field called other":        {Place: []integration.Part{{Field: "other"}}},
		"a guide needs steps":          {Guide: &integration.Guide{}},
		"installing needs both texts":  {Install: &integration.Install{Before: "Install it."}},
		"signing in needs":             {SignIn: &integration.SignIn{Help: "Use a key."}},
		"a credential needs":           {Credential: &integration.Credential{Label: "Token"}},
	} {
		got := func() (got string) {
			defer func() {
				if why := recover(); why != nil {
					got = why.(string)
				}
			}()
			var r integration.Registry[int]
			i := example("shown")
			i.Fields = []integration.Field{good}
			i.Display = d
			r.Register(i, 1)
			return ""
		}()
		if !strings.Contains(got, want) || want == "" && got != "" {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

// The settings alone have to say how something is connected, because nothing else is stored.
func TestWays(t *testing.T) {
	field := func(name string, required bool) integration.Field {
		return integration.Field{Name: name, Label: name, Type: "text", Required: required}
	}
	fields := []integration.Field{field("bot", true), field("room", true), field("title", false), field("address", true)}
	bot, address := integration.Way{Label: "a bot", Fields: []string{"bot", "room", "title"}}, integration.Way{Label: "an address", Fields: []string{"address", "title"}}
	made := func(ways ...integration.Way) (i integration.Info, refused bool) {
		i = example("ways")
		i.Fields = fields
		i.Display.Ways = ways
		return i, panics(func() { new(integration.Registry[int]).Register(i, 1) })
	}
	with := func(w integration.Way, change func(*integration.Way)) integration.Way { change(&w); return w }
	for name, ways := range map[string][]integration.Way{
		"only one":           {with(bot, func(w *integration.Way) { w.Fields = []string{"bot", "room", "title", "address"} })},
		"no label":           {bot, with(address, func(w *integration.Way) { w.Label = "" })},
		"the same label":     {bot, with(address, func(w *integration.Way) { w.Label = "a bot" })},
		"a field in none":    {bot, with(address, func(w *integration.Way) { w.Fields = []string{"address"} }), with(bot, func(w *integration.Way) { w.Label, w.Fields = "c", nil })},
		"an unknown field":   {bot, with(address, func(w *integration.Way) { w.Fields = []string{"address", "other"} })},
		"nothing of its own": {bot, with(address, func(w *integration.Way) { w.Fields = []string{"title"} })},
		"an empty step":      {bot, with(address, func(w *integration.Way) { w.Steps = []integration.Step{{}} })},
	} {
		if _, refused := made(ways...); !refused {
			t.Error("it takes ways with", name)
		}
	}
	i, refused := made(bot, address)
	if refused {
		t.Fatal("it refuses two good ways")
	}
	for name, c := range map[string]struct {
		cfg   map[string]string
		field string
	}{
		"a bot":             {map[string]string{"bot": "a", "room": "b"}, ""},
		"a bot with more":   {map[string]string{"bot": "a", "room": "b", "title": "c", "address": ""}, ""},
		"an address":        {map[string]string{"address": "a", "title": "c"}, ""},
		"a bot without all": {map[string]string{"bot": "a"}, "room"},
		"both at once":      {map[string]string{"bot": "a", "room": "b", "address": "c"}, "config"},
		"none of them":      {map[string]string{}, "bot"},
	} {
		if field, why := i.Check(c.cfg); field != c.field || (why == "") != (c.field == "") {
			t.Errorf("%s: %q %q", name, field, why)
		}
	}
}

func TestFields(t *testing.T) {
	i := integration.Info{Fields: []integration.Field{
		{Name: "mode", Type: "select", Options: []string{"one", "two"}, Required: true},
		{Name: "key", Type: "secret", Pattern: "^[a-z]+$"},
	}}
	for _, cfg := range []map[string]string{{}, {"mode": "three"}, {"mode": "one", "key": "private-value"}, {"mode": "one", "private-value": "x"}} {
		field, why := i.Check(cfg)
		if why == "" || strings.Contains(field+why, "private-value") {
			t.Error("accepted or echoed invalid settings")
		}
	}
	if _, why := i.Check(map[string]string{"mode": "two", "key": "abc"}); why != "" {
		t.Error(why)
	}
}

// People fix one field at a time, so a missing or misspelled setting comes before the format
// that one provider wants.
func TestPatternsAreCheckedLast(t *testing.T) {
	i := integration.Info{Fields: []integration.Field{
		{Name: "chat", Type: "text", Pattern: "^-?[0-9]+$"},
		integration.Required("token", "Token", "secret"),
	}}
	for _, c := range []struct {
		cfg   map[string]string
		field string
		why   string
	}{
		{map[string]string{"chat": "family"}, "token", "is required"},
		{map[string]string{"chat": "family", "token": "a\nb"}, "token", "use a single line"},
		{map[string]string{"chat": "family", "topic": "x"}, "token", "is required"},
		{map[string]string{"chat": "family", "token": "x"}, "chat", "invalid format"},
	} {
		if field, why := i.Check(c.cfg); field != c.field || why != c.why {
			t.Errorf("%v: got %s %s", c.cfg, field, why)
		}
	}
}
