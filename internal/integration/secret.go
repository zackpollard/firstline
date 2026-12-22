package integration

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/zackpollard/firstline/internal/redact"
	"github.com/zackpollard/firstline/internal/secretbox"
)

// Keep reports whether an omitted credential can still be used at this address.
func Keep(sealed, previous, address string) bool {
	return sealed != "" && previous == address
}

// Seal keeps an unchanged ciphertext. Repository versions and channel test results
// depend on it. An unreadable value can be replaced by an explicit submission.
func Seal(box *secretbox.Box, scope, previous, value string) string {
	if previous != "" {
		if old, err := box.Open(scope, previous); err == nil && old == value {
			return previous
		}
	}
	return box.Seal(scope, value)
}

// shortest is the length from which a credential in a text is no coincidence.
const shortest = 4

// Conceal is for what a provider says about a failure, which ends up in the log, the database
// and the console. When that holds one of the credentials it was given, none of it is kept.
// Anything else that looks like one is masked. The error stays the same for errors.Is.
func Conceal(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	said := err.Error()
	text := redact.StoredText(said)
	for _, s := range secrets {
		s = strings.TrimSpace(s)
		if len(s) < shortest {
			continue
		}
		quoted, _ := json.Marshal(s)
		for _, form := range []string{s, url.QueryEscape(s), url.PathEscape(s), string(quoted[1 : len(quoted)-1]), base64.StdEncoding.EncodeToString([]byte(s))} {
			if strings.Contains(said, form) {
				text = "the provider reported a problem, and Firstline can't show it because it contains a credential"
			}
		}
	}
	if text == said {
		return err
	}
	return concealed{text, err}
}

type concealed struct {
	text string
	err  error
}

func (c concealed) Error() string { return c.text }
func (c concealed) Unwrap() error { return c.err }

// Secrets are the values of the fields that hold one.
func (i Info) Secrets(cfg map[string]string) []string {
	var out []string
	for _, f := range i.Fields {
		if f.Secret && cfg[f.Name] != "" {
			out = append(out, cfg[f.Name])
		}
	}
	return out
}
