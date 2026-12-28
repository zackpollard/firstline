package runnerproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

const SecretTransport = "Secrets need a runner connected over HTTPS or loopback and support on both ends."

// Use a small set of inert names. A deny list would have to know every
// interpreter's startup options, including ones installed in an image.
const variables = `(TOKEN|PASSWORD|API_KEY|SECRET|FIRSTLINE_SECRET_[A-Z0-9_]{1,47})`

var (
	variable = regexp.MustCompile(`^` + variables + `$`)
	binding  = regexp.MustCompile(`^` + variables + `=([A-Za-z0-9_.-]+)$`)
)

const (
	mostSecrets = 5
	// LongestKey is how many characters the name of a key in a store can have. An approval shows all
	// of it.
	LongestKey = 300
)

func Bindings(text string) (map[string]string, error) {
	refs := map[string]string{}
	if text == "" {
		return refs, nil
	}
	for part := range strings.SplitSeq(text, ",") {
		m := binding.FindStringSubmatch(strings.TrimSpace(part))
		if m == nil || len(refs) >= mostSecrets || refs[m[1]] != "" {
			return nil, errors.New("use up to five different variables, like TOKEN=metrics-key, FIRSTLINE_SECRET_OTHER=other-key")
		}
		refs[m[1]] = m[2]
	}
	return refs, nil
}

// StoreKey is a key that a script asks for by its name in a connected store, without anybody having
// entered it. It isn't among the secrets, because a store can call a key anything: a path, a
// reference with spaces and commas in it, or what somebody else's entry is called.
type StoreKey struct {
	Variable string `json:"variable"`
	Store    string `json:"store"`
	Key      string `json:"key"`
}

const argKeys = "keys"

// KeysArg is the argument of a script that names keys in a store.
const KeysArg = argKeys

// Keys are the ones a script asks for from a store.
func (a Arguments) Keys() []StoreKey { v, _ := a[argKeys].([]StoreKey); return v }

// HasSecrets reports whether a script gets any value.
func (a Arguments) HasSecrets() bool { return a.String("secrets") != "" || len(a.Keys()) > 0 }

func parseKeys(raw json.RawMessage) ([]StoreKey, error) {
	var keys []StoreKey
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&keys) != nil {
		return nil, domain.Invalid(argKeys, "give each key a variable, a store and its key there")
	}
	for _, k := range keys {
		switch {
		case !variable.MatchString(k.Variable):
			return nil, domain.Invalid(argKeys, "use TOKEN, PASSWORD, API_KEY, SECRET or FIRSTLINE_SECRET_… as the variable")
		case k.Store == "" || k.Key == "":
			return nil, domain.Invalid(argKeys, "give each key a variable, a store and its key there")
		case !ShowableKey(k.Key):
			return nil, domain.Invalid(argKeys, "a key has to fit on one line of up to %d characters, all of them visible", LongestKey)
		}
	}
	return keys, nil
}

// ShowableKey reports whether an approval can show a key exactly as it is.
func ShowableKey(key string) bool {
	return utf8.RuneCountInString(key) <= LongestKey && domain.Visible(key) == key
}

// apart checks that no two secrets of a script share a variable.
func (a Arguments) apart() error {
	refs, err := Bindings(a.String("secrets"))
	if err != nil {
		return err
	}
	for _, k := range a.Keys() {
		if refs[k.Variable] != "" || len(refs) >= mostSecrets {
			return domain.Invalid(argKeys, "use up to five different variables, together with those in secrets")
		}
		refs[k.Variable] = k.Key
	}
	return nil
}

// ForRunner is what a runner gets of a script's arguments. It needs the variables that the values
// are for, and not where those come from. So a runner from before there were keys takes them too.
func ForRunner(raw []byte) ([]byte, error) {
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	if args[argKeys] == nil && args[domain.ArgOneTimeKeys] == nil {
		return raw, nil
	}
	a, err := Builtins["run_command"].Arguments(raw)
	if err != nil {
		return nil, err
	}
	refs, err := Bindings(a.String("secrets"))
	if err != nil {
		return nil, err
	}
	for _, k := range a.Keys() {
		refs[k.Variable] = k.Key
	}
	var given []string
	for _, env := range slices.Sorted(maps.Keys(refs)) {
		given = append(given, env+"=stored")
	}
	delete(args, argKeys)
	delete(args, domain.ArgOneTimeKeys)
	if args["secrets"], err = json.Marshal(strings.Join(given, ",")); err != nil {
		return nil, err
	}
	return json.Marshal(args)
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
