package runnerproto

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/redact"
)

const SecretTransport = "Secrets need a runner connected over HTTPS or loopback and support on both ends."

// Use a small set of inert names. A deny list would have to know every
// interpreter's startup options, including ones installed in an image.
var binding = regexp.MustCompile(`^(TOKEN|PASSWORD|API_KEY|SECRET|FIRSTLINE_SECRET_[A-Z0-9_]{1,47})=([A-Za-z0-9_.-]+)$`)

func Bindings(text string) (map[string]string, error) {
	refs := map[string]string{}
	if text == "" {
		return refs, nil
	}
	for part := range strings.SplitSeq(text, ",") {
		m := binding.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil || len(refs) >= 5 || refs[m[1]] != "" {
			return nil, errors.New("use up to five different variables, like TOKEN=metrics-key, FIRSTLINE_SECRET_OTHER=other-key")
		}
		refs[m[1]] = m[2]
	}
	return refs, nil
}

func ValidValue(v string) bool {
	return utf8.ValidString(v) && len(v) <= 8192 && !strings.ContainsRune(v, 0) && utf8.RuneCountInString(strings.TrimSpace(v)) >= 8
}

func (c Call) Mask(output string) string {
	if len(c.Values) == 0 {
		return output
	}
	return redact.Spellings(slices.Collect(maps.Values(c.Values))...).Mask(output)
}
