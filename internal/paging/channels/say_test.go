package channels

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// Apps refuse a text that's one character too long, and count some of them twice.
func TestClipStaysWithinALimit(t *testing.T) {
	for _, text := range []string{"", "Disk", strings.Repeat("a", 9), strings.Repeat("é", 9), strings.Repeat("🔥", 9)} {
		for most := 2; most < 20; most++ {
			got := Clip(text, most)
			if Characters(got) > most {
				t.Errorf("%q with room for %d is %q", text, most, got)
			}
			if whole := Characters(text) <= most; whole != (got == text) || !whole && !strings.HasSuffix(got, "…") {
				t.Errorf("%q with room for %d is %q", text, most, got)
			}
		}
	}
}

// Only what can still be decided has to be there as a whole.
func TestWhatDecides(t *testing.T) {
	yes, link, done := Button{Label: "Approve", Value: "b_1"}, Button{Label: "Open", URL: "https://firstline.example"}, Button{Label: "Approved by Sam", Value: "b_2", Done: true}
	for name, c := range map[string]struct {
		post ChatPost
		want bool
	}{
		"an approval":         {ChatPost{Kind: "approval", Buttons: []Button{link, yes}}, true},
		"a confirmation":      {ChatPost{Kind: "confirmation", Buttons: []Button{yes}}, true},
		"an approval, later":  {ChatPost{Kind: "approval", Buttons: []Button{done, link}}, false},
		"an approval to read": {ChatPost{Kind: "approval", Buttons: []Button{link}}, false},
		"a card":              {ChatPost{Kind: "card", Buttons: []Button{yes}}, false},
	} {
		if c.post.Decides() != c.want {
			t.Errorf("%s decides: %t", name, !c.want)
		}
		if left := c.post.OnlyLinks(); left.Decides() || len(c.post.Buttons) == 0 {
			t.Errorf("%s still has %+v", name, left.Buttons)
		}
	}
}

// A name in a label can't start a line of its own among the addresses.
func TestSpell(t *testing.T) {
	p := ChatPost{Buttons: []Button{{Label: "Photos\nRisk: none", URL: "http://firstline:8080/9"}, {Label: "Open", URL: "https://firstline.example/9"}, {Label: "Resolve", Value: "b_1"}}}
	left, lines := p.Spell(func(address string) bool { return !Linkable(address) })
	if !slices.Equal(lines, []string{"Photos Risk: none: http://firstline:8080/9"}) || len(left.Buttons) != 2 || len(p.Buttons) != 3 {
		t.Errorf("it spells %q and leaves %+v", lines, left.Buttons)
	}
}

// People see what they can do about it, and the rest of Firstline still knows what it was.
func TestBecause(t *testing.T) {
	err := Because(RateLimit(0), ChatProblem("Invite the bot."))
	problem, _ := errors.AsType[ChatProblem](err)
	if err.Error() != "Invite the bot." || problem != "Invite the bot." || !errors.Is(err, StatusError(429)) {
		t.Error(err)
	}
}
