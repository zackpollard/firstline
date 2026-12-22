package redact

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestExact(t *testing.T) {
	v := "userLONG:a b+/\"<ÿxyz"
	e := Spellings(v)
	j, _ := json.Marshal(v)
	for _, s := range []string{v, "userLONG", v[9:], string(j[1 : len(j)-1]), hex.EncodeToString([]byte(v)), strings.ToUpper(hex.EncodeToString([]byte(v))), url.QueryEscape(v), strings.ReplaceAll(url.QueryEscape(v), "+", "%20")} {
		if e.Mask("\xff"+s+"\xfe") != "\xff[redacted]\xfe" {
			t.Fatal(s)
		}
	}
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		for i := range 3 {
			for _, tail := range []string{"", "tail"} {
				s := enc.EncodeToString([]byte(strings.Repeat("x", i) + v + tail))
				if !strings.Contains(e.Mask(s), mask) {
					t.Fatal(s)
				}
			}
		}
	}
	if e.Contains("userSHORT:a%20b") {
		t.Fatal("found what isn't there")
	}
	if Spellings("abcdefgh", "defghijk").Mask("abcdefghijk") != mask {
		t.Fatal("overlap")
	}
}

// These are written out by hand, because an encoder only ever writes one of the ways.
func TestExactReadsEveryEscape(t *testing.T) {
	e := Spellings(" pencil/cactus é😀+9\"x\n ")
	for name, s := range map[string]string{
		"slash":                 `pencil\/cactus é😀+9\"x`,
		"ordinary letter":       `\u0070encil/c\u0061ctus é😀+9\u0022x`,
		"surrogates":            `pencil/cactus \u00e9\ud83d\ude00+9\"x`,
		"mixed":                 `penc\u0069l\/cactus é\uD83D\uDe00\u002B9\"x`,
		"json in json":          `pencil\\/cactus \\u00e9\\ud83d\\ude00+9\\\"x`,
		"json in json, twice":   `pencil\/cactus \u005cu00e9😀+9\\\"x`,
		"lower percent":         `pencil%2fcactus%20%c3%a9%f0%9f%98%80%2b9%22x`,
		"mixed percent":         `pencil%2Fcactus%20%C3%a9%f0%9F%98%80+9%22x`,
		"percent and plus":      `pencil%2fcactus+%c3%a9%F0%9f%98%80%2b9%22x`,
		"all percent":           `%70%65%6e%63%69%6c%2f%63%61%63%74%75%73%20%c3%a9%f0%9f%98%80%2b%39%22%78`,
		"percent twice":         `pencil%252fcactus%2520%25c3%25a9%25f0%259f%2598%2580%252b9%2522x`,
		"percent inside json":   `pencil%2fcactus%20\u00e9😀%2b9\"x`,
		"web page":              `pencil&#x2F;cactus&#32;&eacute;&#128512;&#43;9&#34;x`,
		"web page, by name":     `pencil&sol;cactus é😀&plus;9&quot;x`,
		"web page inside json":  `pencil/cactus \u0026#233;😀\u0026#43;9\u0026quot;x`,
		"base64 inside json":    `cGVuY2lsL2NhY3R1cyDDqfCfmIArOSJ4`,
		"base64 with a \\u004f": `cGVuY2lsL2NhY3R1cyDDqfCfmIAr\u004fSJ4`,
	} {
		if got := e.Mask(`\/%2f ` + s + ` \u00e9%`); got != `\/%2f [redacted] \u00e9%` {
			t.Errorf("%s: %s", name, got)
		}
		if !e.Contains(s) {
			t.Errorf("%s: not found", name)
		}
	}
	for _, s := range []string{`pencil\qcactus`, `pencil%2`, `pencil%zz\u00`, `\`, `\ud83d\u0041`, `pencil&nothing;cactus&#43`} {
		if e.Mask(s) != s || e.Contains(s) {
			t.Error(s)
		}
	}
}

func TestExactNextToOtherEscapes(t *testing.T) {
	for _, c := range []struct{ value, text, want string }{
		{`ab+cdefgh`, `100%ab%2Bcdefgh%`, `100%[redacted]%`},
		{`ab+cdefgh`, `100%ab%252Bcdefgh`, `100%[redacted]`},
		{`nile/"delta"`, `C:\nile\/\"delta\"\`, `C:\[redacted]\`},
		{`nile/"delta"`, `\\\nile%2F%22delta%22`, `\\\[redacted]`},
	} {
		e := Spellings(c.value)
		if got := e.Mask(c.text); got != c.want || !e.Contains(c.text) {
			t.Errorf("%s: %s", c.text, got)
		}
	}
}

func TestExactReadsALongAnswerInPlace(t *testing.T) {
	e := Spellings("pencil-user:pencil-cactus-934/+x")
	text := strings.Repeat(`{"path":"c:\\jobs","done":"40%","sum":"1+1"},`, 1<<20/45)
	if n := testing.AllocsPerRun(1, func() { e.Mask(text) }); n > 100 {
		t.Errorf("allocated %.0f times", n)
	}
}
