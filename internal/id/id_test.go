package id

import (
	"sort"
	"strings"
	"testing"
)

func TestNewIsUniqueAndSorted(t *testing.T) {
	ids := make([]string, 10000)
	for i := range ids {
		ids[i] = New("inc")
		if len(ids[i]) != len("inc_")+26 || !strings.HasPrefix(ids[i], "inc_") {
			t.Fatalf("bad id %q", ids[i])
		}
	}
	if !sort.StringsAreSorted(ids) {
		t.Fatal("ids are not in creation order")
	}
	seen := map[string]bool{}
	for _, v := range ids {
		if seen[v] {
			t.Fatalf("duplicate %q", v)
		}
		seen[v] = true
	}
}

func TestHintHidesShortTokens(t *testing.T) {
	if Hint("abc") != "" {
		t.Fatal("a short token must not be shown")
	}
	if got := Hint("fl_0123456789"); got != "…6789" {
		t.Fatalf("got %q", got)
	}
}
