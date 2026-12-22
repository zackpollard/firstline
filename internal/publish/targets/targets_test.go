package targets

import (
	"context"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/integration"
)

// The console saves the name of the secret that people entered in the field for it, so one
// without the other would lose it.
func TestACredentialNeedsItsField(t *testing.T) {
	for name, tc := range map[string]struct {
		fields     []integration.Field
		credential bool
		want       string
	}{
		"both":          {[]integration.Field{integration.Optional("secretName", "Secret", "text")}, true, ""},
		"neither":       {nil, false, ""},
		"no field":      {nil, true, "secretName"},
		"no capability": {[]integration.Field{integration.Optional("secretName", "Secret", "text")}, false, "secretName"},
	} {
		d := Definition{
			Info:    integration.Info{Fields: tc.fields},
			Upload:  func(context.Context, integration.Runtime, Target, Files, string) error { return nil },
			Example: func(string) Target { return Target{} },
		}
		if tc.credential {
			d.Capabilities = []integration.Capability{{Name: "credential"}}
			d.Display.Credential = &integration.Credential{}
		}
		if got := d.problem(); (got == "") != (tc.want == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q", name, got)
		}
	}
}
