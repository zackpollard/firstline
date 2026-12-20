package statuspage

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

// themes reads the custom properties of both themes out of the stylesheet. The dark one
// inherits what it doesn't change.
func themes(t *testing.T) map[string]map[string]rgb {
	t.Helper()
	light, dark, found := strings.Cut(styleSource, "@media (prefers-color-scheme: dark)")
	if !found {
		t.Fatal("no dark theme")
	}
	dark, _, _ = strings.Cut(dark, "\n}\n")
	read := func(into map[string]rgb, css string) map[string]rgb {
		for _, m := range regexp.MustCompile(`--([\w-]+): (#[0-9a-f]{6});`).FindAllStringSubmatch(css, -1) {
			c, ok := parseColor(m[2])
			if !ok {
				t.Fatal(m[0])
			}
			into[m[1]] = c
		}
		return into
	}
	out := map[string]map[string]rgb{"light": read(map[string]rgb{}, light), "dark": read(map[string]rgb{}, light)}
	read(out["dark"], dark)
	return out
}

func TestContrast(t *testing.T) {
	const graphics = 3.0 // what WCAG AA asks of icons and bars
	// The sign behind the headline tints its field by this much.
	sign := 0.09
	if !strings.Contains(styleSource, "opacity: .09;") {
		t.Fatal("the sign's opacity changed; change it here too")
	}
	for name, theme := range themes(t) {
		check := func(what string, a, b rgb, least float64) {
			if got := contrast(a, b); got < least {
				t.Errorf("%s: %s is %.2f, needs %.1f", name, what, got, least)
			}
		}
		check("text", theme["ink"], theme["paper"], textContrast)
		check("small text", theme["soft"], theme["paper"], textContrast)
		check("code", theme["ink"], theme["line"], textContrast)
		for _, state := range []string{"operational", "degraded", "outage", "maintenance", "none"} {
			check(state+" icons and bars", theme[state], theme["paper"], graphics)
			field, on := theme[state+"-field"], theme["on-field"]
			if state == "degraded" {
				on = theme["on-degraded"]
			}
			tinted := rgb{}
			for i := range tinted {
				tinted[i] = field[i] + (on[i]-field[i])*sign
			}
			check("text on the "+state+" field", on, field, textContrast)
			check("text on the "+state+" sign", on, tinted, textContrast)
		}
	}
}

func TestPaperMatchesTheStylesheet(t *testing.T) {
	found := themes(t)
	if found["light"]["paper"].String() != lightPaper || found["dark"]["paper"].String() != darkPaper {
		t.Fatal("the accent colour is fitted to a background the page doesn't have")
	}
}

func TestAnyAccentColourCanBeRead(t *testing.T) {
	for _, accent := range []string{"#ffff00", "#000000", "#ffffff", "#d9480f", "#808080", "#0000ff", "#f6f8f8", "#0f1416", "not a colour", ""} {
		for _, paper := range []string{lightPaper, darkPaper} {
			got, ok := parseColor(readable(accent, paper))
			background, _ := parseColor(paper)
			if !ok || contrast(got, background) < textContrast {
				t.Errorf("%q on %s became %s", accent, paper, got)
			}
		}
	}
	if readable("#0b7285", lightPaper) != "#0b7285" {
		t.Error("changed a colour that was fine")
	}
	css := string(style("red;}body{display:none"))
	if strings.Contains(css, "body{display:none") || !strings.Contains(css, "--accent:"+readable(domain.DefaultSettings().StatusPage.AccentColor, lightPaper)) {
		t.Error("a bad colour reached the stylesheet")
	}
}

// Every state needs its own outline and its own height, for people who can't tell the colours apart.
func TestStatesDifferWithoutColour(t *testing.T) {
	outlines, heights := map[string]bool{}, map[int]bool{}
	for _, s := range shapes {
		outlines[s.Path] = true
		heights[barTop[s.Name]] = true
		if !strings.Contains(styleSource, "path.s-"+s.Name+" { stroke-width: "+strconv.Itoa(barTop[s.Name])+"; }") {
			t.Errorf("the stylesheet draws %s bars at another height", s.Name)
		}
	}
	if len(outlines) != len(shapes) || len(heights) != len(shapes) {
		t.Fatal("two states look the same")
	}
}
