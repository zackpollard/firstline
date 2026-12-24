package runnerproto

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/zackpollard/firstline/internal/domain"
)

func scriptWith(args string) []byte {
	return []byte(`{"command":"true","expected":"ok","seconds":5,"uid":"1000",` + args + `}`)
}

// A store calls its keys what it likes, so they aren't among the secrets, which are split at commas.
func TestStoreKeys(t *testing.T) {
	const reference = `op://Apps/Queue, main = \"x\"/TOKEN=mail-key`
	a, err := Builtins["run_command"].Arguments(scriptWith(`"secrets":"PASSWORD=mail-key","keys":[{"variable":"TOKEN","store":"vault","key":"` + reference + `"},{"variable":"SECRET","store":"vault","key":"/a b/c"}]`))
	if err != nil {
		t.Fatal(err)
	}
	if keys := a.Keys(); len(keys) != 2 || keys[0] != (StoreKey{"TOKEN", "vault", `op://Apps/Queue, main = "x"/TOKEN=mail-key`}) || a.String("secrets") != "PASSWORD=mail-key" || !a.HasSecrets() {
		t.Error(a)
	}
	key := func(variable, store, key string) string {
		b, _ := json.Marshal([]StoreKey{{variable, store, key}})
		return `"keys":` + string(b)
	}
	for name, args := range map[string]string{
		"a variable that starts something": key("LD_PRELOAD", "vault", "a"),
		"no variable":                      key("", "vault", "a"),
		"no store":                         key("TOKEN", "", "a"),
		"no key":                           key("TOKEN", "vault", ""),
		"a second line":                    key("TOKEN", "vault", "a\nb"),
		"text that turns around":           key("TOKEN", "vault", "a\u202eb"),
		"a long key":                       key("TOKEN", "vault", strings.Repeat("a", LongestKey+1)),
		"a variable twice":                 `"secrets":"TOKEN=mail-key",` + key("TOKEN", "vault", "a"),
		"another field":                    `"keys":[{"variable":"TOKEN","store":"vault","key":"a","note":"b"}]`,
		"no list":                          `"keys":"TOKEN=a"`,
		"six of them":                      `"secrets":"TOKEN=a,PASSWORD=a,API_KEY=a,SECRET=a,FIRSTLINE_SECRET_A=a",` + key("FIRSTLINE_SECRET_B", "vault", "a"),
	} {
		if _, err := Builtins["run_command"].Arguments(scriptWith(args)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A runner from before there were keys has to take the script too, and none hears what they're called.
func TestWhatARunnerGets(t *testing.T) {
	plain := scriptWith(`"secrets":"TOKEN=mail-key","_secretVersion":"` + strings.Repeat("a", 64) + `"`)
	if got, err := ForRunner(plain); err != nil || string(got) != string(plain) {
		t.Error("changed what an older runner gets", string(got), err)
	}
	raw, err := ForRunner(scriptWith(`"secrets":"TOKEN=mail-key","keys":[{"variable":"SECRET","store":"vault","key":"Apps/Queue"}],"_secretVersion":"` + strings.Repeat("a", 64) + `","_oneTimeKeys":[{"variable":"SECRET","store":"vault","key":"Apps/Queue"}]`))
	if err != nil {
		t.Fatal(err)
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil || args["keys"] != nil || args[domain.ArgOneTimeKeys] != nil || strings.Contains(string(raw), "Queue") {
		t.Error(string(raw), err)
	}
	a, err := Builtins["run_command"].Arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	if refs, err := Bindings(a.String("secrets")); err != nil || !maps.Equal(refs, map[string]string{"TOKEN": "stored", "SECRET": "stored"}) {
		t.Error(refs, err)
	}
}

func TestKeysAreOnlyOfferedWithAStore(t *testing.T) {
	caps := &Capabilities{CommandUID: "1000", CommandSecrets: true}
	if spec := CommandSpec(caps); strings.Contains(string(spec.Schema)+spec.Description, `"keys"`) || strings.Contains(spec.Description, "find_key") {
		t.Error(string(spec.Schema))
	}
	spec := CommandSpec(caps, "vault")
	if !strings.Contains(string(spec.Schema), `"enum":["vault"]`) || !strings.Contains(spec.Description, "find_key") {
		t.Error(string(spec.Schema), spec.Description)
	}
	if again := WithStores(CommandSpec(caps), "vault"); string(again.Schema) != string(spec.Schema) {
		t.Error("a runner's own script takes other arguments")
	}
	caps.CommandSecrets = false
	if spec := CommandSpec(caps, "vault"); strings.Contains(string(spec.Schema), "vault") {
		t.Error("offered to a runner that takes no secrets")
	}
}
