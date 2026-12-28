package websearch

import (
	"fmt"
	"slices"
	"testing"

	"github.com/zackpollard/firstline/internal/responder/engines"
)

func TestChoose(t *testing.T) {
	results := []engines.Result{
		{Title: "A forum", URL: "https://forum.example.net/t/1"},
		{Title: "Restart\na program", URL: "https://docs.example.com/restart"},
		{Title: "The same again", URL: "https://docs.example.com/restart"},
		{Title: "Brackets", URL: "https://wiki.example.org/Restart_(web)"},
		{Title: "Not a page", URL: "javascript:alert(1)"},
	}
	forum, docs, wiki := results[0], engines.Result{Title: "Restart a program", URL: results[1].URL}, results[3]
	says := func(r engines.Result, s string) engines.Result { r.Says = s; return r }
	for name, c := range map[string]struct {
		answer string
		want   []engines.Result
	}{
		"as it was asked to": {
			"https://docs.example.com/restart It says how to restart a program.\nhttps://forum.example.net/t/1 Somebody asks the same.\n",
			[]engines.Result{says(docs, "It says how to restart a program."), says(forum, "Somebody asks the same.")},
		},
		"in Markdown": {
			"I'll search for that.\n1. **[Brackets](https://wiki.example.org/Restart_(web))** - It lists http settings.\n- https://docs.example.com/restart: The steps.\n\nSources:\n- [A forum](https://forum.example.net/t/1)\n",
			[]engines.Result{says(wiki, "It lists http settings."), says(docs, "The steps.")},
		},
		"an address the search didn't return": {
			"https://made-up.example/restart The steps.\nhttps://docs.example.com/restart?from=me The steps.\nhttps://docs.example.com/restart The steps.\nhttps://forum.example.net/t/1 Try https://made-up.example/ instead.\nhttps://docs.example.com/restart Again.\n",
			[]engines.Result{says(docs, "The steps.")},
		},
		"only made-up ones": {"https://made-up.example/restart The steps.", []engines.Result{forum, docs, wiki}},
		"nothing":           {"", []engines.Result{forum, docs, wiki}},
	} {
		if got := Choose(results, c.answer); !slices.Equal(got, c.want) {
			t.Errorf("%s:\ngot  %+v\nwant %+v", name, got, c.want)
		}
	}

	var many []engines.Result
	for i := range 20 {
		many = append(many, engines.Result{URL: fmt.Sprintf("https://example.com/%d", i)})
	}
	if got := Choose(many, ""); len(got) != 8 {
		t.Errorf("got %d results", len(got))
	}
}

func TestLimit(t *testing.T) {
	for _, c := range []struct{ allowed, want float64 }{{0, 0.05}, {5, 0.05}, {0.05, 0.05}} {
		if got, err := Limit(c.allowed, Model); err != nil || got != c.want {
			t.Errorf("with $%v left it may cost $%v (%v), want $%v", c.allowed, got, err, c.want)
		}
	}
	for _, left := range []float64{0.001, -1} {
		if got, err := Limit(left, Model); err == nil {
			t.Errorf("with $%v left it may cost $%v", left, got)
		}
	}
	// The responder's own model may have to do it, even one this version hasn't heard of.
	for _, model := range []string{"claude-fable-5-2", "claude-opus-5-5", "claude-next-1"} {
		if _, err := Limit(0, model); err != nil {
			t.Errorf("%s costs $%.3f: %v", model, Cost(model), err)
		}
	}
}
