package statuspage

import (
	"fmt"
	"math"

	"github.com/zackpollard/firstline/internal/domain"
)

type rgb [3]float64 // 0 to 1

func parseColor(hex string) (rgb, bool) {
	var r, g, b uint8
	if len(hex) != 7 {
		return rgb{}, false
	}
	if _, err := fmt.Sscanf(hex, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return rgb{}, false
	}
	return rgb{float64(r) / 255, float64(g) / 255, float64(b) / 255}, true
}

func (c rgb) String() string {
	return fmt.Sprintf("#%02x%02x%02x", uint8(math.Round(c[0]*255)), uint8(math.Round(c[1]*255)), uint8(math.Round(c[2]*255)))
}

// luminance is relative luminance as WCAG defines it.
func (c rgb) luminance() float64 {
	linear := func(v float64) float64 {
		if v <= 0.04045 {
			return v / 12.92
		}
		return math.Pow((v+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(c[0]) + 0.7152*linear(c[1]) + 0.0722*linear(c[2])
}

// contrast is the WCAG ratio between two colours, from 1 to 21.
func contrast(a, b rgb) float64 {
	la, lb := a.luminance(), b.luminance()
	return (math.Max(la, lb) + 0.05) / (math.Min(la, lb) + 0.05)
}

// textContrast is what WCAG AA asks of normal text.
const textContrast = 4.5

// readable moves a colour towards black or white until text in it can be read on paper.
func readable(color, paper string) string {
	c, ok := parseColor(color)
	if !ok {
		c, _ = parseColor(domain.DefaultSettings().StatusPage.AccentColor)
	}
	background, _ := parseColor(paper)
	goal := rgb{}
	if background.luminance() < 0.18 {
		goal = rgb{1, 1, 1}
	}
	for step := 0; step <= 20; step++ {
		t := float64(step) / 20
		mixed := rgb{}
		for i := range mixed {
			mixed[i] = c[i] + (goal[i]-c[i])*t
		}
		// Judge the colour as written, after rounding.
		if written, _ := parseColor(mixed.String()); contrast(written, background) >= textContrast {
			return mixed.String()
		}
	}
	return goal.String()
}
