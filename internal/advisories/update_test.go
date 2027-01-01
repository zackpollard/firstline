package main

import (
	"io"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestNewUnknownAdvisory(t *testing.T) {
	g := gojaNow
	g.head = "e"
	s := httptest.NewServer(&hub{t: t, projects: map[string]project{g.engine.repo: g}})
	defer s.Close()
	current, proposed, head := g.hash("a")[:12], g.hash("b")[:12], g.hash(g.head)
	missing := []advisory{
		{engine: g.engine, id: one, fixes: []string{proposed}},
		{engine: g.engine, id: two, fixes: []string{""}},
	}
	for _, test := range []struct {
		clock, covered bool
		first          string
	}{
		{true, false, head}, {false, false, head},
		{true, true, proposed}, {false, true, head},
	} {
		b := bench{hub: &github{client: s.Client(), api: s.URL}, byClock: test.clock, log: io.Discard}
		var history posts
		history.pull.about = items{{one, named}}
		if test.covered {
			history.pull.about = append(history.pull.about, item{two, newest})
		}
		options, _, err := b.options(t.Context(), g.engine, current, proposed, missing, history)
		if err != nil {
			t.Fatal(err)
		}
		if options[0].target != test.first {
			t.Errorf("clock=%v, covered=%v: first %s, want %s", test.clock, test.covered, options[0].target, test.first)
		}
		if !slices.ContainsFunc(options, func(o option) bool {
			return o.target == proposed && slices.Contains(o.about, item{two, newest}) == test.covered
		}) {
			t.Errorf("wrong fallback: %+v", options)
		}
	}
}
